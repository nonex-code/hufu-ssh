package onagent

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

func testEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(fmt.Sprintf(`\\.\pipe\hufu-ssh-test-%d`, rand.Int63()))
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

func TestEnsureFindsARunningAgent(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := Ensure(ctx, Options{Endpoint: ep, NoAutostart: true}); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
}

func TestEnsureWithoutAutostartFailsFast(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err := Ensure(ctx, Options{Endpoint: testEndpoint(t), NoAutostart: true, Timeout: time.Minute})
	if !errors.Is(err, ErrNoAutostart) {
		t.Fatalf("expected ErrNoAutostart, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("probe took %s", time.Since(start))
	}
}

func TestUnlockLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	a, ok := tryLock(path)
	if !ok {
		t.Fatal("first lock failed")
	}
	if _, ok := tryLock(path); ok {
		t.Fatal("the second lock must not be granted")
	}
	a.Close()
	b, ok := tryLock(path)
	if !ok {
		t.Fatal("the lock was not released")
	}
	b.Close()
}

func TestSpawnLockPathDiffersPerVault(t *testing.T) {
	a, err := spawnLockPath("/tmp/a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := spawnLockPath("/tmp/b")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("two vaults share %s", a)
	}
}

func TestAgentArgs(t *testing.T) {
	ep := testEndpoint(t)
	got := agentArgs(Options{VaultPath: "/tmp/v", Endpoint: ep})
	want := []string{"agent", "--auto", "--vault", "/tmp/v", "--endpoint", ep.Addr}
	if len(got) != len(want) {
		t.Fatalf("args = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	// A locked start (the desktop window's own unlock screen is the prompt):
	// the embedded server must not open a passphrase window of its own.
	got = agentArgs(Options{VaultPath: "/tmp/v", Endpoint: ep, Locked: true})
	want = []string{"server", "embedded", "--no-unlock", "--vault", "/tmp/v", "--endpoint", ep.Addr}
	if len(got) != len(want) {
		t.Fatalf("locked args = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("locked args[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// fakeSpawn replaces spawn for one test: it records that Ensure tried to start
// an agent and reports a child that exited at once.
func fakeSpawn(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	prev := spawnProc
	spawnProc = func(Options) (<-chan error, error) {
		n.Add(1)
		done := make(chan error, 1)
		done <- errors.New("test: no agent started")
		return done, nil
	}
	t.Cleanup(func() { spawnProc = prev })
	return &n
}

// The desktop window takes the endpoint over by asking the running agent to
// stop and then binding the same name; while that runs no listener exists. A
// CLI call landing there must wait for the new listener instead of starting a
// second agent (which would open a second unlock prompt and lose the bind).
func TestEnsureWaitsOutAHandoverInsteadOfSpawning(t *testing.T) {
	ep := testEndpoint(t)
	spawned := fakeSpawn(t)

	go func() {
		time.Sleep(120 * time.Millisecond)
		ln, err := ep.Listen()
		if err != nil {
			t.Errorf("listen: %v", err)
			return
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				conn.Close()
			}
		}()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Ensure(ctx, Options{Endpoint: ep, Timeout: time.Minute}); err != nil {
		t.Fatalf("Ensure must wait for the handing-over endpoint: %v", err)
	}
	if got := spawned.Load(); got != 0 {
		t.Fatalf("Ensure started %d agent(s) during the handover window, want 0", got)
	}
}

// The handover wait is a wait, not a refusal to start: with nothing listening
// Ensure still spawns one agent of its own.
func TestEnsureStillStartsAnAgentWhenNothingIsThere(t *testing.T) {
	ep := testEndpoint(t)
	spawned := fakeSpawn(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := Ensure(ctx, Options{Endpoint: ep, Timeout: time.Minute})
	if err == nil {
		t.Fatal("expected the fake spawn's failure to surface")
	}
	if got := spawned.Load(); got != 1 {
		t.Fatalf("Ensure started %d agent(s), want exactly 1", got)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("starting took %s; the settle wait must stay short", d)
	}
}

// A probe-only Ensure (HUFU_NO_AUTOSTART) never waits on a handover and never
// spawns: it answers at once.
func TestNoAutostartDoesNotWaitForAHandover(t *testing.T) {
	ep := testEndpoint(t)
	spawned := fakeSpawn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err := Ensure(ctx, Options{Endpoint: ep, NoAutostart: true, Timeout: time.Minute})
	if !errors.Is(err, ErrNoAutostart) {
		t.Fatalf("expected ErrNoAutostart, got %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("probe-only Ensure took %s", d)
	}
	if spawned.Load() != 0 {
		t.Fatal("probe-only Ensure must not start anything")
	}
}
