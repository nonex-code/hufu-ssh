package gui

import (
	"context"
)

// requestMonitorHistory asks the daemon for the saved history of the tab's
// chosen range. It always runs on a goroutine and fills the pane through
// onMain: the UI thread never reads the store itself, and the answer is
// bounded by the daemon (monitor.TrimHistory).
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
	tb.monitorPane.historyLoading = true
	tb.monitorPane.historyErr = ""
	go func() {
		hist, err := tb.shell.MonitorHistory(context.Background(), rng, 0, 0, 0)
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

// purgeMonitorHistory deletes the host's saved history (the panel's clear
// button is the only caller) and re-reads the now empty coverage.
func (a *App) purgeMonitorHistory(tb *terminalTab) {
	if tb == nil || tb.shell == nil || tb.closed {
		return
	}
	go func() {
		err := tb.shell.PurgeMonitor(context.Background())
		a.onMain(func() {
			if err != nil {
				tb.monitorPane.historyErr = err.Error()
			} else {
				tb.monitorPane.history = nil
				tb.monitorPane.historyErr = ""
			}
			a.invalidate()
		})
		if err == nil {
			// Re-read the (now empty) coverage so the header says so.
			hist, herr := tb.shell.MonitorHistory(context.Background(), a.monitorRangeName(), 0, 0, 0)
			a.onMain(func() {
				if herr == nil {
					h := hist
					tb.monitorPane.history = &h
				}
				a.invalidate()
			})
		}
	}()
}
