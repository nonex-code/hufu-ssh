package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestHandleHealthRedactsAndBounds(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{
  "hosts": {
    "a": {"addr": "127.0.0.1:22", "user": "u", "auth": {"type": "password", "password": "hunter2"}}
  }
}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: filepath.Join(dir, "audit.log")})
	if err != nil {
		t.Fatal(err)
	}

	ring := health.NewRing(3)
	// Raw remote output is where a secret could leak; keep it large enough to
	// also exercise the size cap.
	ring.Add(health.Sample{
		Time: time.Now(), OS: "freebsd", Raw: strings.Repeat("hunter2 ", 3000),
	})
	hs := &healthSampler{
		id:         "a#1",
		host:       "a",
		interval:   15 * time.Second,
		thresholds: health.DefaultThresholds(),
		collector:  &health.Collector{Ring: ring},
		source:     healthSource,
		state:      health.StateConnected,
		status:     health.StatusUnsupported,
		reason:     "auth failed with hunter2",
	}
	s.healthByID[hs.id] = hs

	resp := s.handleHealth(context.Background(), proto.Request{Op: proto.OpHealth, Host: "a", SessionID: "a#1"})
	if resp.Error != nil || resp.Health == nil {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Health.Current == nil {
		t.Fatal("the current sample was dropped")
	}
	if strings.Contains(resp.Health.Current.Raw, "hunter2") || strings.Contains(resp.Health.Reason, "hunter2") {
		t.Fatalf("secret leaked: %+v", resp.Health)
	}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > health.MaxToolBytes+2048 {
		t.Fatalf("health reply is %d bytes", len(body))
	}
}

func TestStopHealthSamplerReleasesRegistry(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: filepath.Join(dir, "audit.log")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sh := &Shell{host: "a", srv: s}
	hs := &healthSampler{
		id:        "a#1",
		host:      "a",
		collector: &health.Collector{Ring: health.NewRing(2)},
		ctx:       ctx,
		cancel:    cancel,
	}
	s.healthByID[hs.id] = hs
	s.healthBySh[sh] = hs

	s.stopHealthSampler(sh)
	if len(s.healthByID) != 0 || len(s.healthBySh) != 0 {
		t.Fatalf("registry kept the closed session: %d/%d", len(s.healthByID), len(s.healthBySh))
	}
	if s.healthSamplerFor("a", "a#1") != nil {
		t.Fatal("a stopped session id still resolves")
	}
}

// sampleOK is the smallest Linux round the parser accepts as StatusOK.
const sampleOK = `## hufu:os
Linux
## hufu:meminfo
MemTotal:       1000 kB
MemFree:         500 kB
## hufu:end
`

// newTestSampler wires a sampler around a collector whose Exec is exec, on a
// bare Server so stopHealthSampler has a registry to clean.
func newTestSampler(t *testing.T, exec health.ExecFunc, state string) (*Server, *Shell, *healthSampler) {
	t.Helper()
	srv := &Server{healthByID: map[string]*healthSampler{}, healthBySh: map[*Shell]*healthSampler{}}
	sh := &Shell{host: "a", srv: srv}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	col := health.NewCollector("a", exec)
	col.Timeout = 50 * time.Millisecond
	col.Retries = 0
	col.Ring = health.NewRing(3)
	hs := &healthSampler{
		id: "a#1", host: "a", sh: sh, interval: 15 * time.Second,
		thresholds: health.DefaultThresholds(),
		collector:  col,
		alerter:    health.NewAlerter(time.Minute, health.DefaultServices),
		source:     healthSource,
		ctx:        ctx, cancel: cancel,
		state: state, status: health.StatusSampling,
	}
	srv.healthMu.Lock()
	srv.healthByID[hs.id] = hs
	srv.healthBySh[sh] = hs
	srv.healthMu.Unlock()
	return srv, sh, hs
}

// samplerFields reads the sampler state under its lock.
func samplerFields(hs *healthSampler) (state, status, reason string, fresh, alerts []health.Alert) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	return hs.state, hs.status, hs.reason,
		append([]health.Alert{}, hs.fresh...), append([]health.Alert{}, hs.alerts...)
}

func samplerRegistered(srv *Server, sh *Shell, hs *healthSampler) bool {
	srv.healthMu.Lock()
	defer srv.healthMu.Unlock()
	return srv.healthBySh[sh] == hs
}

