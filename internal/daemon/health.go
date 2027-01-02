package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// healthSource labels samples collected behind a live window session.
const healthSource = "daemon session sampler"

// onDemandSource labels samples collected by ssh_sample, which needs no window.
const onDemandSource = "on-demand ssh_sample"

// A single tool call cannot hold a daemon goroutine for hours.
const (
	maxSampleInterval = 5 * time.Minute
	maxSampleTimeout  = 10 * time.Minute
)

// healthSampler is the collector bound to one interactive session. It starts
// when the shell opens, keeps a bounded ring of samples and stops (releasing
// the ring) when the shell closes.
type healthSampler struct {
	id         string
	host       string
	sh         *Shell
	interval   time.Duration
	thresholds health.Thresholds
	collector  *health.Collector
	alerter    *health.Alerter
	source     string
	notify     bool

	// Monitoring extras: deepInterval 0 means deep sampling is off, and the
	// writer is nil unless the host opted into persistence (monitor.save).
	deepInterval time.Duration
	writer       *monitorWriter
	runID        string

	created time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}

	mu     sync.Mutex
	state  string
	status string
	reason string
	at     time.Time
	alerts []health.Alert
	fresh  []health.Alert
	// deep is the latest deep sample (nil until one ran, or always when deep
	// sampling is off); it is attached to the current sample.
	deep *health.Deep
}

// startHealthSampler starts sampling a freshly opened shell. It is called from
// OpenShell (the connection exists at that point) and is a no-op for a server
// built without health support.
func (s *Server) startHealthSampler(sh *Shell) *healthSampler {
	if s == nil || sh == nil {
		return nil
	}
	policy := s.config().HealthFor(sh.host)
	mon := s.config().MonitorFor(sh.host)
	if !mon.Enabled {
		// Monitoring is switched off for this host: no sampler, no samples.
		// ssh_health then answers "no_session", which is the truth.
		return nil
	}
	interval := policy.Interval
	if mon.Interval > 0 {
		interval = mon.Interval
	}
	ctx, cancel := context.WithCancel(context.Background())
	hs := &healthSampler{
		id:           fmt.Sprintf("%s#%d", sh.host, s.healthSeq.Add(1)),
		host:         sh.host,
		sh:           sh,
		interval:     interval,
		thresholds:   health.Thresholds{Warn: policy.Warn, Crit: policy.Crit},
		alerter:      health.NewAlerter(policy.Cooldown, policy.Services).WithThresholds(policy.Warn, policy.Crit),
		source:       healthSource,
		notify:       policy.Notify,
		created:      time.Now(),
		ctx:          ctx,
		cancel:       cancel,
		wake:         make(chan struct{}, 1),
		done:         make(chan struct{}),
		state:        health.StateSampling,
		status:       health.StatusSampling,
		deepInterval: mon.DeepInterval,
	}
	col := health.NewCollector(sh.host, sh.execHealth)
	col.Services = policy.Services
	col.Timeout = policy.Timeout
	col.Retries = policy.Retries
	col.Ring = health.NewRing(policy.Retain)
	hs.collector = col

	// Persistence is opt-in (monitor.save); a temporary connection never gets
	// a store. The run interval stays open while this session lives.
	if w := s.monitorWriterFor(sh.host); w != nil {
		hs.writer = w
		hs.runID = w.openRun("agent", time.Now())
	}

	s.healthMu.Lock()
	s.healthByID[hs.id] = hs
	s.healthBySh[sh] = hs
	s.healthMu.Unlock()

	go hs.loop()
	return hs
}

// stopHealthSampler stops the sampler of a shell and releases its buffer. The
// session id stops resolving: nothing about a closed session is kept.
func (s *Server) stopHealthSampler(sh *Shell) {
	if s == nil || sh == nil {
		return
	}
	s.healthMu.Lock()
	hs := s.healthBySh[sh]
	if hs != nil {
		delete(s.healthBySh, sh)
		delete(s.healthByID, hs.id)
	}
	s.healthMu.Unlock()
	if hs != nil {
		// Cancelling stops the loop; dropping the registry entry is what
		// releases the ring buffer (the goroutine holds the last reference).
		hs.cancel()
		// Close the recording interval: the client is no longer recording
		// this host, which is what the panel reads as "not running".
		if hs.writer != nil {
			hs.writer.closeRun(hs.runID, time.Now())
		}
	}
}

