package termcmd

import "unicode/utf8"

// Tracker follows the command line being typed, from the bytes the terminal
// sends to the remote shell. It can only mirror what it understands: a key
// that edits the line some other way (history, completion, cursor movement)
// makes the line unknown until the next Enter, because intercepting a line
// read wrong would run the wrong command.
type Tracker struct {
	buf     []byte
	unknown bool
}

// Typed feeds the bytes that went to the remote shell.
func (t *Tracker) Typed(p []byte) {
	for i := 0; i < len(p); {
		c := p[i]
		switch {
		case c == '\r' || c == '\n':
			// The line is submitted; the next one starts empty.
			t.Reset()
			i++
		case c == 0x7f || c == 0x08: // backspace
			t.buf = dropLastRune(t.buf)
			i++
		case c == 0x15: // ^U: kill the line
			t.buf = t.buf[:0]
			i++
		case c == 0x17: // ^W: kill the last word
			t.buf = dropLastWord(t.buf)
			i++
		case c == 0x03: // ^C: abandon the line
			t.Reset()
			i++
		case c == 0x09 || c == 0x1b || c == 0x0b || c == 0x04 ||
			c == 0x01 || c == 0x02 || c == 0x05 || c == 0x06 ||
			c == 0x0e || c == 0x10 || c == 0x12 || c == 0x14:
			// Tab completion, arrows, history, cursor moves: the line is no
			// longer something this tracker can know.
			t.unknown = true
			i++
		case c >= 0x20 && c != 0x7f:
			t.buf = append(t.buf, c)
			i++
		default:
			t.unknown = true
			i++
		}
	}
}

// Line is the command line typed so far, and whether it is known at all.
func (t *Tracker) Line() (string, bool) {
	if t.unknown {
		return "", false
	}
	return string(t.buf), true
}

// Unknown reports whether something the tracker cannot mirror was typed.
func (t *Tracker) Unknown() bool { return t.unknown }

// Reset starts a fresh line.
func (t *Tracker) Reset() {
	t.buf = t.buf[:0]
	t.unknown = false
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
