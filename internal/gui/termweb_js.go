//go:build js

package gui

// The browser's terminal widget: mygo's terminal cannot run in a browser
// (libghostty-vt has no wasm build), so the session's own bytes are parsed by
// internal/vtscreen and the grid is painted with mygo's ui — the same Box /
// Draw / HandleInput / SpanAPI the desktop widgets use.
//
// v1 is read-only rendering + keyboard input + resize: what a shell and vim
// need. Selection, mouse reporting and links come later (docs/web-term.md §5).

import (
	"io"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/vtscreen"
)

func init() {
	newTermWidget = newWebTerm
}

// webTerm is termWidget over internal/vtscreen.
type webTerm struct {
	opts       TermOptions
	invalidate func()

	mu     sync.Mutex
	scr    *vtscreen.Screen
	scroll int        // lines scrolled back; 0 is the live screen
	theme  *TermTheme // the light/dark pair the window is drawing with
	closed bool
	title  string

	// resize: the size last reported to the Conn, and the pending debounce.
	sentCols, sentRows int
	resizeTimer        *time.Timer
	// caretRect is the cursor cell of the last frame, in the element's own
	// coordinates: the rect TextCaret hands the input method.
	caretRect ui.Rect
	// pendingKey is set when the current key press was answered here (OnKey, a
	// Ctrl/Alt chord), so its InputText is dropped (see input).
	pendingKey bool
	// repaint coalesces a burst of output into one frame (the screen is not
	// thread-safe: everything that touches it holds mu).
	repaintTimer *time.Timer
	repaint      bool
}

// newWebTerm builds the browser terminal for one session.
func newWebTerm(opts TermOptions, invalidate func()) (termWidget, error) {
	w := &webTerm{opts: opts, invalidate: invalidate, theme: opts.Theme, sentCols: 80, sentRows: 24}
	w.scr = vtscreen.New(80, 24)
	// The program's questions (CSI 6 n, DA) must be answered, or vim's first
	// screen waits: vtscreen hands the reply back and it goes to the session.
	w.scr.SetReply(func(b []byte) {
		if w.opts.Conn != nil && len(b) > 0 {
			_, _ = w.opts.Conn.Write(b)
		}
	})
	if w.opts.Conn != nil {
		go w.readLoop()
	}
	return w, nil
}

// readLoop feeds the session's output to the screen.
func (w *webTerm) readLoop() {
	buf := make([]byte, 32<<10)
	for {
		n, err := w.opts.Conn.Read(buf)
		if n > 0 {
			w.feedBytes(buf[:n])
		}
		if err != nil {
			if err != io.EOF {
				// A broken connection ends the widget the way a closed pty does.
				if w.opts.OnExit != nil {
					go w.opts.OnExit(1)
				}
			}
			return
		}
	}
}

// feedBytes parses one chunk and asks for a frame.
func (w *webTerm) feedBytes(p []byte) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.scr.Feed(p)
	// Synchronised output (mode 2026): a program redrawing in one go is not
	// shown half-drawn — no frame while it holds the screen.
	hold := w.scr.Modes().SyncOutput
	w.mu.Unlock()
	if !hold {
		w.scheduleRepaint()
	}
}

// scheduleRepaint coalesces output into one frame (~16 ms).
func (w *webTerm) scheduleRepaint() {
	w.mu.Lock()
	if w.closed || w.repaint {
		w.mu.Unlock()
		return
	}
	w.repaint = true
	w.repaintTimer = time.AfterFunc(16*time.Millisecond, func() {
		w.mu.Lock()
		w.repaint = false
		w.mu.Unlock()
		// A held synchronised output waits for its clearing sequence.
		w.mu.Lock()
		hold := w.scr.Modes().SyncOutput
		w.mu.Unlock()
		if hold {
			w.scheduleRepaint()
			return
		}
		if w.invalidate != nil {
			w.invalidate()
		}
	})
	w.mu.Unlock()
}

// Feed is the screen's input (termcmd's client-side echo, a test).
func (w *webTerm) Feed(b []byte) { w.feedBytes(b) }

func (w *webTerm) Text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.scr.Text()
}

func (w *webTerm) Size() (int, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.scr.Size()
}

func (w *webTerm) Dir() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.scr.Dir()
}

func (w *webTerm) SetTheme(light, dark *TermTheme) {
	w.mu.Lock()
	if light != nil {
		w.theme = light
	}
	w.mu.Unlock()
	w.scheduleRepaint()
}

func (w *webTerm) Close() error {
	w.mu.Lock()
	w.closed = true
	if w.resizeTimer != nil {
		w.resizeTimer.Stop()
		w.resizeTimer = nil
	}
	if w.repaintTimer != nil {
		w.repaintTimer.Stop()
		w.repaintTimer = nil
	}
	w.mu.Unlock()
	return nil
}