// healthSamplerFor resolves a session id, or the most recent session of the
// host when id is empty.
func (s *Server) healthSamplerFor(host, id string) *healthSampler {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if id != "" {
		hs := s.healthByID[id]
		if hs != nil && hs.host == host {
			return hs
		}
		return nil
	}
	var best *healthSampler
	for _, hs := range s.healthByID {
		if hs.host != host {
			continue
		}
		if best == nil || hs.created.After(best.created) {
			best = hs
		}
	}
	return best
}

// transportClosed recognizes the errors a dead SSH transport produces. A
// command timeout keeps the session; a lost connection releases the sampler.
func transportClosed(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"connection lost", "use of closed", "closed network connection", "eof", "broken pipe", "connection reset"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// loop samples immediately (so the panel has data at once) and then on the
// configured interval or when a manual refresh asks. Deep sampling, when
// configured, ticks on its own slower timer.
func (hs *healthSampler) loop() {
	defer close(hs.done)
	hs.capture()
	if hs.deepInterval > 0 {
		hs.captureDeep()
	}
	ticker := time.NewTicker(hs.interval)
	defer ticker.Stop()
	var deepC <-chan time.Time
	if hs.deepInterval > 0 {
		deepTicker := time.NewTicker(hs.deepInterval)
		defer deepTicker.Stop()
		deepC = deepTicker.C
	}
	for {
		select {
		case <-hs.ctx.Done():
			return
		case <-ticker.C:
		case <-deepC:
			hs.captureDeep()
			continue
		case <-hs.wake:
		}
		hs.capture()
	}
}

// captureDeep runs one deep round (top processes, disk IO, open files). It is
// best effort: a failed deep round leaves the previous one in place.
func (hs *healthSampler) captureDeep() {
	if hs.collector == nil {
		return
	}
	deep, err := hs.collector.DeepCollect(hs.ctx)
	if err != nil {
		return
	}
	hs.mu.Lock()
	hs.deep = &deep
	hs.mu.Unlock()
}

// capture runs one collection round and updates the state the snapshot serves.
func (hs *healthSampler) capture() {
	res, err := hs.collector.Collect(hs.ctx)
	now := time.Now()

	hs.mu.Lock()
	hs.at = now
	if err != nil {
		if hs.ctx.Err() != nil {
			hs.mu.Unlock()
			return // the session is closing; not a connection failure
		}
		hs.status = health.StatusError
		hs.reason = err.Error()
		hs.fresh = nil
		// Only a dead transport means the SSH connection dropped (one of the
		// four fixed checks). A round the host failed to answer -- the
		// collection command timed out, or the circuit breaker tripped -- is
		// a *sampling* failure: the session is still up, so the state stays
		// what it was and no connection alert fires. (issue #28)
		if !transportClosed(err) {
			hs.alerts = hs.alerter.Active()
			hs.mu.Unlock()
			return
		}
		hs.state = health.StateDisconnected
		hs.fresh = hs.alerter.ConnectionLost(now, hs.source)
		hs.alerts = hs.alerter.Active()
		sh := hs.sh
		hs.mu.Unlock()
		go sh.srv.stopHealthSampler(sh)
		return
	}
	hs.state = health.StateConnected
	hs.status = res.Status
	hs.reason = res.Reason
	hs.fresh = hs.alerter.Evaluate(res.Sample, hs.state, hs.source)
	hs.alerts = hs.alerter.Active()
	sample := res.Sample
	if hs.deep != nil {
		sample.Deep = hs.deep
	}
	writer := hs.writer
	hs.mu.Unlock()

	// Persisting goes after the lock is released: a slow disk must not block
	// the window's snapshot read. Off unless the host opted in.
	if writer != nil {
		writer.append(sample)
	}
}

// snapshot assembles the unified structure from the ring plus the sampler
// state.
func (hs *healthSampler) snapshot() proto.HealthSnapshot {
	samples := hs.collector.Ring.Samples()
	hs.mu.Lock()
	state, status, reason := hs.state, hs.status, hs.reason
	alerts := append([]health.Alert{}, hs.alerts...)
	fresh := append([]health.Alert{}, hs.fresh...)
	deep := hs.deep
	hs.mu.Unlock()

	if state == "" {
		state = health.StateDisconnected
	}
	snap := health.BuildSnapshot(hs.host, hs.id, samples, hs.thresholds, state, status, reason, hs.source, hs.interval, hs.collector.Ring.Baseline())
	if len(samples) > 0 {
		snap.TS = samples[len(samples)-1].Time
	} else {
		snap.TS = time.Now()
	}
	// The ring holds the heartbeat samples; the latest deep round rides along
	// on the current sample so the panel can show it without a second query.
	if snap.Current != nil && snap.Current.Deep == nil && deep != nil {
		cur := *snap.Current
		cur.Deep = deep
		snap.Current = &cur
	}

	// Mark the alerts that just fired and append the recoveries, which are
	// not part of the active set.
	freshByKey := map[string]health.Alert{}
	for _, f := range fresh {
		freshByKey[health.Key(f.Kind, f.Target)] = f
	}
	for i := range alerts {
		if f, ok := freshByKey[health.Key(alerts[i].Kind, alerts[i].Target)]; ok {
			alerts[i].Fresh = f.Fresh
		}
	}
	for _, f := range fresh {
		if f.Cleared {
			alerts = append(alerts, f)
		}
	}
	snap.Alerts = alerts
	snap.Notify = hs.notify
	return snap
}

// wakeUp asks the sampler for a round now, without blocking the window.
func (hs *healthSampler) wakeUp() {
	select {
	case hs.wake <- struct{}{}:
	default:
	}
}

// execHealth runs the collection command over the shell's own SSH connection:
// one extra channel on an authenticated connection, not a second login.
func (sh *Shell) execHealth(ctx context.Context, command string) (string, error) {
	return execHealthOn(ctx, sh.client.Client, command)
}

// execHealthOn runs the collection command over client and stops waiting when
// ctx is done, so a hung host cannot keep the goroutine (or the channel) alive.
func execHealthOn(ctx context.Context, client *ssh.Client, command string) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := sess.Output(command)
		ch <- result{out: out, err: err}
	}()
	select {
	case r := <-ch:
		return string(r.out), r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ── methods the window (in-process) and the agent use ──────────────────────

// HealthID is the session id the AI tools can ask for.
func (sh *Shell) HealthID() string {
	sh.srv.healthMu.Lock()
	hs := sh.srv.healthBySh[sh]
	sh.srv.healthMu.Unlock()
	if hs == nil {
		return ""
	}
	return hs.id
}

// HealthInterval is the configured sampling interval of this session.
func (sh *Shell) HealthInterval() time.Duration {
	sh.srv.healthMu.Lock()
	hs := sh.srv.healthBySh[sh]
	sh.srv.healthMu.Unlock()
	if hs == nil {
		return config.DefaultHealthInterval
	}
	return hs.interval
}

// HealthSnapshot reads the session's current health, without touching the
// network. The window polls it on the main thread's watch loop.
func (sh *Shell) HealthSnapshot() proto.HealthSnapshot {
	sh.srv.healthMu.Lock()
	hs := sh.srv.healthBySh[sh]
	sh.srv.healthMu.Unlock()
	if hs == nil {
		policy := sh.srv.config().HealthFor(sh.host)
		return health.NoSessionSnapshot(sh.host, "", time.Now(), health.Thresholds{Warn: policy.Warn, Crit: policy.Crit})
	}
	return hs.snapshot()
}

// SampleHealthNow asks the session's sampler for an immediate round; the next
// HealthSnapshot shows it.
func (sh *Shell) SampleHealthNow() {
	sh.srv.healthMu.Lock()
	hs := sh.srv.healthBySh[sh]
	sh.srv.healthMu.Unlock()
	if hs != nil {
		hs.wakeUp()
	}
}

// ── protocol handlers ───────────────────────────────────────────────────────

// healthThresholds is the pair the no-session answer carries.
func (s *Server) healthThresholds(alias string) health.Thresholds {
	policy := s.config().HealthFor(alias)
	return health.Thresholds{Warn: policy.Warn, Crit: policy.Crit}
}

func (s *Server) handleHealth(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	hs := s.healthSamplerFor(req.Host, req.SessionID)
	var snap proto.HealthSnapshot
	if hs == nil {
		snap = health.NoSessionSnapshot(req.Host, req.SessionID, time.Now().UTC(), s.healthThresholds(req.Host))
	} else {
		snap = hs.snapshot()
	}
	health.RedactSnapshot(&snap, s.secretList())
	health.TrimSnapshot(&snap, health.MaxToolBytes)
	return proto.Response{OK: true, Host: req.Host, Health: &snap}
}

// handleSample is ssh_sample: N on-demand collections with no window session,
// spaced by the requested interval. It goes through the same approval gate and
// audit trail as exec, and the dial is an ordinary non-human connection.
func (s *Server) handleSample(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	policy := s.config().HealthFor(h.Alias)

	n := req.Samples
	if n <= 0 {
		n = 3
	}
	if n > 10 {
		n = 10
	}
	interval := time.Duration(req.Interval) * time.Second
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if interval > maxSampleInterval {
		return fail(proto.ErrUsage, "interval_s is too large", req.Host)
	}

	approval, denied := s.gate(ctx, h, proto.Approval{
		Op:      proto.OpSample,
		Command: "collect health metrics (" + fmt.Sprint(n) + " samples)",
	}, gateForce(req, false), req.SourceOrDefault())
	if denied != nil {
		return *denied
	}

	total := time.Duration(req.Timeout) * time.Second
	if total <= 0 {
		total = time.Duration(n)*interval + policy.Timeout + 10*time.Second
	}
	if total > maxSampleTimeout {
		return fail(proto.ErrUsage, "timeout_s is too large", req.Host)
	}
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()

	client, err := s.dial(ctx, h, false)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, req.Host)
	}
	defer client.Close()

	col := health.NewCollector(h.Alias, func(ctx context.Context, command string) (string, error) {
		return execHealthOn(ctx, client.Client, command)
	})
	col.Timeout = policy.Timeout
	col.Retries = policy.Retries
	col.Ring = health.NewRing(n)
	col.Services = policy.Services

	var lastErr error
	for i := 0; i < n; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				lastErr = ctx.Err()
				i = n
				continue
			case <-time.After(interval):
			}
		}
		if _, err := col.Collect(ctx); err != nil {
			lastErr = err
			break
		}
	}

	samples := col.Ring.Samples()
	state, status, reason := health.StateConnected, health.StatusOK, ""
	switch {
	case len(samples) == 0:
		// Nothing came back. The dial went through, so a collection that
		// timed out or failed is a sampling error, not a dropped connection:
		// only a transport error says the SSH link is gone. (issue #28)
		if lastErr != nil && transportClosed(lastErr) {
			state = health.StateDisconnected
		}
		status = health.StatusError
		if lastErr != nil {
			reason = lastErr.Error()
		} else {
			reason = "the host returned no sample"
		}
	case lastErr != nil:
		status = health.StatusPartial
		reason = fmt.Sprintf("stopped after %d of %d samples: %v", len(samples), n, lastErr)
	}
	snap := health.BuildSnapshot(h.Alias, "", samples, health.Thresholds{Warn: policy.Warn, Crit: policy.Crit},
		state, status, reason, onDemandSource, interval)
	snap.IntervalS = int(interval / time.Second)
	snap.Notify = policy.Notify
	if len(samples) > 0 {
		alerter := health.NewAlerter(policy.Cooldown, policy.Services).WithThresholds(policy.Warn, policy.Crit)
		snap.Alerts = alerter.Evaluate(samples[len(samples)-1], state, onDemandSource)
	}
	health.RedactSnapshot(&snap, s.secretList())
	health.TrimSnapshot(&snap, health.MaxToolBytes)

	if len(samples) == 0 {
		code := proto.ErrRemote
		if errors.Is(lastErr, context.DeadlineExceeded) {
			code = proto.ErrTimeout
		} else if errors.Is(lastErr, health.ErrCircuitOpen) {
			code = proto.ErrUnsupported
		}
		resp := fail(code, reason, req.Host)
		resp.Health = &snap
		resp.Approval = approval
		return resp
	}
	return proto.Response{OK: true, Host: req.Host, Health: &snap, Approval: approval}
}