func hasConnectionAlert(alerts []health.Alert) bool {
	for _, al := range alerts {
		if al.Kind == health.AlertConnection {
			return true
		}
	}
	return false
}

// #28: a collection round that times out is a *sampling* failure, not a
// dropped SSH connection. The session is up (the command was only slow), so
// the state must not flip to disconnected and no connection alert may fire.
func TestCaptureTimeoutIsASamplingFailureNotADisconnect(t *testing.T) {
	var slow atomic.Bool
	slow.Store(true)
	exec := func(context.Context, string) (string, error) {
		if slow.Load() {
			return "", context.DeadlineExceeded
		}
		return sampleOK, nil
	}
	srv, sh, hs := newTestSampler(t, exec, health.StateConnected)
	hs.collector.MaxFailed = 10

	hs.capture()
	state, status, reason, fresh, alerts := samplerFields(hs)
	if state != health.StateConnected {
		t.Fatalf("a timed-out round set state %q, want %q: the SSH session is still up", state, health.StateConnected)
	}
	if status != health.StatusError || reason == "" {
		t.Fatalf("status/reason = %q/%q, want an error with a reason", status, reason)
	}
	if len(fresh) != 0 {
		t.Fatalf("a timed-out round produced fresh alerts: %+v", fresh)
	}
	if hasConnectionAlert(alerts) {
		t.Fatalf("a timed-out round raised a connection alert: %+v", alerts)
	}
	if !samplerRegistered(srv, sh, hs) {
		t.Fatal("a timed-out round stopped the sampler")
	}
	snap := hs.snapshot()
	if snap.ConnectionState != health.StateConnected || snap.Status != health.StatusError {
		t.Fatalf("snapshot state/status = %q/%q", snap.ConnectionState, snap.Status)
	}

	// The host answers again: the sampler recovers without a reconnect.
	slow.Store(false)
	hs.capture()
	snap = hs.snapshot()
	if snap.ConnectionState != health.StateConnected || snap.Status != health.StatusOK || snap.Current == nil {
		t.Fatalf("after recovery: state %q status %q current %v", snap.ConnectionState, snap.Status, snap.Current)
	}
}

// #28: the circuit breaker trips on a slow host, not on a dead link: an open
// breaker is a sampling failure too.
func TestCaptureCircuitBreakerIsNotADisconnect(t *testing.T) {
	exec := func(context.Context, string) (string, error) { return "", context.DeadlineExceeded }
	_, _, hs := newTestSampler(t, exec, health.StateConnected)
	hs.collector.MaxFailed = 1
	hs.collector.ResetAfter = time.Hour

	hs.capture() // the first failure opens the breaker
	hs.capture() // the second round never reaches the host
	state, status, reason, _, alerts := samplerFields(hs)
	if state != health.StateConnected {
		t.Fatalf("a tripped breaker set state %q, want %q", state, health.StateConnected)
	}
	if status != health.StatusError || !strings.Contains(reason, "paused") {
		t.Fatalf("status/reason = %q/%q, want the open breaker's error", status, reason)
	}
	if hasConnectionAlert(alerts) {
		t.Fatalf("an open breaker raised a connection alert: %+v", alerts)
	}
}

// #28: a dead transport is the one failure that is a dropped connection: it
// sets the state, raises the alert and stops the sampler.
func TestCaptureTransportLossIsADisconnect(t *testing.T) {
	exec := func(context.Context, string) (string, error) {
		return "", errors.New("ssh: connection lost")
	}
	srv, sh, hs := newTestSampler(t, exec, health.StateConnected)
	hs.collector.MaxFailed = 10

	hs.capture()
	state, status, _, fresh, alerts := samplerFields(hs)
	if state != health.StateDisconnected {
		t.Fatalf("state = %q, want %q", state, health.StateDisconnected)
	}
	if status != health.StatusError {
		t.Fatalf("status = %q", status)
	}
	if !hasConnectionAlert(alerts) || !hasConnectionAlert(fresh) {
		t.Fatalf("a dead transport must raise the connection alert: alerts %+v fresh %+v", alerts, fresh)
	}
	// The sampler stops itself once the transport is gone.
	deadline := time.Now().Add(2 * time.Second)
	for samplerRegistered(srv, sh, hs) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if samplerRegistered(srv, sh, hs) {
		t.Fatal("the sampler survived a dead transport")
	}
}
