package gui

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/mdview"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
	"github.com/nonex-code/hufu-ssh/internal/zmodem"
)

// screen is the part of the terminal widget a termcmd session needs. The
// widget satisfies it; tests pass a fake.
type screen interface {
	Feed([]byte)
	Text() string
	Size() (cols, rows int)
}

// cmdEngine is the window's registry of client-side commands: the words whose
// line never reaches the remote shell. One engine serves every tab; each tab
// gets its own termcmd.Session (see wireCommands).
func (a *App) cmdEngine() *termcmd.Engine {
	a.cmdOnce.Do(func() {
		eng := termcmd.NewEngine()
		eng.Tr = tr
		// The commands that ship with the window: file transfer today; a
		// Markdown viewer or a completer is one Register call each.
		eng.Register(xfer.Xdn{})
		eng.Register(xfer.Xup{})
		eng.Register(mdview.Mdview{})
		eng.Register(aiCmd{})
		// Anything registered before the first build wins over a built-in of
		// the same name, which is how a test swaps one out.
		for _, h := range a.cmdHandlers {
			eng.Register(h)
		}
		a.cmdEng = eng
	})
	return a.cmdEng
}

// termHost is the Terminal one tab's termcmd.Session drives: it feeds the
// widget with local output, reads the screen for the line cross-check, and
// writes to the shell directly — Send must not come back through the
// terminal, or the tracker would see the engine's own bytes as typing.
type termHost struct {
	w  screen
	sh io.Writer
	// sess is the session this host belongs to: Ask is a question to the
	// human, and the session is what knows one is being waited on.
	sess *termcmd.Session
}

func (h *termHost) Cols() int {
	if h.w == nil {
		return 80
	}
	cols, _ := h.w.Size()
	return cols
}

func (h *termHost) Feed(b []byte) {
	if h.w != nil {
		h.w.Feed(b)
	}
}

func (h *termHost) Send(b []byte) {
	if h.sh != nil {
		_, _ = h.sh.Write(b)
	}
}

func (h *termHost) Text() string {
	if h.w == nil {
		return ""
	}
	return h.w.Text()
}

func (h *termHost) Ask(ctx context.Context, prompt string) (byte, error) {
	if h.sess == nil {
		return 0, errors.New("termcmd: no session for Ask")
	}
	return h.sess.Ask(ctx, prompt)
}

// shellConn sits between the terminal widget and the shell. It lets the
// termcmd session see every byte typed (and hold it as typeahead while a
// command runs), and tells the session when a chunk of the shell's output has
// reached the screen.
type shellConn struct {
	rw   io.ReadWriter
	sess *termcmd.Session
	// zm is the tab's ZMODEM side: a remote sz or rz speaks on this very
	// stream, and its bytes must never reach the screen (termzmodem.go).
	zm *zmodemBridge
	// comp, when set, is handed a copy of every chunk the shell prints, for
	// the two states that are read off the byte stream (alt-screen, OSC 7).
	comp *completer.Completer
	// shown is set when a chunk was handed to the widget but not yet taken
	// in by its screen. The widget calls Read again only after its VT has
	// the chunk, so that next call is the moment the session can safely draw
	// over it (the prompt the shell redrew after ^U).
	shown bool
	// resize hands the screen's size to the remote PTY (issue #19). The
	// widget looks for Resize on its Conn by type assertion and calls it on
	// every layout; with it the remote shell wraps its output at the width
	// the window has, which is the width xferdeps counts a probe's rows at
	// (cwdErase). nil when nothing behind the Conn can resize (a local
	// shell, a test double, no session).
	resize func(cols, rows int) error
}

// Resize tells the shell the size of the screen. The terminal widget finds this
// method by type assertion (the optional interface mygo's plugins/terminal
// calls sizedConn) and calls it from its own goroutine whenever the view is
// laid out. A Conn with no remote PTY behind it ignores it.
func (c *shellConn) Resize(cols, rows int) error {
	if c.resize == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return c.resize(cols, rows)
}

