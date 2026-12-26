package daemon_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// fakeHealthOut is what the in-process sshd answers to a health collection
// round. Every live session's sampler gets it.
const fakeHealthOut = `# __hufu_health__
## hufu:os
Linux
## hufu:uptime
308123.45 1234567.89
## hufu:load
1.50 1.20 0.90 1/100 42
## hufu:cores
4
## hufu:cpu
cpu  1000 50 500 8000 100 20 10 0 0 0
## hufu:cpu2
cpu  1100 55 550 8500 110 22 11 0 0 0
## hufu:meminfo
MemTotal:       1048576 kB
MemFree:         100000 kB
MemAvailable:    524288 kB
SwapTotal:       102400 kB
SwapFree:         51200 kB
## hufu:df
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/sda1          10240000  9437184    800000      95% /
## hufu:dfi
Filesystem      Inodes  IUsed   IFree IUse% Mounted on
/dev/sda1       655360  600000   55360    92% /
## hufu:services
sshd=active
ssh=inactive
## hufu:users
1
## hufu:end
`

// fakeHealthDelay makes the fake sshd answer health collection slowly, for the
// timeout test. Zero answers immediately. It is atomic because the fake sshd's
// goroutines outlive the test that set it.
var fakeHealthDelay atomic.Int64

// pollSnapshot waits for a condition on the in-process snapshot.
func pollSnapshot(t *testing.T, sh interface {
	HealthSnapshot() proto.HealthSnapshot
}, cond func(proto.HealthSnapshot) bool) proto.HealthSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last proto.HealthSnapshot
	for time.Now().Before(deadline) {
		last = sh.HealthSnapshot()
		if cond(last) {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("snapshot never satisfied the condition: %+v", last)
	return last
}

func TestHealthSamplerStartsAndStopsWithSession(t *testing.T) {
	h := newHarness(t)
	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if id := sh.HealthID(); id == "" || !strings.HasPrefix(id, "local#") {
		t.Fatalf("session id = %q", id)
	}

	snap := pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Current != nil })
	if snap.Host != "local" || snap.ConnectionState != health.StateConnected {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.SessionID != sh.HealthID() {
		t.Fatalf("session id = %q, want %q", snap.SessionID, sh.HealthID())
	}
	if snap.Current.CPUPct < 23 || snap.Current.CPUPct > 24 {
		t.Fatalf("cpu = %v", snap.Current.CPUPct)
	}
	if snap.Status != health.StatusOK || snap.Thresholds.Crit != 90 {
		t.Fatalf("status/thresholds = %q/%+v", snap.Status, snap.Thresholds)
	}

	// The AI sees the same structure over the protocol, by session id and by
	// "most recent session".
	byID := h.call(t, proto.Request{Op: proto.OpHealth, Host: "local", SessionID: sh.HealthID()})
	if byID.Error != nil || byID.Health == nil {
		t.Fatalf("health call = %+v", byID)
	}
	if byID.Health.SessionID != sh.HealthID() || byID.Health.Current == nil {
		t.Fatalf("health payload = %+v", byID.Health)
	}
	latest := h.call(t, proto.Request{Op: proto.OpHealth, Host: "local"})
	if latest.Error != nil || latest.Health == nil || latest.Health.SessionID != sh.HealthID() {
		t.Fatalf("default session = %+v", latest.Health)
	}

	// Closing the connection stops the sampler and releases the buffer.
	if err := sh.Close(); err != nil {
		t.Fatal(err)
	}
	if id := sh.HealthID(); id != "" {
		t.Fatalf("a closed session still has id %q", id)
	}
	if snap := sh.HealthSnapshot(); snap.ConnectionState != health.StateNoSession {
		t.Fatalf("closed session snapshot = %+v", snap)
	}
	gone := h.call(t, proto.Request{Op: proto.OpHealth, Host: "local", SessionID: byID.Health.SessionID})
	if gone.Health == nil || gone.Health.ConnectionState != health.StateNoSession {
		t.Fatalf("session id still resolves: %+v", gone.Health)
	}
	if gone.Health.Status != health.StatusNoSession || !strings.Contains(gone.Health.Reason, "local") {
		t.Fatalf("no-session answer lacks host/reason: %+v", gone.Health)
	}
}

func TestHealthWithNoSession(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{Op: proto.OpHealth, Host: "local"})
	if resp.Error != nil {
		t.Fatalf("no session must not be an error: %+v", resp.Error)
	}
	if resp.Health == nil {
		t.Fatal("no health payload")
	}
	snap := *resp.Health
	if snap.ConnectionState != health.StateNoSession || snap.Status != health.StatusNoSession {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !strings.Contains(snap.Reason, "local") || !strings.Contains(snap.Reason, "connect") {
		t.Fatalf("reason = %q", snap.Reason)
	}
	if snap.TS.IsZero() {
		t.Fatal("no-session answer must carry a timestamp")
	}
}

