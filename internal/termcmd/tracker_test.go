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

// TestTrackerPasteBlockKeepsNewlines: inside ESC[200~ ... ESC[201~ the bytes are
// text, not keys. A newline there is not Enter, and no byte of the block joins
// the line: the line stays unknown until the next Enter.
func TestTrackerPasteBlockKeepsNewlines(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("echo 'a"))
	tr.Typed([]byte("\x1b[200~b\nc\x1b[201~"))
	if _, ok := tr.Line(); ok {
		t.Fatal("paste block must not read as a line")
	}
	tr.Typed([]byte("\r")) // Enter outside the block: line cleared
	tr.Typed([]byte("xup a.txt"))
	if line, ok := tr.Line(); !ok || line != "xup a.txt" {
		t.Fatalf("after block = %q %v", line, ok)
	}
}

// TestTrackerPasteBlockAcrossChunks: a large paste arrives in 64 KiB chunks, so
// the two sequences can be cut anywhere — even between "\x1b[2" and "00~". The
// escape buffer carries the undecided bytes across Typed calls, and the result
// is the same as feeding the block whole.
func TestTrackerPasteBlockAcrossChunks(t *testing.T) {
	const block = "\x1b[200~a\nb\x1b[201~"

	var whole Tracker
	whole.Typed([]byte(block))

	var bytewise Tracker
	for i := 0; i < len(block); i++ {
		bytewise.Typed([]byte{block[i]})
	}

	var cutStart Tracker
	cutStart.Typed([]byte("\x1b[2"))
	cutStart.Typed([]byte("00~a\nb\x1b[201~"))

	var cutEnd Tracker
	cutEnd.Typed([]byte("\x1b[200~a\nb\x1b[20"))
	cutEnd.Typed([]byte("1~"))

	for name, tr := range map[string]*Tracker{
		"whole":     &whole,
		"bytewise":  &bytewise,
		"cut start": &cutStart,
		"cut end":   &cutEnd,
	} {
		if line, ok := tr.Line(); ok {
			t.Errorf("%s: a paste block must not read as a line (line = %q)", name, line)
		}
		if !tr.Unknown() {
			t.Errorf("%s: Unknown() = false after a paste block", name)
		}
		// The next Enter starts a fresh, known line again.
		tr.Typed([]byte("\r"))
		tr.Typed([]byte("xup b.txt"))
		if line, ok := tr.Line(); !ok || line != "xup b.txt" {
			t.Errorf("%s: after Enter line = %q %v", name, line, ok)
		}
	}
}

// TestTrackerPasteBlockUnclosed: an opening sequence with no ESC[201~ must not
// swallow the rest of the session — Enter still clears the line.
func TestTrackerPasteBlockUnclosed(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("\x1b[200~a\nb")) // no ESC[201~: the block never closes
	tr.Typed([]byte("xup a.txt\r"))
	tr.Typed([]byte("xup b.txt"))
	if line, ok := tr.Line(); !ok || line != "xup b.txt" {
		t.Fatalf("line after an unclosed paste block = %q %v", line, ok)
	}
}

// TestTrackerPasteBlockIsNotUnknownForever: a block is one line's worth of
// unknown, not the rest of the session; and an escape sequence that is not a
// paste still makes the line unknown, as before.
func TestTrackerPasteBlockIsNotUnknownForever(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("\x1b[200~xup a.txt\x1b[201~"))
	if _, ok := tr.Line(); ok {
		t.Fatal("a pasted command is not a line this tracker may mirror")
	}
	tr.Typed([]byte("\r"))
	tr.Typed([]byte("xup a.txt"))
	if line, ok := tr.Line(); !ok || line != "xup a.txt" {
		t.Fatalf("after the block = %q %v", line, ok)
	}

	// An arrow key is not a paste block: still unknown.
	var arrows Tracker
	arrows.Typed([]byte("xup a.txt"))
	arrows.Typed([]byte("\x1b[A"))
	if _, ok := arrows.Line(); ok {
		t.Fatal("an arrow key must still make the line unknown")
	}
}

// TestTrackerForgetsPrintableKeysAfterUnknown is plan §5 T1 ①: once the line is
// unknown, printable keys must not build a line in the buffer. Before, a key
// typed after an arrow key (or a paste block) was appended to whatever was
// there, so a "line" could be assembled out of what was never mirrored.
func TestTrackerForgetsPrintableKeysAfterUnknown(t *testing.T) {
	var tr Tracker
	tr.Typed([]byte("ls"))
	tr.Typed([]byte("\x1b[A")) // an arrow: from here the line is unknown
	tr.Typed([]byte(" -la"))
	if _, ok := tr.Line(); ok {
		t.Fatal("an unknown line must stay unknown")
	}
	if got := string(tr.buf); got != "ls" {
		t.Fatalf("buffer grew after the line became unknown: %q", got)
	}
	// Enter still starts a fresh line.
	tr.Typed([]byte("\r"))
	tr.Typed([]byte("pwd"))
	if line, ok := tr.Line(); !ok || line != "pwd" {
		t.Fatalf("line after Enter = %q %v", line, ok)
	}

	// The same after a paste block, which marks the line unknown too.
	var paste Tracker
	paste.Typed([]byte("\x1b[200~ls\x1b[201~"))
	paste.Typed([]byte(" -la"))
	if got := string(paste.buf); got != "" {
		t.Fatalf("buffer grew after a paste block: %q", got)
	}
}