func (c *shellConn) Write(p []byte) (int, error) {
	if c.zm != nil && c.zm.active() {
		// A ZMODEM transfer owns the stream: what the keyboard types (and
		// what the widget reports back unprompted) must not be mixed into the
		// protocol, or the remote sz/rz would read it as a garbled frame.
		// Ctrl+C is taken before this, in OnKey: it cancels the transfer.
		return len(p), nil
	}
	if isTerminalReport(p) {
		// The widget answering a query the remote program made (DA, DSR,
		// DECRQM, XTVERSION, a colour report): the shell gets its answer, but
		// no keystroke of the user's did this, so the line tracker and the
		// completer must not see it. Seen as typing it set `unknown` on the
		// line, and every client-side command typed afterwards was handed to
		// the remote shell (issue #18).
		if _, err := c.rw.Write(p); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	fwd := c.sess.Typed(p)
	if len(fwd) == 0 {
		// Held as typeahead: report it written so the widget does not retry.
		return len(p), nil
	}
	if _, err := c.rw.Write(fwd); err != nil {
		return 0, err
	}
	return len(p), nil
}

// isTerminalReport reports whether p is one whole reply of the terminal widget
// to a query: a CSI ending in c/R/y/n, a DCS, an OSC or an APC. Keys are CSI
// sequences ending in A/B/C/D/H/F or ~ (arrows, Home/End, F-keys) or ESC and a
// character (Alt), never these; an incomplete sequence is not a report either.
func isTerminalReport(p []byte) bool {
	if len(p) < 3 || p[0] != 0x1b {
		return false
	}
	switch p[1] {
	case '[':
		// CSI: parameters and intermediates, then one final byte.
		i := 2
		for i < len(p) && (p[i] >= 0x20 && p[i] <= 0x3f) {
			i++
		}
		if i != len(p)-1 {
			return false // more than one sequence, or nothing final
		}
		switch p[i] {
		case 'c', 'y', 'n': // DA1/DA2, DECRQM, mode 997 (colour scheme)
			return true
		case 'R': // DSR: ESC [ row ; col R
			for _, b := range p[2:i] {
				if !(b >= '0' && b <= '9') && b != ';' {
					return false
				}
			}
			return strings.Count(string(p[2:i]), ";") == 1
		}
		return false
	case 'P', '_': // DCS, APC: ends with ST
		return len(p) >= 4 && p[len(p)-2] == 0x1b && p[len(p)-1] == '\\'
	case ']': // OSC: ends with BEL or ST
		last := p[len(p)-1]
		if last == 0x07 {
			return true
		}
		return len(p) >= 4 && p[len(p)-2] == 0x1b && last == '\\'
	}
	return false
}

func (c *shellConn) Read(p []byte) (int, error) {
	if c.shown {
		c.shown = false
		c.sess.Output(nil)
	}
	for {
		// What a finished transfer left behind belongs to the screen.
		if c.zm != nil {
			if n := c.zm.drain(p); n > 0 {
				c.shown = true
				if c.comp != nil {
					c.comp.ObserveBytes(p[:n])
				}
				return n, nil
			}
		}
		n, err := c.rw.Read(p)
		if n > 0 {
			if c.zm != nil && c.zm.active() {
				// A ZMODEM transfer is in flight: the bytes are the
				// protocol's, not the screen's, and the terminal waits
				// until it is over.
				c.zm.feedWire(p[:n])
				continue
			}
			if c.zm != nil {
				if kind, at, ok := zmodem.Detect(p[:n]); ok {
					run := c.zm.start(kind)
					run.feed(p[at:])
					// What the remote printed in front of its first frame is
					// the protocol's doorbell ("rz\r", "rz waiting to
					// receive."), not a line for the screen.
					if at > 0 {
						if keep := zmodemGreeting(p[:at]); len(keep) > 0 {
							copy(p, keep)
							c.shown = true
							if c.comp != nil {
								c.comp.ObserveBytes(p[:len(keep)])
							}
							return len(keep), nil
						}
					}
					continue
				}
			}
			c.shown = true
			if c.comp != nil {
				c.comp.ObserveBytes(p[:n])
			}
		}
		return n, err
	}
}

// Close closes the shell underneath: the widget closes its Conn when the
// terminal goes away, and the shell's Close is idempotent.
func (c *shellConn) Close() error {
	if cl, ok := c.rw.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

// wireCommands gives a remote tab its termcmd session and the options that
// hook it to the terminal widget: OnKey for the named keys the layer acts on,
// and a Conn that routes through shellConn.
func (a *App) wireCommands(tb *terminalTab, shell io.ReadWriter, opts *terminal.Options) {
	host := &termHost{sh: shell}
	sess := termcmd.NewSession(a.cmdEngine(), host)
	host.sess = sess
	sess.Env = &xferDeps{a: a, tb: tb}
	tb.cmds = sess
	tb.cmdHost = host
	comp := a.wireCompleter(tb, host, sess)
	if comp != nil {
		// A candidate or an abbreviation goes to the shell through Send, off
		// the write path: the session's tracker has to be told the same bytes
		// or its line stays as it was before the insertion (issue #18).
		comp.SetSend(func(b []byte) {
			sess.Insert(b)
			host.Send(b)
		})
	}
	w := &shellConn{rw: shell, sess: sess, comp: comp}
	// The ZMODEM side of this tab: a remote sz/rz speaks on the same stream.
	// It writes protocol bytes straight to the shell (they are nobody's
	// typing) and prints its status lines through the terminal.
	w.zm = newZmodemBridge(a, tb, func(b []byte) error {
		_, err := shell.Write(b)
		return err
	}, host.Feed)
	tb.zmodem = w.zm
	// The remote PTY learns the screen's size from the widget through this
	// Conn (issue #19): the daemon's shell knows how to resize the PTY, a
	// local shell or a test double does not and keeps nil. The session is
	// attached to the tab a moment after the widget is built, so the shell
	// this Conn was wired with answers until tb.shell is set.
	if r, ok := shell.(interface{ Resize(cols, rows int) error }); ok {
		w.resize = func(cols, rows int) error {
			if sh := tb.shell; sh != nil {
				return sh.Resize(cols, rows)
			}
			return r.Resize(cols, rows)
		}
	}
	opts.Conn = w
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if mods&ui.Super != 0 {
			return false // the app's own shortcuts stay the app's
		}
		// The completer answers first: it takes only Ctrl+1..8, and only while
		// it has candidates to accept. Tab, the arrows, Escape and Enter are
		// the shell's (and Enter is never the completer's key).
		if comp != nil && comp.OnKey(mods, key) {
			return true
		}
		switch {
		case key == ui.KeyEnter:
			taken := sess.OnKey(termcmd.KeyEnter)
			if taken && comp != nil {
				// The session took Enter — a client-side command, or one still
				// running: the line never reached the shell, so no "\r" comes
				// down the write path and the draft the completer mirrored is
				// stale.
				comp.ResetLine()
			}
			return taken
		case key == ui.KeyC && mods&ui.Ctrl != 0:
			// A ZMODEM transfer in flight is the thing Ctrl+C cancels: the
			// protocol tells the remote sz/rz (five CANs) and the terminal
			// has its stream back.
			if w.zm != nil && w.zm.active() {
				w.zm.cancel()
				return true
			}
			return sess.OnKey(termcmd.KeyCtrlC)
		default:
			// Every other key is the shell's, and while a handler runs it is
			// the session's typeahead. Taking it here would lose it: a key
			// OnKey takes sends neither its text nor its release (mygo
			// plugins/terminal/view.go keyDown), so the bytes would never
			// reach Conn and Session.Typed would never see them — the session
			// would hold nothing to replay. Let the widget type it instead:
			// shellConn.Write hands it to Session.Typed, which forwards it
			// when idle and keeps it as typeahead while busy (term.go Typed).
			// Enter and Ctrl-C above are the two the session acts on itself.
			return false
		}
	}
}