// View draws the screen and takes the keyboard.
//
// TextCaret is what makes mygo deliver InputText / InputCompose to this
// element at all (ui/handler.go: only an element with takesText gets them, and
// TextCaret(r) sets it) — without it a letter key is marked handled in
// InputKeyDown and nothing is ever typed. The rect is where the input method
// shows its candidate window: the terminal's cursor cell.
func (w *webTerm) View(c *ui.Context, key string) ui.Element {
	e := ui.Box(c.Key(key)).Direction(ui.LeftToRight).Focusable().FocusRing(false).Clip().Label("Terminal")
	e.Draw(w.paint)
	e.HandleInput(w.input)
	e.TextCaret(w.caret())
	return e.Grow(1).FillWidth().AutoFocus()
}

// caret is the cursor cell in the element's own coordinates (the last frame's
// geometry): where the input method puts its candidate window.
func (w *webTerm) caret() ui.Rect {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.caretRect
}

// paint draws one frame: the visible rows (scrollback offset applied), each run
// of one style as a RichText at its column, then the cursor.
func (w *webTerm) paint(p *ui.Painter, r ui.Rect) {
	w.mu.Lock()
	cols, rows := w.scr.Size()
	scroll := w.scroll
	lines := termVisibleRows(w.scr, rows, scroll)
	cur := w.scr.Cursor()
	title := w.scr.Title()
	th := w.theme
	w.mu.Unlock()
	if cols <= 0 || rows <= 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	if title != w.title {
		w.title = title
		if w.opts.OnTitle != nil && title != "" {
			go w.opts.OnTitle(title)
		}
	}

	cw, ch := r.W/float32(cols), r.H/float32(rows)
	pal := termPalette(th)
	defFG, defBG := termDefaultColors(th)
	bg := ui.RGB(defBG[0], defBG[1], defBG[2])
	if !w.opts.Transparent {
		p.Fill(r, bg, 0)
	}

	for y, row := range lines {
		x0 := r.X
		y0 := r.Y + float32(y)*ch
		// One run per style: consecutive cells that map to the same span style
		// are drawn together, so a line of plain text is one call.
		var run []rune
		var runCol int
		var runSpan ui.Span
		flush := func(endCol int) {
			if len(run) == 0 {
				return
			}
			sp := runSpan
			sp.Text = string(run)
			sp.Size = 13
			width := float32(endCol-runCol) * cw
			p.RichText(x0+float32(runCol)*cw, y0, width, sp)
			run = run[:0]
		}
		for x := 0; x < len(row.Cells) && x < cols; x++ {
			c := row.Cells[x]
			if c.Width == 3 {
				continue // the second half of a wide character: its cell drew both
			}
			sp := termSpan(c, pal, defFG, defBG)
			// A blank cell (no rune) paints its background only: drawn as a
			// space so a coloured background still shows.
			text := " "
			if c.Rune != 0 {
				text = row.Text(x)
			}
			if len(run) > 0 && sp == runSpan {
				run = append(run, []rune(text)...)
				continue
			}
			flush(x)
			runSpan = sp
			runCol = x
			run = append(run[:0], []rune(text)...)
		}
		flush(cols)
	}

	// The cursor: a block when the program showed it and nothing is scrolled
	// back. Its colour is the theme's, its text the theme's reverse.
	if scroll == 0 && cur.Visible && cur.Y >= 0 && cur.Y < rows && cur.X >= 0 && cur.X < cols {
		cc := ui.RGB(defFG[0], defFG[1], defFG[2])
		if th != nil && (th.Cursor.A != 0 || th.Cursor.R != 0 || th.Cursor.G != 0 || th.Cursor.B != 0) {
			cc = th.Cursor
		}
		cr := ui.Rect{X: r.X + float32(cur.X)*cw, Y: r.Y + float32(cur.Y)*ch, W: cw, H: ch}
		p.Fill(cr, cc, 0)
	}
	// Where the input method shows its candidates: the cursor cell, in the
	// element's own coordinates (what the caret rect passed to TextCaret is).
	w.mu.Lock()
	w.caretRect = ui.Rect{X: float32(cur.X) * cw, Y: float32(cur.Y) * ch, W: cw, H: ch}
	w.mu.Unlock()

	// The size the grid fits: report a changed size to the session (debounced).
	w.noteViewSize(r, cw, ch)
}

