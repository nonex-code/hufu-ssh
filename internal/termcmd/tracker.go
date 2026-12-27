package termcmd

import (
	"bytes"
	"unicode/utf8"
)

// pasteStart and pasteEnd bracket a paste the terminal sends as one block
// (bracketed paste, DECSET 2004). The remote program asked for that mode, so
// the bytes between them are text, not keys: a newline inside the block is not
// Enter and must not end the line the tracker is following.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// The same two sequences as bytes, for the prefix and suffix tests on the
// pending escape buffer. A large paste is handed over in 64 KiB chunks, so the
// sequence itself can be split across two calls: the bytes wait in the buffer
// until they either complete it or turn out to be something else.
var (
	pasteStartSeq = []byte(pasteStart)
	pasteEndSeq   = []byte(pasteEnd)
)

// Tracker follows the command line being typed, from the bytes the terminal
// sends to the remote shell. It can only mirror what it understands: a key
// that edits the line some other way (history, completion, cursor movement)
// makes the line unknown until the next Enter, because intercepting a line
// read wrong would run the wrong command.
//
// A paste block is the same kind of thing: the text between pasteStart and
// pasteEnd is inserted without keys, so the line is unknown from the moment
// the block opens until the next Enter, and no byte of the block reaches buf.
type Tracker struct {
	buf     []byte
	unknown bool
	paste   bool   // between pasteStart and pasteEnd
	esc     []byte // an escape sequence not yet told from pasteStart
	// pasted stays set from the moment a paste block opened until the next
	// Reset: a line a paste touched is not one a reader may guess at from
	// what the screen shows (see Lost).
	pasted bool
}

// Typed feeds the bytes that went to the remote shell.
func (t *Tracker) Typed(p []byte) {
	for _, c := range p {
		if t.paste {
			// Inside a block: only the closing sequence matters. The bytes
			// are text the shell reads as a paste, so nothing here is a key —
			// no Reset on newlines, and nothing goes into buf.
			t.esc = append(t.esc, c)
			switch {
			case bytes.HasSuffix(t.esc, pasteEndSeq):
				t.paste = false
				t.esc = nil
			case c == '\n':
				// The block carries a newline, which the bracketed kind
				// never does (its text ends with pasteEnd): the block was
				// never opened, so drop out of it. Staying inside would
				// make every Enter for the rest of the session unknown.
				t.paste = false
				t.esc = nil
			case !bytes.HasPrefix(pasteEndSeq, t.esc):
				// Not a prefix of the closing sequence: slide the window on
				// instead of holding the whole paste.
				t.esc = t.esc[:len(t.esc)-1]
			}
			continue
		}
		if c == 0x1b || len(t.esc) > 0 {
			t.esc = append(t.esc, c)
			switch {
			case bytes.HasSuffix(t.esc, pasteStartSeq):
				// A paste block opens. What it inserts is not mirrored, so
				// the line is unknown from here on: a line read with part of
				// its text missing would be the wrong command.
				t.paste = true
				t.pasted = true
				t.unknown = true
				t.esc = nil
			case bytes.HasPrefix(pasteStartSeq, t.esc):
				// Still could be the opening sequence: wait for the next byte.
			default:
				// Not a paste: an escape sequence like any other, which the
				// line cannot survive (^[[A and friends).
				esc := t.esc
				t.esc = nil
				for _, b := range esc {
					t.feedByte(b)
				}
			}
			continue
		}
		t.feedByte(c)
	}
}

// feedByte handles one byte outside a paste block.
func (t *Tracker) feedByte(c byte) {
	switch {
	case c == '\r' || c == '\n':
		// The line is submitted; the next one starts empty.
		t.Reset()
	case c == 0x7f || c == 0x08: // backspace
		t.buf = dropLastRune(t.buf)
	case c == 0x15: // ^U: kill the line
		t.buf = t.buf[:0]
	case c == 0x17: // ^W: kill the last word
		t.buf = dropLastWord(t.buf)
	case c == 0x03: // ^C: abandon the line
		t.Reset()
	case c == 0x09 || c == 0x1b || c == 0x0b || c == 0x04 ||
		c == 0x01 || c == 0x02 || c == 0x05 || c == 0x06 ||
		c == 0x0e || c == 0x10 || c == 0x12 || c == 0x14:
		// Tab completion, arrows, history, cursor moves: the line is no
		// longer something this tracker can know.
		t.unknown = true
	case c >= 0x20 && c != 0x7f:
		// Once the line is unknown nothing printed on it can be trusted to be
		// where the cursor is: appending would assemble a line out of keys
		// typed after an arrow key or a paste block, and the next Enter would
		// hand that made-up line to whoever reads Line() (plan §1 #9, §5 T1).
		if !t.unknown {
			t.buf = append(t.buf, c)
		}
	default:
		t.unknown = true
	}
}

// Line is the command line typed so far, and whether it is known at all.
func (t *Tracker) Line() (string, bool) {
	if t.paste || t.unknown {
		// Inside a paste block the line is not being typed: it is not a line
		// this tracker may hand to the engine, not even an empty one.
		return "", false
	}
	return string(t.buf), true
}

// Unknown reports whether something the tracker cannot mirror was typed.
func (t *Tracker) Unknown() bool { return t.unknown }

// Lost reports whether the line was lost to a key the tracker cannot mirror
// (an arrow key, Tab, Home/End, Ctrl-A/E/K/R) or to what came after one: the
// draft is no longer known, but the user is typing at a prompt. A line a
// paste block touched is not that — its text was not typed at a prompt — so
// it is not Lost either. An observer that reads the draft off the screen
// again (the completer) asks this.
func (t *Tracker) Lost() bool { return t.unknown && !t.pasted }

// Reset starts a fresh line.
func (t *Tracker) Reset() {
	t.buf = t.buf[:0]
	t.unknown = false
	t.paste = false
	t.pasted = false
	t.esc = nil
}

func dropLastRune(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	_, size := utf8.DecodeLastRune(b)
	return b[:len(b)-size]
}

func dropLastWord(b []byte) []byte {
	i := len(b)
	for i > 0 && b[i-1] == ' ' {
		i--
	}
	for i > 0 && b[i-1] != ' ' {
		i--
	}
	return b[:i]
}
