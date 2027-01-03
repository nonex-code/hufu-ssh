package daemon

// Always-on server monitoring: a background worker per host whose
// monitor.mode is "always". The worker samples on the host's interval with no
// window session at all, on a non-human connection (no approval, no audit row
// per sample), writes the sample to the host's monitor store when save is on,
// evaluates the four fixed checks, records each Fresh alert (firing or
// cleared) in the alerts store, and posts it to the optional webhook.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const (
	// monitorWorkerSource is the source label carried by alerts the
	// background worker judged, and the trigger identity it records.
	monitorWorkerSource  = "server_monitor"
	monitorTriggerClient = "server-monitor"
	monitorTriggerUser   = "system"
)

// monitorWorkerTrigger is the trigger block written on an alert the daemon's
// own worker produced: nobody's connection caused it.
var monitorWorkerTrigger = &proto.AlertTrigger{
	ClientID:   monitorTriggerClient,
	ClientName: monitorTriggerClient,
	User:       monitorTriggerUser,
}

// startMonitorWorkers launches one worker per host whose monitor.mode is
// "always". It is called from Serve; the workers' contexts derive from ctx
// (Serve's ctx is cancelled by Shutdown), and syncMonitorWorkers keeps them in
// step with the catalogue afterwards.
func (s *Server) startMonitorWorkers(ctx context.Context) {
	s.watchMu.Lock()
	s.watchCtx = ctx
	if s.watchCancels == nil {
		s.watchCancels = map[string]context.CancelFunc{}
	}
	s.watchMu.Unlock()
	s.syncMonitorWorkers()
}

// syncMonitorWorkers reconciles the background monitor workers with the live
// catalogue: a host whose monitor.mode became "always" gets a worker, and a
// worker whose host was removed or stopped being always is cancelled. Without
// this a host switched to always by a config_edit at runtime had no worker
// until the server was restarted (W8-H4). Before Serve starts (watchCtx nil)
// there is nothing to reconcile: startMonitorWorkers does the first pass.
func (s *Server) syncMonitorWorkers() {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watchCtx == nil || s.watchCtx.Err() != nil {
		return
	}
	cfg := s.config()
	for alias, cancel := range s.watchCancels {
		h := cfg.Hosts[alias]
		if h == nil || s.tempHost(alias) != nil || cfg.MonitorFor(alias).Mode != config.MonitorModeAlways {
			cancel()
			delete(s.watchCancels, alias)
		}
	}
	for _, alias := range cfg.Aliases() {
		if _, running := s.watchCancels[alias]; running {
			continue
		}
		if cfg.Hosts[alias] == nil || s.tempHost(alias) != nil {
			continue
		}
		if cfg.MonitorFor(alias).Mode != config.MonitorModeAlways {
			continue
		}
		wctx, cancel := context.WithCancel(s.watchCtx)
		s.watchCancels[alias] = cancel
		go s.watchHost(wctx, alias)
	}
}

// stopMonitorWorkers cancels every worker (Shutdown).
func (s *Server) stopMonitorWorkers() {
	s.watchMu.Lock()
	for alias, cancel := range s.watchCancels {
		cancel()
		delete(s.watchCancels, alias)
	}
	s.watchCtx = nil
	s.watchMu.Unlock()
}

