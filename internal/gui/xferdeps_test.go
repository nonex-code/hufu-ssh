package gui

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

func TestConflictChoiceForKey(t *testing.T) {
	cases := map[byte]xfer.Choice{
		'o': xfer.ChoiceOverwrite,
		's': xfer.ChoiceSkip,
		'r': xfer.ChoiceRename,
		'O': xfer.ChoiceOverwriteAll,
		'S': xfer.ChoiceSkipAll,
		'R': xfer.ChoiceRenameAll,
		'c': xfer.ChoiceCancel,
	}
	for b, want := range cases {
		got, ok := conflictChoiceForKey(b)
		if !ok || got != want {
			t.Errorf("key %q = %v %v, want %v", b, got, ok, want)
		}
	}
	for _, b := range []byte{'x', 'Y', '1', ' '} {
		if _, ok := conflictChoiceForKey(b); ok {
			t.Errorf("key %q must not be an answer", b)
		}
	}
}

func TestCmdEngineKnowsXdn(t *testing.T) {
	a := readyApp(demoHosts...)
	eng := a.cmdEngine()

	dec := eng.Decide("xdn a.txt ~/dl/")
	if dec.Verdict != termcmd.VerdictRun || dec.Handler == nil || dec.Handler.Name() != "xdn" {
		t.Fatalf("xdn line = %+v", dec)
	}
	// Shell syntax around it still goes to the remote shell.
	if d := eng.Decide("xdn a.txt; ls"); d.Verdict != termcmd.VerdictNote || d.Handler != nil {
		t.Fatalf("xdn with shell syntax = %+v", d)
	}
	dec = eng.Decide("xup a.txt /srv/")
	if dec.Verdict != termcmd.VerdictRun || dec.Handler == nil || dec.Handler.Name() != "xup" {
		t.Fatalf("xup line = %+v", dec)
	}
	// A line that only mentions the name is still the shell's.
	if d := eng.Decide("echo xdn"); d.Verdict != termcmd.VerdictPass {
		t.Fatalf("echo xdn = %+v", d)
	}
}

func TestWireCommandsHandsTheTabItsDeps(t *testing.T) {
	h := &fakeCmdHandler{name: "probe-cmd"}
	tb, _, _, _ := wiredTab(t, h)

	deps, ok := tb.cmds.Env.(*xferDeps)
	if !ok {
		t.Fatalf("Env = %T, want *xferDeps", tb.cmds.Env)
	}
	if deps.tb != tb {
		t.Fatal("the deps must be bound to this tab")
	}
	// And the host's Ask goes through the same session.
	if tb.cmdHost.sess != tb.cmds {
		t.Fatal("termHost is not bound to its session")
	}
}