// noteViewSize reports the grid the pane can show to the session
// (session_resize via the Conn's Resize), debounced ~100 ms so dragging a
// window edge does not flood the connection. The same path the desktop takes
// (termcmd.go's Resize call).
func (w *webTerm) noteViewSize(r ui.Rect, cw, ch float32) {
	cols := int(r.W / cw)
	rows := int(r.H / ch)
	if cols < 1 || rows < 1 {
		return
	}
	w.mu.Lock()
	if cols == w.sentCols && rows == w.sentRows {
		w.mu.Unlock()
		return
	}
	if w.resizeTimer != nil {
		w.resizeTimer.Stop()
	}
	w.resizeTimer = time.AfterFunc(100*time.Millisecond, func() {
		w.mu.Lock()
		w.sentCols, w.sentRows = cols, rows
		closed := w.closed
		w.scr.Resize(cols, rows)
		w.mu.Unlock()
		if closed {
			return
		}
		if rz, ok := w.opts.Conn.(interface{ Resize(cols, rows int) error }); ok {
			_ = rz.Resize(cols, rows)
		}
		if w.invalidate != nil {
			w.invalidate()
		}
	})
	w.mu.Unlock()
}

// input handles one ui input event: keys go to the session (after opts.OnKey,
// the termcmd/completer gate), the wheel scrolls the scrollback.
//
// One typing key arrives as InputKeyDown and then again as its InputText (mygo
// delivers the text after the key "even when fn took the key", ui/handler.go):
// a key is answered in exactly one of the two places. A typing key sends
// nothing here and lets its text come as InputText; a key an OnKey handler
// answered, or an Alt chord whose Option types a character, sets pendingKey so
// the InputText that follows is dropped — and only such a key does, because an
// InputText can also arrive with no key before it (an input method's
// commit): a Ctrl chord never produces text (ui/editor_navigation.go's
// typesText), so it must not leave the flag set for the next commit.
func (w *webTerm) input(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputKeyDown:
		w.mu.Lock()
		w.pendingKey = false
		w.mu.Unlock()
		k := termKeyOf(ev.Key, ev.PhysicalKey)
		mods := termModsOf(ev.Mods)
		// A key that types text: no Ctrl, and not one of the named keys.
		typesText := k == termKeyNone && mods&termModCtrl == 0
		if w.opts.OnKey != nil && w.opts.OnKey(ev.Mods, ev.Key) {
			// termcmd / the completer took it. Its text follows only for a key
			// that would have typed.
			if typesText {
				w.markKeyTook()
			}
			return true
		}
		w.mu.Lock()
		appCursor := w.scr.Modes().AppCursorKeys
		w.mu.Unlock()
		if k == termKeyNone {
			// A typing key: its character comes as InputText right after this
			// event, so nothing is sent here — but the key stays with the
			// terminal (true), so it does not fall through to focus moves,
			// default buttons or window shortcuts.
			if mods&(termModCtrl|termModAlt) == 0 {
				return true
			}
			if b := encodeTermKey(termKeyRune, mods, appCursor, keyRuneText(ev.Key, ev.PhysicalKey)); len(b) > 0 {
				w.write(b)
				// Option+key on macOS types a character, which arrives as
				// InputText after this press: drop it. Ctrl never does.
				if mods&termModCtrl == 0 {
					w.markKeyTook()
				}
			}
			return true
		}
		if b := encodeTermKey(k, mods, appCursor, ""); len(b) > 0 {
			w.write(b)
		}
		return true
	case ui.InputKeyUp:
		// A press that was waiting for its text is over.
		w.mu.Lock()
		w.pendingKey = false
		w.mu.Unlock()
		return false
	case ui.InputText, ui.InputCompose:
		w.mu.Lock()
		took := w.pendingKey
		w.pendingKey = false
		w.mu.Unlock()
		if took {
			return true // the text of a key already answered (OnKey / Ctrl / Alt)
		}
		if ev.Text == "" {
			return false
		}
		// Typed text, not a paste: it goes to the shell as it is (no 2004
		// bracket — that is for a clipboard paste, InputCommand "paste").
		w.write([]byte(ev.Text))
		return true
	case ui.InputScroll:
		w.scrollBy(int(ev.DY))
		return true
	}
	return false
}

// markKeyTook remembers that the current key press was answered here, so the
// InputText that follows it is dropped.
func (w *webTerm) markKeyTook() {
	w.mu.Lock()
	w.pendingKey = true
	w.mu.Unlock()
}

// write sends bytes to the session (the shell's stdin).
func (w *webTerm) write(b []byte) {
	if w.opts.Conn == nil || len(b) == 0 {
		return
	}
	_, _ = w.opts.Conn.Write(b)
}

// scrollBy moves the scrollback view (the wheel): 0 is the live screen.
func (w *webTerm) scrollBy(d int) {
	w.mu.Lock()
	maxScroll := w.scr.Scrollback()
	w.scroll -= d
	if w.scroll < 0 {
		w.scroll = 0
	}
	if w.scroll > maxScroll {
		w.scroll = maxScroll
	}
	w.mu.Unlock()
	if w.invalidate != nil {
		w.invalidate()
	}
}