func TestHealthUnknownHost(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{Op: proto.OpHealth, Host: "nope"})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestHealthRingHonoursRetain(t *testing.T) {
	h := newHarness(t)
	h.cfg.Hosts["local"].Health = &config.HealthSettings{
		Interval: config.Duration(100 * time.Millisecond),
		Retain:   3,
	}
	h.srv.SetConfig(h.cfg)

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	snap := pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Total >= 3 })
	if snap.Total > 3 {
		t.Fatalf("ring kept %d samples, want at most 3", snap.Total)
	}
	if snap.IntervalS != 0 {
		t.Fatalf("sub-second interval rounds to 0 on the wire: %d", snap.IntervalS)
	}
}

// #28: a collection round the host answered too slowly for is a sampling
// failure (status=error with a reason), not a dropped SSH connection: the
// session stays connected, no connection alert fires and the sampler keeps
// running. Only a dead transport is a disconnect (see
// TestHealthSamplerStopsWhenTransportDrops).
func TestHealthSamplerTimeoutIsNotADisconnect(t *testing.T) {
	fakeHealthDelay.Store(int64(time.Second))
	t.Cleanup(func() { fakeHealthDelay.Store(0) })

	h := newHarness(t)
	h.cfg.Hosts["local"].Health = &config.HealthSettings{
		Interval: config.Duration(50 * time.Millisecond),
		Timeout:  config.Duration(30 * time.Millisecond),
		Retries:  0,
	}
	h.srv.SetConfig(h.cfg)

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	snap := pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool {
		return s.Status == health.StatusError
	})
	if snap.ConnectionState == health.StateDisconnected {
		t.Fatalf("a collection timeout was reported as a dropped connection: %+v", snap)
	}
	if snap.ConnectionState != health.StateConnected && snap.ConnectionState != health.StateSampling {
		t.Fatalf("connection state = %q", snap.ConnectionState)
	}
	if snap.Reason == "" {
		t.Fatal("a failed collection must say why")
	}
	for _, al := range snap.Alerts {
		if al.Kind == health.AlertConnection {
			t.Fatalf("a collection timeout raised the connection alert: %+v", snap.Alerts)
		}
	}
	if sh.HealthID() == "" {
		t.Fatal("a failing sampler must stay registered until the session closes")
	}
}

func TestSampleOnDemand(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{
		Op: proto.OpSample, Host: "local", Samples: 2, Interval: 1, Timeout: 20,
	})
	if resp.Error != nil {
		t.Fatalf("sample failed: %+v", resp.Error)
	}
	if resp.Health == nil {
		t.Fatal("no health payload")
	}
	snap := *resp.Health
	if snap.ConnectionState != health.StateConnected || snap.Status != health.StatusOK {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Source != "on-demand ssh_sample" {
		t.Fatalf("source = %q", snap.Source)
	}
	if len(snap.Samples) != 2 || snap.Current == nil {
		t.Fatalf("samples = %d current = %+v", len(snap.Samples), snap.Current)
	}
	foundCPU := false
	for _, d := range snap.Deltas {
		if d.Field == "cpu" {
			foundCPU = true
		}
	}
	if !foundCPU {
		t.Fatalf("deltas = %+v", snap.Deltas)
	}
}

func TestSampleOnDemandNeedsApproval(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "always"})
	resp := h.call(t, proto.Request{Op: proto.OpSample, Host: "local", Samples: 1, Timeout: 5})
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalUnavailable {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestSampleTimeout(t *testing.T) {
	fakeHealthDelay.Store(int64(time.Second))
	t.Cleanup(func() { fakeHealthDelay.Store(0) })

	h := newHarness(t)
	h.cfg.Hosts["local"].Health = &config.HealthSettings{
		Timeout: config.Duration(50 * time.Millisecond),
		Retries: 0,
	}
	h.srv.SetConfig(h.cfg)

	start := time.Now()
	resp := h.call(t, proto.Request{Op: proto.OpSample, Host: "local", Samples: 1, Timeout: 5})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("on-demand sampling ignored the collection timeout: %s", elapsed)
	}
	if resp.Error == nil {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Health == nil || resp.Health.Status != health.StatusError {
		t.Fatalf("health payload = %+v", resp.Health)
	}
	// The dial went through; a slow command is not a dropped connection.
	if resp.Health.ConnectionState != health.StateConnected {
		t.Fatalf("connection state = %q, want %q", resp.Health.ConnectionState, health.StateConnected)
	}
}

func TestHealthSamplerStopsWhenTransportDrops(t *testing.T) {
	h := newHarness(t)
	h.cfg.Defaults.Health.Interval = config.Duration(20 * time.Millisecond)
	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	if sh.HealthID() == "" {
		t.Fatal("sampler did not start")
	}
	h.ssh.closeActive()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && sh.HealthID() != "" {
		time.Sleep(20 * time.Millisecond)
	}
	if sh.HealthID() != "" {
		t.Fatal("sampler survived a dead transport")
	}
}
