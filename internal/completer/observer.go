package completer

import (
	"bytes"
	"net/url"
	"strings"
)

// The two states the completer needs from the remote side that the terminal
// widget does not expose today (mygo's Terminal has no AltScreen() and no
// Pwd(); both exist inside its vt but are unexported — plan §4.1 keeps this as
// an upstream ask, not a blocker). Until then they are read off the byte
// stream, best effort: a missed sequence costs a popup in a full-screen
// program (harmless) or a lost cwd field on a record, never a wrong command.
var (
	altScreenOn = [][]byte{
		[]byte("\x1b[?1049h"), // the usual one
		[]byte("\x1b[?1047h"),
		[]byte("\x1b[?47h"),
	}
	altScreenOff = [][]byte{
		[]byte("\x1b[?1049l"),
		[]byte("\x1b[?1047l"),
		[]byte("\x1b[?47l"),
	}
	osc7Prefix = []byte("\x1b]7;")
	// keepTail is how much of the last chunk is carried over so a sequence split
	// across two reads is still seen.
	keepTail = 64
)

// observer follows the raw output for alt-screen switches and OSC 7 cwd
// reports.
type observer struct {
	alt  bool
	cwd  string
	tail []byte
}

// feed takes one chunk of remote output and returns the state after it.
func (o *observer) feed(p []byte) (alt bool, cwd string) {
	if len(p) == 0 {
		return o.alt, o.cwd
	}
	buf := make([]byte, 0, len(o.tail)+len(p))
	buf = append(buf, o.tail...)
	buf = append(buf, p...)

	for _, seq := range altScreenOn {
		if bytes.Contains(buf, seq) {
			o.alt = true
		}
	}
	for _, seq := range altScreenOff {
		if bytes.Contains(buf, seq) {
			o.alt = false
		}
	}
	if i := bytes.LastIndex(buf, osc7Prefix); i >= 0 {
		rest := buf[i+len(osc7Prefix):]
		end := bytes.IndexByte(rest, 0x07) // BEL
		if end < 0 {
			if j := bytes.Index(rest, []byte("\x1b\\")); j >= 0 { // ST
				end = j
			}
		}
		if end >= 0 {
			if path := osc7Path(string(rest[:end])); path != "" {
				o.cwd = path
			}
		}
	}
	if len(buf) > keepTail {
		buf = buf[len(buf)-keepTail:]
	}
	o.tail = append(o.tail[:0], buf...)
	return o.alt, o.cwd
}

// osc7Path turns the payload of an OSC 7 report (file://host/path) into the
// path. Anything it does not understand is left out rather than guessed.
func osc7Path(payload string) string {
	if !strings.HasPrefix(payload, "file://") {
		return ""
	}
	u, err := url.Parse(payload)
	if err != nil {
		return ""
	}
	if u.Path == "" {
		return ""
	}
	if un, err := url.PathUnescape(u.Path); err == nil {
		return un
	}
	return u.Path
}
