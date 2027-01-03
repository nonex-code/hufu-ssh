package daemon

// Monitor workers follow the live catalogue: a host switched to
// monitor.mode "always" at runtime gets a worker without a restart, and one
// switched away loses it (W8-H4).

import (
	"context"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func TestMonitorWorkersFollowConfigChanges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	const doc = `{"hosts": {"web1": {"addr": "127.0.0.1:1", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`
	const alwaysDoc = `{"hosts": {"web1": {"addr": "127.0.0.1:1", "user": "u", "auth": {"type": "key", "key": "/k"},` +
		` "health": {"monitor": {"mode": "always"}}}}}`
	s, _ := configEditServer(t, doc)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startMonitorWorkers(ctx)
	workers := func() int {
		s.watchMu.Lock()
		defer s.watchMu.Unlock()
		return len(s.watchCancels)
	}
	if n := workers(); n != 0 {
		t.Fatalf("workers for a while_session host = %d, want 0", n)
	}

	// The host becomes always at runtime (what a config edit does).
	always, err := config.Parse([]byte(alwaysDoc), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.SetConfig(always)
	if n := workers(); n != 1 {
		t.Fatalf("workers after the host became always = %d, want 1", n)
	}

	// The worker really runs: its first round on an unreachable host records
	// the connection alert in the alerts store.
	waitFor(t, "the worker's first alert row", func() bool {
		recs, err := readAlerts(alertDir(s.config().MonitorFor("web1"), "web1"))
		return err == nil && len(recs) > 0
	})

	// Switching it back stops the worker.
	back, err := config.Parse([]byte(doc), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.SetConfig(back)
	if n := workers(); n != 0 {
		t.Fatalf("workers after the host stopped being always = %d, want 0", n)
	}

	// Shutdown stops the rest too.
	s.SetConfig(always)
	if n := workers(); n != 1 {
		t.Fatalf("workers after always again = %d, want 1", n)
	}
	s.stopMonitorWorkers()
	if n := workers(); n != 0 {
		t.Fatalf("workers after stopMonitorWorkers = %d, want 0", n)
	}
}
