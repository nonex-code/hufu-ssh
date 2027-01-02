package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// monitorWriter persists one host's samples from this daemon process.
//
// Persistence is off by default (monitor.save): a writer only exists for a
// host whose policy opted in, and a temporary connection never gets one. The
// daemon is the only writer (the window reads through it), so two processes
// writing the same host is the rare case the pid shards cover.
type monitorWriter struct {
	store *monitor.Store
	alias string
	logf  func(format string, args ...any)

	mu   sync.Mutex
	runs []string // open run ids, one per sampler of the host
}

// monitorWriterFor returns the host's writer, creating the store on first use.
// nil means "do not persist this host": save is off, monitoring is off, the
// store cannot be created, or the connection is temporary.
func (s *Server) monitorWriterFor(alias string) *monitorWriter {
	policy := s.config().MonitorFor(alias)
	if !policy.Save || !policy.Enabled || policy.Dir == "" {
		return nil
	}
	if s.tempHost(alias) != nil {
		return nil // a connection the window did not save leaves no trace
	}
	key := monitor.SanitizeHostKey(alias)
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	if w, ok := s.monitorWriters[key]; ok {
		return w
	}
	st, err := monitor.Open(policy.Dir, alias)
	if err != nil {
		s.log.Printf("monitor: host %s: %v", alias, err)
		return nil
	}
	w := &monitorWriter{store: st, alias: alias, logf: s.log.Printf}
	if s.monitorWriters == nil {
		s.monitorWriters = map[string]*monitorWriter{}
	}
	s.monitorWriters[key] = w
	return w
}

// append writes one sample; an error is logged, never fatal: losing a stored
// point must not break the live sampler.
func (w *monitorWriter) append(sm health.Sample) {
	if w == nil {
		return
	}
	if err := w.store.Append(sm); err != nil && w.logf != nil {
		w.logf("monitor: host %s: %v", w.alias, err)
	}
}

// openRun records the start of a recording interval for one sampler.
func (w *monitorWriter) openRun(app string, start time.Time) string {
	if w == nil {
		return ""
	}
	id, err := w.store.OpenRun(monitor.Run{Start: start, App: app})
	if err != nil {
		return ""
	}
	w.mu.Lock()
	w.runs = append(w.runs, id)
	w.mu.Unlock()
	return id
}

// closeRun records the end of a recording interval. It is idempotent.
func (w *monitorWriter) closeRun(id string, at time.Time) {
	if w == nil || id == "" {
		return
	}
	_ = w.store.CloseRun(id, at)
	w.mu.Lock()
	for i, open := range w.runs {
		if open == id {
			w.runs = append(w.runs[:i], w.runs[i+1:]...)
			break
		}
	}
	w.mu.Unlock()
}

// ── protocol handler and the window's in-process entry point ───────────────

// handleMonitorHistory answers OpMonitorHistory. It is read-only and needs no
// approval (like OpHealth). It reads the disk, so the dispatch path runs it
// on the request goroutine and the window calls monitorHistory from its own
// goroutine (never the UI thread).
func (s *Server) handleMonitorHistory(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	hist, err := s.monitorHistory(ctx, req.Host, req.Range, req.SinceS, req.UntilS, req.StepS)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, req.Host)
	}
	monitor.TrimHistory(&hist, health.MaxToolBytes)
	return proto.Response{OK: true, Host: req.Host, Monitor: &hist}
}

// handleMonitorPurge answers OpMonitorPurge: it deletes the host's stored
// history. Deleting data is a state-changing action, so it goes through the
// same approval gate as OpSample and is audited like any explicit call — the
// read-only OpMonitorHistory cannot delete anything.
func (s *Server) handleMonitorPurge(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	approval, denied := s.gate(ctx, h, proto.Approval{
		Op:      proto.OpMonitorPurge,
		Command: "delete the stored monitoring history of " + h.Alias,
	}, gateForce(req, false), req.SourceOrDefault())
	if denied != nil {
		return *denied
	}
	cov, err := s.purgeMonitor(h.Alias)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, req.Host)
	}
	hist := monitor.History{Host: h.Alias, Range: "all", Coverage: cov}
	return proto.Response{OK: true, Host: req.Host, Monitor: &hist, Approval: approval}
}

// purgeMonitor deletes the stored history of host and answers the now empty
// coverage. It is the one implementation behind OpMonitorPurge and the
// window's clear button (the window calls it in-process: the click is the
// human decision, so it needs no approval dialog).
func (s *Server) purgeMonitor(host string) (monitor.Coverage, error) {
	policy := s.config().MonitorFor(host)
	if policy.Dir == "" {
		return monitor.Coverage{State: monitor.StateNotRunning}, nil
	}
	st, ok := monitor.OpenRead(policy.Dir, host)
	if !ok {
		return monitor.Coverage{State: monitor.StateNotRunning}, nil
	}
	if err := st.Purge(); err != nil {
		return monitor.Coverage{}, err
	}
	cov, err := st.Coverage()
	if err != nil {
		return monitor.Coverage{State: monitor.StateNotRunning}, nil
	}
	return cov, nil
}

