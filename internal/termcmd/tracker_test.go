package termcmd

import "testing"

func TestTrackerMirrorsEditing(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("xup a.txt"))
	if line, ok := tr.Line(); !ok || line != "xup a.txt" {
		t.Fatalf("line = %q %v", line, ok)
	}
	tr.Typed([]byte{0x7f, 0x7f}) // backspace twice
	if line, _ := tr.Line(); line != "xup a.t" {
		t.Fatalf("after backspace = %q", line)
	}
	tr.Typed([]byte(" b.log"))
	tr.Typed([]byte{0x17}) // ^W kills "b.log"
	if line, _ := tr.Line(); line != "xup a.t " {
		t.Fatalf("after ^W = %q", line)
	}
	tr.Typed([]byte{0x15}) // ^U kills the line
	if line, ok := tr.Line(); !ok || line != "" {
		t.Fatalf("after ^U = %q %v", line, ok)
	}
}

func TestTrackerBackspaceOnWideRunes(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("xup 中文.log"))
	tr.Typed([]byte{0x7f, 0x7f, 0x7f, 0x7f}) // ".log"
	tr.Typed([]byte{0x7f})                   // 文
	if line, _ := tr.Line(); line != "xup 中" {
		t.Fatalf("line = %q", line)
	}
}

func TestTrackerForgetsWhatItCannotMirror(t *testing.T) {
	for name, seq := range map[string][]byte{
		"tab completion": {0x09},
		"up arrow":       {0x1b, '[', 'A'},
		"^A":             {0x01},
		"^E":             {0x05},
		"^K":             {0x0b},
		"^R":             {0x12},
		"^P":             {0x10},
	} {
		var tr Tracker
		tr.Typed([]byte("xup "))
		tr.Typed(seq)
		tr.Typed([]byte("a.txt"))
		if _, ok := tr.Line(); ok {
			t.Errorf("%s: the line should be unknown", name)
		}
		if !tr.Unknown() {
			t.Errorf("%s: Unknown() = false", name)
		}

		// Enter starts a fresh line, known again.
		tr.Typed([]byte("\r"))
		if line, ok := tr.Line(); !ok || line != "" {
			t.Errorf("%s: after Enter line = %q %v", name, line, ok)
		}
	}
}

func TestTrackerResetsOnCtrlC(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("xup a.txt"))
	tr.Typed([]byte{0x03})
	if line, ok := tr.Line(); !ok || line != "" {
		t.Fatalf("after ^C = %q %v", line, ok)
	}
}
