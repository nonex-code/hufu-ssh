package gui

import (
	"context"
	"errors"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// requestMonitorHistory asks the server for the saved history of the tab's
// chosen range (the monitor_history op). It always runs on a goroutine and
// fills the pane through onMain: the UI thread never reads the store itself,
// and the answer is bounded by the server (monitor.TrimHistory).
//
// The request is only made when the user switches the range or refreshes: it
// is never polled, so the audit trail does not grow with the panel being open.
func (a *App) requestMonitorHistory(tb *terminalTab) {
	if tb == nil || tb.shell == nil || tb.closed {
		return
	}
	rng := a.monitorRangeName()
	if rng == monRangeRealtime {
		return
	}
	if tb.monitorPane.historyLoading {
		return
	}
	rc := a.client()
	if rc == nil {
		return
	}
	tb.monitorPane.historyLoading = true
	tb.monitorPane.historyErr = ""
	host := tb.host
	go func() {
		hist, err := a.monitorHistoryOp(rc, host, rng)
		a.onMain(func() {
			tb.monitorPane.historyLoading = false
			if err != nil {
				tb.monitorPane.historyErr = err.Error()
			} else {
				h := hist
				tb.monitorPane.history = &h
				tb.monitorPane.historyErr = ""
			}
			a.invalidate()
		})
	}()
}

// monitorHistoryOp is one monitor_history request on the connection.
func (a *App) monitorHistoryOp(rc *serverClient, host, rng string) (proto.MonitorHistory, error) {
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: proto.OpMonitorHistory, Host: host, Range: rng})
	if err != nil {
		return proto.MonitorHistory{}, err
	}
	if resp.Error != nil {
		return proto.MonitorHistory{}, errors.New(resp.Error.Message)
	}
	if resp.Monitor == nil {
		return proto.MonitorHistory{Host: host, Range: rng}, nil
	}
	return *resp.Monitor, nil
}

// purgeMonitorHistory deletes the host's saved history (the panel's clear
// button is the only caller; the op goes through the server's approval gate)
// and re-reads the now empty coverage.
func (a *App) purgeMonitorHistory(tb *terminalTab) {
	if tb == nil || tb.shell == nil || tb.closed {
		return
	}
	rc := a.client()
	if rc == nil {
		return
	}
	host := tb.host
	rng := a.monitorRangeName()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
		resp, err := rc.Do(ctx, proto.Request{Op: proto.OpMonitorPurge, Host: host})
		cancel()
		if err == nil && resp.Error != nil {
			err = errors.New(resp.Error.Message)
		}
		a.onMain(func() {
			if err != nil {
				tb.monitorPane.historyErr = err.Error()
			} else {
				tb.monitorPane.history = nil
				tb.monitorPane.historyErr = ""
			}
			a.invalidate()
		})
		if err != nil {
			return
		}
		// Re-read the (now empty) coverage so the header says so.
		hist, herr := a.monitorHistoryOp(rc, host, rng)
		a.onMain(func() {
			if herr == nil {
				h := hist
				tb.monitorPane.history = &h
			}
			a.invalidate()
		})
	}()
}
