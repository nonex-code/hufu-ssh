package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// The local server going away — the idle lock fired, the process was stopped —
// ends the connection's event stream. Leaving the window on its "ready" screen
// is what makes the next call fail with "daemon is not running": the keys are
// gone, so the window must go back to the unlock screen and say why.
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

// A window that is already locked is left alone: there is nothing to lose.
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

// TestLocalStreamEndLocksTheWindow: the local server's stream ending (the
// server went away while the window said 已连接) puts the window back on the
// unlock screen through the same path — lost() → onAgentStopped.
func TestLocalStreamEndLocksTheWindow(t *testing.T) {
	a := readyApp(demoHosts...)
	a.setPhase(phaseReady)
	rc := newLocalConn(ipc.Endpoint{})
	rc.set(ConnConnected, "", capStrings(nil), "0.4.0", true)

	ch := make(chan ipc.Event)
	sub := &ipc.Subscription{Events: ch}
	done := make(chan struct{})
	go func() { rc.drain(a, sub); close(done) }()
	close(ch)
	<-done

	if got := rc.State(); got != ConnOffline {
		t.Fatalf("state after the stream ended = %d, want ConnOffline", got)
	}
	if a.curPhase() != phaseLocked {
		t.Fatalf("phase = %v, want locked (the keys went with the server)", a.curPhase())
	}
}
