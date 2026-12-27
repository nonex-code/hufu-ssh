package gui

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The window's own agent stops on its own when the idle lock fires or when
// another front end takes the endpoint over. Leaving the window on its
// "ready" screen is what makes the next call into the endpoint fail with
// "hufu-ssh daemon is not running": the keys are gone, so the window must go
// back to the unlock screen and say why.
func TestAgentStoppedReturnsToTheUnlockScreen(t *testing.T) {
	a := readyApp(demoHosts...)
	a.onAgentStopped()

	if a.curPhase() != phaseLocked {
		t.Fatalf("phase = %v, want locked", a.curPhase())
	}
	if a.errMsg == "" {
		t.Fatal("the unlock screen must say why the window locked")
	}
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("解锁 vault") {
		t.Fatalf("expected the unlock screen, got %v", tt.Texts())
	}
	if !tt.HasText("agent 已停止") {
		t.Fatalf("expected the reason on the unlock screen, got %v", tt.Texts())
	}
}

// A window that is already locked is left alone: there is no agent to lose.
func TestAgentStoppedLeavesALockedWindowAlone(t *testing.T) {
	a := newTestApp()
	a.onAgentStopped()
	if a.curPhase() != phaseLocked {
		t.Fatalf("phase = %v", a.curPhase())
	}
	if a.errMsg != "" {
		t.Fatalf("a locked window must not gain an error: %q", a.errMsg)
	}
}

// A listener that loses the endpoint (another window bound the name first)
// must be reported instead of being swallowed: waitServing returns Serve's
// error, so the window can go back to the unlock screen with it.
func TestWaitServingReportsABindFailure(t *testing.T) {
	boom := errors.New("listen on pipe:\\\\.\\pipe\\hufu-ssh-agent-nonex: Access is denied.")
	done := make(chan error, 1)
	done <- boom
	err := waitServing(&agent.Agent{}, done) // zero Agent: Ready() never fires
	if !errors.Is(err, boom) {
		t.Fatalf("waitServing = %v, want the bind error", err)
	}
}

// The takeover asks the running agent to stop and then waits for its endpoint
// to go away. Every millisecond between the old listener closing and Serve
// binding the name is a millisecond in which a CLI or MCP call finds no pipe
// at all, so the wait must notice quickly.
func TestTakeOverEndpointNoticesTheOldListenerLeaving(t *testing.T) {
	const rounds = 3
	best := time.Hour
	for i := 0; i < rounds; i++ {
		ep, ln := listenTestEndpoint(t)
		closedAt := make(chan time.Time, 1)
		// The agent being taken over: it serves probes until the OpLock makes
		// it drop the endpoint, the way daemon.Serve does.
		go func() {
			var once sync.Once
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					var req proto.Request
					_ = json.NewDecoder(conn).Decode(&req)
					_ = conn.Close()
					if req.Op != proto.OpLock {
						return
					}
					once.Do(func() {
						go func() {
							time.Sleep(20 * time.Millisecond)
							closedAt <- time.Now()
							_ = ln.Close()
						}()
					})
				}(conn)
			}
		}()

		a := &App{opts: Options{Endpoint: ep}}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.takeOverEndpoint(ctx)
		cancel()
		lag := time.Since(<-closedAt)
		if lag < best {
			best = lag
		}
		if ln2, err := ep.Listen(); err != nil {
			t.Fatalf("the endpoint must be free to bind after the takeover: %v", err)
		} else {
			_ = ln2.Close()
		}
	}
	if best > 50*time.Millisecond {
		t.Fatalf("take-over noticed the old listener %s late; the window leaves the pipe unbound that long", best)
	}
}