// maxHistoryPoints is the bucket count the default step aims for.
const maxHistoryPoints = 240

// defaultHistoryStep picks a bucket width for a span: the smallest of the
// nice steps that keeps the point count at or below maxHistoryPoints.
func defaultHistoryStep(span time.Duration) time.Duration {
	steps := []time.Duration{
		15 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute,
		15 * time.Minute, 30 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour,
	}
	for _, st := range steps {
		if span <= 0 || span/st <= maxHistoryPoints {
			return st
		}
	}
	return steps[len(steps)-1]
}

// historyRange resolves a named range or explicit seconds into [from, to] and
// the label stored on the answer.
func historyRange(rng string, sinceS, untilS int64, now time.Time) (string, time.Time, time.Time) {
	name := rng
	var from, to time.Time
	switch rng {
	case "", "realtime":
		if rng == "" {
			name = "realtime"
		}
		from = now.Add(-30 * time.Minute)
	case "1h":
		from = now.Add(-time.Hour)
	case "24h":
		from = now.Add(-24 * time.Hour)
	case "7d":
		from = now.Add(-7 * 24 * time.Hour)
	case "all":
		from = time.Time{}
	case "custom":
		from = time.Time{}
	default:
		// An unknown label is a custom query: the seconds decide.
		from = time.Time{}
		if name == "" {
			name = "custom"
		}
	}
	if sinceS > 0 {
		from = time.Unix(sinceS, 0)
		if name == "1h" || name == "24h" || name == "7d" || name == "realtime" || name == "" {
			name = "custom"
		}
	}
	if untilS > 0 {
		to = time.Unix(untilS, 0)
	}
	return name, from, to
}

// monitorHistory is the one implementation behind OpMonitorHistory and the
// window's Shell.MonitorHistory. It never errors because a host has no
// history: an empty store answers ok with coverage.state "not_running". The
// scan stops when ctx is cancelled: a year of shards is a lot of lines to
// parse for a caller that is already gone.
func (s *Server) monitorHistory(ctx context.Context, host, rng string, sinceS, untilS int64, stepS int) (monitor.History, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	name, from, to := historyRange(rng, sinceS, untilS, now)
	policy := s.config().MonitorFor(host)
	empty := monitor.History{
		Host: host, Range: name, From: from, To: to,
		Coverage: monitor.Coverage{State: monitor.StateNotRunning},
	}
	if policy.Dir == "" {
		return empty, nil
	}
	st, ok := monitor.OpenRead(policy.Dir, host)
	if !ok {
		return empty, nil
	}
	samples, err := st.ReadRangeContext(ctx, from, to)
	if err != nil {
		return monitor.History{}, err
	}
	cov, err := st.CoverageContext(ctx)
	if err != nil {
		return monitor.History{}, err
	}
	step := time.Duration(stepS) * time.Second
	if step <= 0 {
		span := now.Sub(from)
		if !from.IsZero() && cov.First.Before(from) {
			span = now.Sub(from)
		}
		if from.IsZero() && !cov.First.IsZero() {
			span = now.Sub(cov.First)
		}
		step = defaultHistoryStep(span)
	}
	hist := empty
	hist.StepS = int(step / time.Second)
	hist.Coverage = cov
	hist.Points = len(samples)
	hist.Series = monitor.Aggregate(samples, from, to, step)
	return hist, nil
}

// MonitorHistory answers a history query for the window (in-process). The
// window calls it from a goroutine and fills its state through onMain: the UI
// thread never touches the disk. Going through the same monitorHistory as the
// protocol keeps one behaviour and one shape.
func (sh *Shell) MonitorHistory(ctx context.Context, rng string, sinceS, untilS int64, stepS int) (proto.MonitorHistory, error) {
	if sh == nil || sh.srv == nil {
		return proto.MonitorHistory{}, errf(proto.ErrUnknownHost, "no daemon")
	}
	return sh.srv.monitorHistory(ctx, sh.host, rng, sinceS, untilS, stepS)
}

// PurgeMonitor deletes the host's stored history (the panel's clear button).
// It is the only caller of the store's purge besides OpMonitorPurge, and it
// needs no approval dialog: the human clicked the button. Nothing deletes
// automatically.
func (sh *Shell) PurgeMonitor(ctx context.Context) error {
	if sh == nil || sh.srv == nil {
		return errf(proto.ErrUnknownHost, "no daemon")
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	_, err := sh.srv.purgeMonitor(sh.host)
	return err
}
