package main

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// answerHosts serves requests until the listener is closed, replying with
// reply for each one. It counts the requests it saw.
func answerHosts(ln net.Listener, reply proto.Response, seen *atomic.Int64) {
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var req proto.Request
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					return // a bare probe: connect and close
				}
				seen.Add(1)
				r := reply
				r.Action = req.Op
				_ = json.NewEncoder(conn).Encode(r)
			}(conn)
		}
	}()
}

// The probe Ensure makes can reach an agent that is gone a moment later: the
// desktop window takes the endpoint over (the old agent stops, the window
// binds the same name), or the agent locks or exits. The command must wait
// that out and still answer, instead of failing with "daemon is not running".
func TestCallAgentWaitsOutATakeover(t *testing.T) {
	ep := testEndpoint(t)
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	t.Setenv("HUFU_VAULT", filepath.Join(t.TempDir(), "vault"))

	ln1, err := ep.Listen()
	if err != nil {
		// Windows can refuse a name that a previous test is still tearing
		// down; this test needs a listener that exists from the start.
		t.Skipf("listen: %v", err)
	}

	var seen atomic.Int64
	go func() {
		// The first connection is Ensure's probe. Right after it the agent
		// stops, as the window's OpLock makes it, and the pipe disappears.
		conn, err := ln1.Accept()
		if err != nil {
			return
		}
		conn.Close()
		ln1.Close()
		// The window binds the endpoint again, after longer than the dial
		// wait ipc.RoundTrip is allowed, so the command has to come back and
		// wait for the endpoint itself.
		time.Sleep(450 * time.Millisecond)
		ln2, err := ep.Listen()
		if err != nil {
			t.Errorf("the window's listener: %v", err)
			return
		}
		t.Cleanup(func() { _ = ln2.Close() })
		answerHosts(ln2, proto.Response{OK: true}, &seen)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts})
	if !resp.OK {
		errMsg := ""
		if resp.Error != nil {
			errMsg = resp.Error.Code + ": " + resp.Error.Message
		}
		t.Fatalf("callAgent lost the call during the takeover: %s", errMsg)
	}
	if got := seen.Load(); got != 1 {
		t.Fatalf("the window's agent served %d request(s), want 1", got)
	}
}

// A request that reaches no agent and cannot start one is an unlock problem,
// and says so: the vault-locked guidance must never be swallowed.
func TestCallAgentReportsUnlockRequiredWhenNoAgentCanStart(t *testing.T) {
	ep := testEndpoint(t)
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	t.Setenv("HUFU_VAULT", filepath.Join(t.TempDir(), "vault"))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnlockRequired {
		t.Fatalf("resp = %+v, want an unlock_required error", resp.Error)
	}
	if !strings.Contains(resp.Error.Message, "HUFU_NO_AUTOSTART") {
		t.Fatalf("the message must explain why no agent started: %q", resp.Error.Message)
	}
}

// An agent that answers with an error (a locked vault, a refused operation)
// has been reached: that answer is the command's answer, and it is not
// retried.
func TestCallAgentDoesNotRetryAnAgentThatAnswered(t *testing.T) {
	ep := testEndpoint(t)
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	t.Setenv("HUFU_VAULT", filepath.Join(t.TempDir(), "vault"))

	ln, err := ep.Listen()
	if err != nil {
		t.Skipf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var seen atomic.Int64
	answerHosts(ln, proto.Response{Error: &proto.Error{Code: proto.ErrUnlockRequired, Message: "vault is locked"}}, &seen)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnlockRequired {
		t.Fatalf("resp = %+v, want the agent's own error unchanged", resp.Error)
	}
	if got := seen.Load(); got != 1 {
		t.Fatalf("the agent saw %d request(s), want 1 (an answered request is never retried)", got)
	}
}

// A request the agent already received must never be sent again: its answer
// may just have been lost when the connection broke. exec and container ops
// are not idempotent, so a broken read is reported, not retried.
func TestCallAgentDoesNotResendARequestWhoseAnswerWasLost(t *testing.T) {
	ep := testEndpoint(t)
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	t.Setenv("HUFU_VAULT", filepath.Join(t.TempDir(), "vault"))

	ln, err := ep.Listen()
	if err != nil {
		t.Skipf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var seen atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var req proto.Request
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					return // a bare probe: connect and close
				}
				seen.Add(1)
				// The agent stopped after taking the request and never
				// answered: the read on the client breaks off.
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts})
	if resp.Error == nil || resp.Error.Code != proto.ErrDaemonDown {
		t.Fatalf("resp = %+v, want daemon_unavailable", resp.Error)
	}
	if got := seen.Load(); got != 1 {
		t.Fatalf("the request reached the agent %d time(s); a lost answer must not be resent", got)
	}
}

func TestWaitEndpointGivesUpBounded(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if waitEndpoint(ctx, ep, 200*time.Millisecond) {
		t.Fatal("an absent endpoint must not be reported as listening")
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 2*time.Second {
		t.Fatalf("waitEndpoint returned after %s, want about 200ms", d)
	}
}