// watchHost samples one host forever (until ctx ends). The alerter lives for
// the worker, so cooldown and the active set behave like a session sampler's.
func (s *Server) watchHost(ctx context.Context, alias string) {
	policy := s.config().HealthFor(alias)
	alerter := health.NewAlerter(policy.Cooldown, policy.Services).WithThresholds(policy.Warn, policy.Crit)
	// Retention: prune the host's old raw shards and alert files before the
	// first sample (retain_days was a dead setting before this worker).
	if mon := s.config().MonitorFor(alias); mon.RetainDays > 0 {
		s.pruneHostMonitor(mon.Dir, alias, mon.RetainDays, time.Now())
	}
	firstAt := map[string]time.Time{} // incident start per alert key (never cleared here)
	for {
		interval := s.watchInterval(alias)
		s.watchOnce(ctx, alias, alerter, firstAt)
		if ctx.Err() != nil {
			return
		}
		if interval <= 0 {
			interval = config.DefaultHealthInterval
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// watchInterval is the host's sampling interval right now (a config edit while
// the worker runs is picked up on the next round).
func (s *Server) watchInterval(alias string) time.Duration {
	policy := s.config().HealthFor(alias)
	mon := s.config().MonitorFor(alias)
	if mon.Interval > 0 {
		return mon.Interval
	}
	return policy.Interval
}

// watchOnce runs one collection round for the worker.
func (s *Server) watchOnce(ctx context.Context, alias string, alerter *health.Alerter, firstAt map[string]time.Time) {
	cfg := s.config()
	h := cfg.Hosts[alias]
	if h == nil || cfg.MonitorFor(alias).Mode != config.MonitorModeAlways {
		return
	}
	policy := cfg.HealthFor(alias)
	dctx, cancel := context.WithTimeout(ctx, policy.Timeout+30*time.Second)
	defer cancel()
	client, err := s.dial(dctx, h, false)
	if err != nil {
		// Unreachable host: the four fixed checks include a dropped
		// connection; report that condition, then try again next round.
		now := time.Now()
		alerts := alerter.Evaluate(health.Sample{}, health.StateDisconnected, monitorWorkerSource)
		s.recordWorkerAlerts(alias, alerts, firstAt, now)
		return
	}
	defer client.Close()

	col := health.NewCollector(alias, func(ctx context.Context, command string) (string, error) {
		return execHealthOn(ctx, client.Client, command)
	})
	col.Timeout = policy.Timeout
	col.Retries = policy.Retries
	col.Services = policy.Services
	col.Ring = health.NewRing(2)

	res, cerr := col.Collect(dctx)
	if cerr != nil {
		now := time.Now()
		state := health.StateConnected
		if transportClosed(cerr) {
			state = health.StateDisconnected
		}
		alerts := alerter.Evaluate(health.Sample{}, state, monitorWorkerSource)
		s.recordWorkerAlerts(alias, alerts, firstAt, now)
		return
	}
	// Persist the sample when the host opted into save.
	if w := s.monitorWriterFor(alias); w != nil {
		w.append(res.Sample)
	}
	now := time.Now()
	alerts := alerter.Evaluate(res.Sample, health.StateConnected, monitorWorkerSource)
	s.recordWorkerAlerts(alias, alerts, firstAt, now)
}

// recordWorkerAlerts writes each Fresh alert to the alerts store and, for the
// webhook, delivers it. A cleared alert takes its incident start from the map
// the firing alert recorded.
func (s *Server) recordWorkerAlerts(alias string, alerts []health.Alert, firstAt map[string]time.Time, now time.Time) {
	cfg := s.config()
	policy := cfg.MonitorFor(alias)
	dir := alertDir(policy, alias)
	for _, al := range alerts {
		if !al.Fresh {
			continue
		}
		key := health.Key(al.Kind, al.Target)
		var start time.Time
		if al.Cleared {
			start = firstAt[key]
			delete(firstAt, key)
		} else {
			start = al.At
			firstAt[key] = start
		}
		rec := alertRecordOf(alias, al, start, now, monitorWorkerTrigger, monitorWorkerSource, s.redact)
		// The alert record is always kept for an always-mode host: it is the
		// judgement (a few rows per incident), not the raw samples, and the
		// panel's alerts view reads it. monitor.save only governs the raw
		// samples.
		if dir != "" {
			if err := appendAlert(dir, rec); err != nil {
				s.log.Printf("alerts: host %s: %v", alias, err)
			} else {
				// The alerts subscription topic carries the row that just
				// landed on disk: a firing alert or its recovery, never a
				// raw sample (see publishAlert).
				s.publishAlert(rec)
			}
		}
		s.deliverWebhook(alias, al, now)
	}
}

// pruneHostMonitor drops raw-*.jsonl.gz shards and alerts-*.jsonl.gz files of
// days older than retainDays, plus runs recorded before the cut-off. It is
// best effort: a file that cannot be removed is counted and logged.
func (s *Server) pruneHostMonitor(root, alias string, retainDays int, now time.Time) int {
	if root == "" || retainDays <= 0 {
		return 0
	}
	dir := alertDir(config.ResolvedMonitor{Dir: root}, alias)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := now.AddDate(0, 0, -retainDays)
	removed := 0
	for _, e := range entries {
		name := e.Name()
		day, ok := shardDay(name)
		if !ok {
			continue
		}
		if day.Before(cutoff.Truncate(24 * time.Hour)) {
			if os.Remove(filepath.Join(dir, name)) == nil {
				removed++
			}
		}
	}
	if removed > 0 && s.log != nil {
		s.log.Printf("monitor: host %s: pruned %d file(s) older than %d days", alias, removed, retainDays)
	}
	return removed
}

// shardDay parses the day out of raw-YYYY-MM-DD.<pid>.jsonl.gz or
// alerts-YYYY-MM-DD.jsonl.gz.
func shardDay(name string) (time.Time, bool) {
	var rest string
	switch {
	case strings.HasPrefix(name, "raw-") && strings.HasSuffix(name, ".jsonl.gz"):
		rest = strings.TrimSuffix(strings.TrimPrefix(name, "raw-"), ".jsonl.gz")
		if i := strings.IndexByte(rest, '.'); i >= 0 {
			rest = rest[:i]
		}
	case strings.HasPrefix(name, alertPrefix) && strings.HasSuffix(name, alertSuffix):
		rest = strings.TrimSuffix(strings.TrimPrefix(name, alertPrefix), alertSuffix)
	default:
		return time.Time{}, false
	}
	day, err := time.Parse("2006-01-02", rest)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}
