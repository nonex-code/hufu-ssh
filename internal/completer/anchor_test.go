package completer

import (
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// anchorScreen is a screen whose text and size a test sets.
type anchorScreen struct {
	mu         sync.Mutex
	text       string
	cols, rows int
}

func (s *anchorScreen) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text
}

func (s *anchorScreen) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

func (s *anchorScreen) set(text string) {
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
}

// newAnchorComp is a completer over the given screen with no store: Anchor
// reads the screen, the tracked line and the remembered prompt only.
func newAnchorComp(t *testing.T, scr Screen) *Completer {
	t.Helper()
	comp := New(Config{Screen: scr, Debounce: -1})
	t.Cleanup(func() { _ = comp.Close() })
	return comp
}

// ----- The widget's Text(), measured: the row model Anchor rests on. -----

// realTerminal is a live terminal widget on a pipe, 80x24 unless resized.
func realTerminal(t *testing.T, cols, rows int) *terminal.Terminal {
	t.Helper()
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	client, server := net.Pipe()
	t.Cleanup(func() { server.Close() })
	term, err := terminal.New(terminal.Options{Conn: client})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() { term.Close() })
	term.Resize(cols, rows)
	return term
}

// TestScreenTextShapeFromTheWidget is the fact Anchor's row count rests on,
// asserted against the real widget (github.com/egoist/mygo/plugins/terminal
// exports no cursor position, so Text() is all there is):
//
//   - no trailing blank rows and no trailing newline: the text ends with the
//     last row that carries anything;
//   - a row's trailing spaces are trimmed (a prompt "user@host:~$ " reads as
//     "user@host:~$"), while a blank row in the middle stays an empty line;
//   - a soft-wrapped line is joined back into one logical line, so the rows it
//     takes on screen have to be counted from its width;
//   - an empty screen is the empty string, and after a clear only what was
//     drawn since stays.
func TestScreenTextShapeFromTheWidget(t *testing.T) {
	term := realTerminal(t, 80, 24)
	if got := term.Text(); got != "" {
		t.Fatalf("empty screen = %q, want the empty string", got)
	}

	term.Feed([]byte("user@host:~$ "))
	if got := term.Text(); got != "user@host:~$" {
		t.Fatalf("prompt row = %q, want the trailing space trimmed", got)
	}

	term.Feed([]byte("ls\r\n"))
	if got, want := term.Text(), "user@host:~$ ls"; got != want {
		t.Fatalf("after Enter = %q, want %q (no trailing blank row)", got, want)
	}

	// A blank row in the middle is a real empty logical line, and so is a
	// blank row at the top: a screen whose first row is empty has its content
	// on the second row.
	term.Feed([]byte("a\r\n\r\nb"))
	if got, want := term.Text(), "user@host:~$ ls\na\n\nb"; got != want {
		t.Fatalf("blank row = %q, want %q", got, want)
	}
	blank := realTerminal(t, 20, 5)
	blank.Feed([]byte("\r\n\r\n$ "))
	if got, want := blank.Text(), "\n\n$"; got != want {
		t.Fatalf("leading blank rows = %q, want %q", got, want)
	}

	// A long line wraps on screen but is joined in the text: it is ONE
	// logical line, longer than the screen is wide.
	long := realTerminal(t, 80, 24)
	long.Feed([]byte("$ " + strings.Repeat("x", 100)))
	if got := long.Text(); got != "$ "+strings.Repeat("x", 100) || strings.Contains(got, "\n") {
		t.Fatalf("wrapped line = %q, want one unwrapped logical line", got)
	}

	// Content taller than the screen keeps its scrollback: 41 lines on a
	// 24-row screen, the prompt last.
	tall := realTerminal(t, 80, 24)
	tall.Feed([]byte(strings.Repeat("filler\r\n", 40) + "$ "))
	got := tall.Text()
	if n := strings.Count(got, "\n") + 1; n != 41 {
		t.Fatalf("tall screen = %d lines, want 41 (scrollback plus screen)", n)
	}
	if !strings.HasSuffix(got, "\n$") {
		t.Fatalf("tall screen does not end on the prompt row: %q", got[len(got)-20:])
	}

	// A clear drops everything drawn before it.
	cleared := realTerminal(t, 80, 24)
	cleared.Feed([]byte("old1\r\nold2\r\n\x1b[H\x1b[2Juser@host:~$ "))
	if got, want := cleared.Text(), "user@host:~$"; got != want {
		t.Fatalf("after clear = %q, want %q", got, want)
	}
}

// -----
// Anchor on the real widget: the row is the one the shell draws its prompt on.
// -----

// TestAnchorFollowsTheRealScreen drives the completer off a live terminal
// widget: candidates sit at the bottom of a full screen, at the top right after
// a clear, and on the second row of a wrapped line.
func TestAnchorFollowsTheRealScreen(t *testing.T) {
	t.Run("a full screen puts the cursor on the last row", func(t *testing.T) {
		term := realTerminal(t, 80, 24)
		term.Feed([]byte(strings.Repeat("filler\r\n", 40) + "user@host:~$ "))
		comp := newAnchorComp(t, term)
		comp.Typed([]byte("ls")) // the prompt is learned from the screen here
		term.Feed([]byte("ls"))  // the shell echoes the line back
		a := comp.Anchor()
		if !a.OK || a.Row != 23 || a.Col != 15 || a.Cols != 80 || a.Rows != 24 {
			t.Fatalf("anchor = %+v, want row 23 col 15 on an 80x24 screen", a)
		}
	})

	t.Run("after a clear the cursor is back at the top", func(t *testing.T) {
		term := realTerminal(t, 80, 24)
		term.Feed([]byte(strings.Repeat("old\r\n", 40)))
		comp := newAnchorComp(t, term)
		// Ctrl-L: the shell wipes the screen, the scrollback stays. The read
		// path hands the bytes to the completer before the widget draws them,
		// which is what the completer's mark of the text rests on.
		chunk := []byte("\x1b[H\x1b[2Juser@host:~$ ")
		comp.ObserveBytes(chunk)
		term.Feed(chunk)
		comp.Typed([]byte("k"))
		comp.ObserveBytes([]byte("k"))
		term.Feed([]byte("k"))
		a := comp.Anchor()
		if !a.OK || a.Row != 0 || a.Col != 14 {
			t.Fatalf("anchor = %+v, want row 0 col 14 under a cleared screen", a)
		}
	})

	t.Run("a clear that wipes the scrollback too", func(t *testing.T) {
		term := realTerminal(t, 80, 24)
		term.Feed([]byte(strings.Repeat("old\r\n", 40)))
		comp := newAnchorComp(t, term)
		// The `clear` command: the screen and its scrollback both go.
		chunk := []byte("\x1b[H\x1b[2J\x1b[3Juser@host:~$ ")
		comp.ObserveBytes(chunk)
		term.Feed(chunk)
		a := comp.Anchor()
		if !a.OK || a.Row != 0 {
			t.Fatalf("anchor = %+v, want row 0 after the scrollback went too", a)
		}
	})

	t.Run("a wrapped line puts the cursor on the wrapped row", func(t *testing.T) {
		term := realTerminal(t, 80, 24)
		term.Feed([]byte("$ "))
		comp := newAnchorComp(t, term)
		line := strings.Repeat("a", 100)
		comp.Typed([]byte(line))
		term.Feed([]byte(line))
		a := comp.Anchor()
		// "$ " plus 100 cells is 102 cells: 80 on the first row, 22 on the
		// second.
		if !a.OK || a.Row != 1 || a.Col != 22 {
			t.Fatalf("anchor = %+v, want row 1 col 22", a)
		}
	})

	t.Run("a wide (CJK) line counts two cells a rune", func(t *testing.T) {
		term := realTerminal(t, 40, 10)
		term.Feed([]byte("$ "))
		comp := newAnchorComp(t, term)
		line := strings.Repeat("中", 30)
		comp.Typed([]byte(line))
		term.Feed([]byte(line))
		a := comp.Anchor()
		// "$ " plus 30 ideographs is 62 cells on a 40-cell screen: the second
		// row holds 22 of them.
		if !a.OK || a.Row != 1 || a.Col != 22 {
			t.Fatalf("anchor = %+v, want row 1 col 22 (62 cells on 40)", a)
		}
	})
}

// -----
// Anchor's edges, on a screen a test sets.
// -----

func TestAnchorOnAScreen(t *testing.T) {
	prompt := "user@host:~$"

	// A widget whose text starts with a newline has content on its second row
	// (reviewer probe on a live widget, 20x5: feed "\r\n$ " reads as
	// "\n$"): the leading blank row counts like any other.
	t.Run("a leading blank row puts the prompt on row 1", func(t *testing.T) {
		scr := &anchorScreen{text: "\n$", cols: 20, rows: 5}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("ls"))
		scr.set("\n$ ls")
		a := comp.Anchor()
		if !a.OK || a.Row != 1 || a.Col != 4 {
			t.Fatalf("anchor = %+v, want row 1 col 4 under a leading blank row", a)
		}
	})

	t.Run("an empty screen anchors at the origin", func(t *testing.T) {
		scr := &anchorScreen{text: "", cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		a := comp.Anchor()
		if !a.OK || a.Row != 0 || a.Col != 0 {
			t.Fatalf("anchor = %+v, want row 0 col 0 on an empty screen", a)
		}
	})

	t.Run("content taller than the screen", func(t *testing.T) {
		scr := &anchorScreen{text: strings.Repeat("filler\n", 30) + prompt, cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("ls"))
		scr.set(strings.Repeat("filler\n", 30) + prompt + " ls")
		a := comp.Anchor()
		if !a.OK || a.Row != 23 || a.Col != len(prompt)+3 {
			t.Fatalf("anchor = %+v, want row 23 col %d", a, len(prompt)+3)
		}
	})

	t.Run("a short screen anchors at the top", func(t *testing.T) {
		scr := &anchorScreen{text: prompt, cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("k"))
		scr.set(prompt + " k")
		a := comp.Anchor()
		if !a.OK || a.Row != 0 || a.Col != len(prompt)+2 {
			t.Fatalf("anchor = %+v, want row 0 col %d", a, len(prompt)+2)
		}
		if a.Cols != 80 || a.Rows != 24 {
			t.Fatalf("grid = %dx%d, want 80x24", a.Cols, a.Rows)
		}
	})

	t.Run("a line that exactly fills its row is at the row's last cell", func(t *testing.T) {
		scr := &anchorScreen{text: "$", cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		line := strings.Repeat("y", 78)
		comp.Typed([]byte(line))
		scr.set("$ " + line)
		a := comp.Anchor()
		if !a.OK || a.Row != 0 || a.Col != 79 {
			t.Fatalf("anchor = %+v, want row 0 col 79 (pending wrap)", a)
		}
	})

	t.Run("a wrapped line counts its rows", func(t *testing.T) {
		scr := &anchorScreen{text: "$", cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		line := strings.Repeat("a", 100)
		comp.Typed([]byte(line))
		scr.set("$ " + line)
		a := comp.Anchor()
		if !a.OK || a.Row != 1 || a.Col != 22 {
			t.Fatalf("anchor = %+v, want row 1 col 22", a)
		}
	})

	// The echo of the last keystrokes has not come back yet: the screen still
	// shows only the prompt, so the prompt's own trailing space (which the
	// widget's text trims) is unknown and the column is one cell short. That
	// is the documented estimate — never further right than the cursor.
	t.Run("a screen that lags the typing is one cell short, not wrong", func(t *testing.T) {
		scr := &anchorScreen{text: strings.Repeat("filler\n", 30) + prompt, cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("ls"))
		a := comp.Anchor()
		if !a.OK || a.Row != 23 || a.Col != len(prompt)+2 {
			t.Fatalf("anchor = %+v, want row 23 col %d", a, len(prompt)+2)
		}
	})

	t.Run("a line the tracker lost is read off the screen", func(t *testing.T) {
		scr := &anchorScreen{text: prompt, cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("k"))
		comp.Typed([]byte("\x1b[A")) // ↑: the tracker loses the line
		row := prompt + " kubectl get po"
		scr.set(row)
		comp.Typed([]byte("o"))
		a := comp.Anchor()
		if !a.OK || a.Row != 0 || a.Col != len(row) {
			t.Fatalf("anchor = %+v, want row 0 col %d", a, len(row))
		}
	})

	t.Run("the tracker lost the line and the screen cannot say what it is", func(t *testing.T) {
		scr := &anchorScreen{text: "", cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("\x1b[A"))
		scr.set("some other program's output")
		if a := comp.Anchor(); a.OK {
			t.Fatalf("anchor = %+v, want OK=false with no prompt to read the line by", a)
		}
	})

	t.Run("an alternate screen has no anchor", func(t *testing.T) {
		scr := &anchorScreen{text: prompt, cols: 80, rows: 24}
		comp := newAnchorComp(t, scr)
		comp.Typed([]byte("ls"))
		comp.ObserveBytes([]byte("\x1b[?1049h")) // a full-screen program takes over
		a := comp.Anchor()
		if a.OK {
			t.Fatalf("anchor = %+v, want OK=false on the alternate screen", a)
		}
		if a.Cols != 80 || a.Rows != 24 {
			t.Fatalf("grid = %dx%d, want the size kept for the caller", a.Cols, a.Rows)
		}
	})
}

// TestAnchorAfterAClear: Ctrl-L wipes the visible screen and leaves the
// scrollback in the text, so the screen draws its prompt again from its top
// row while the text still carries the old lines above it.
func TestAnchorAfterAClear(t *testing.T) {
	scrollback := strings.Repeat("old\n", 17)
	scr := &anchorScreen{text: scrollback + strings.Repeat("old\n", 23) + "user@host:~$", cols: 80, rows: 24}
	comp := newAnchorComp(t, scr)
	comp.Typed([]byte("ls"))

	// The clear arrives on its own chunk, before the widget draws it: the
	// completer samples the text as it stands.
	comp.ObserveBytes([]byte("\x1b[H\x1b[2J"))
	scr.set(scrollback + "user@host:~$ ls")
	a := comp.Anchor()
	if !a.OK || a.Row != 0 {
		t.Fatalf("anchor = %+v, want row 0 (the prompt is at the top of the wiped screen)", a)
	}

	// What the screen draws after the clear grows down from the top.
	scr.set(scrollback + "out\nout\nout\nuser@host:~$ ls")
	a = comp.Anchor()
	if !a.OK || a.Row != 3 {
		t.Fatalf("anchor = %+v, want row 3 under three lines of output", a)
	}

	// A screenful and more after the clear: the cursor is at the bottom again.
	scr.set(scrollback + strings.Repeat("out\n", 30) + "user@host:~$ ls")
	a = comp.Anchor()
	if !a.OK || a.Row != 23 {
		t.Fatalf("anchor = %+v, want row 23 after a screenful of new output", a)
	}
}

// TestAnchorAfterAClearThatWipesTheScrollback: `clear` sends CSI 3 J too, so
// nothing stands above the screen and the whole text counts.
func TestAnchorAfterAClearThatWipesTheScrollback(t *testing.T) {
	scr := &anchorScreen{text: strings.Repeat("old\n", 40) + "user@host:~$", cols: 80, rows: 24}
	comp := newAnchorComp(t, scr)
	comp.Typed([]byte("ls"))
	comp.ObserveBytes([]byte("\x1b[H\x1b[2J\x1b[3J"))
	scr.set("user@host:~$ ls")
	if a := comp.Anchor(); !a.OK || a.Row != 0 {
		t.Fatalf("anchor = %+v, want row 0", a)
	}
}

// TestAnchorIgnoresAClearInsideAFullScreenProgram: what a full-screen program
// wipes says nothing about the screen the user comes back to.
func TestAnchorIgnoresAClearInsideAFullScreenProgram(t *testing.T) {
	full := strings.Repeat("old\n", 40) + "user@host:~$"
	scr := &anchorScreen{text: full, cols: 80, rows: 24}
	comp := newAnchorComp(t, scr)
	comp.Typed([]byte("ls"))
	comp.ObserveBytes([]byte("\x1b[?1049h\x1b[H\x1b[2J"))
	comp.ObserveBytes([]byte("\x1b[?1049l"))
	if a := comp.Anchor(); !a.OK || a.Row != 23 {
		t.Fatalf("anchor = %+v, want row 23 on the screen the user returned to", a)
	}
}

func TestClearEffectOf(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want clearEffect
	}{
		{"plain output", "ls -l\r\n", clearNone},
		{"wipe the display", "\x1b[H\x1b[2J", clearDisplay},
		{"wipe the scrollback too", "\x1b[H\x1b[2J\x1b[3J", clearAll},
		{"scrollback only", "\x1b[3J", clearAll},
		{"terminal reset", "\x1bc", clearAll},
		{"another CSI J", "\x1b[1J\x1b[0J", clearNone},
		{"a clear then a scrollback wipe", "\x1b[2J\x1b[3J", clearAll},
		{"a scrollback wipe then a clear", "\x1b[3J\x1b[2J", clearAll},
		{"escape other than a clear", "\x1b[?1049h\x1b[0m", clearNone},
		{"truncated", "\x1b[", clearNone},
		{"trailing escape", "\x1b", clearNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clearEffectOf([]byte(tc.in)); got != tc.want {
				t.Fatalf("clearEffectOf(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// TestAnchorWithoutAScreen: no Screen, a size of nothing, or a closed
// completer leave nothing to anchor on.
func TestAnchorWithoutAScreen(t *testing.T) {
	if a := newAnchorComp(t, nil).Anchor(); a.OK || a != (Anchor{}) {
		t.Fatalf("anchor with no screen = %+v, want the zero Anchor", a)
	}

	scr := &anchorScreen{text: "$ ls", cols: 0, rows: 0}
	comp := newAnchorComp(t, scr)
	comp.Typed([]byte("ls"))
	if a := comp.Anchor(); a.OK {
		t.Fatalf("anchor with a 0x0 screen = %+v, want OK=false", a)
	}

	scr2 := &anchorScreen{text: "$", cols: 80, rows: -1}
	comp2 := newAnchorComp(t, scr2)
	comp2.Typed([]byte("l"))
	if a := comp2.Anchor(); a.OK {
		t.Fatalf("anchor with a negative row count = %+v, want OK=false", a)
	}

	scr3 := &anchorScreen{text: "$", cols: 80, rows: 24}
	comp3 := newAnchorComp(t, scr3)
	comp3.Typed([]byte("l"))
	if err := comp3.Close(); err != nil {
		t.Fatal(err)
	}
	if a := comp3.Anchor(); a.OK {
		t.Fatalf("anchor after Close = %+v, want OK=false", a)
	}
}

// -----
// The row and cell arithmetic behind Anchor.
// -----

func TestScreenRowsOf(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		cols, rows int
		want       int
	}{
		{"an empty screen is one row", "", 80, 24, 1},
		{"one row", "user@host:~$", 80, 24, 1},
		{"three rows, one of them blank", "a\n\nb", 80, 24, 3},
		// Leading blank rows count: a widget whose text starts with a newline
		// has content on the second row, not on the first (reviewer probe on
		// a live widget, 20x5: feed "\r\n$ " reads as "\n$").
		{"a leading blank row", "\n$", 20, 5, 2},
		{"two leading blank rows", "\n\n$", 20, 5, 3},
		{"a leading blank row and a wrapped line", "\n" + strings.Repeat("x", 40), 20, 5, 3},
		{"trailing carriage returns", "a\r\nb\r", 80, 24, 2},
		{"a wrapped line takes two rows", "$ " + strings.Repeat("x", 100), 80, 24, 2},
		{"a line of exactly one row", strings.Repeat("x", 80), 80, 24, 1},
		{"a line one cell over", strings.Repeat("x", 81), 80, 24, 2},
		{"a wide line wraps at half the runes", "$ " + strings.Repeat("中", 30), 40, 10, 2},
		{"capped at the screen's rows", strings.Repeat("filler\n", 40) + "$", 80, 24, 24},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := screenRowsOf(strings.Split(tc.text, "\n"), tc.cols, tc.rows); got != tc.want {
				t.Fatalf("screenRowsOf(%q, %d, %d) = %d, want %d", tc.text, tc.cols, tc.rows, got, tc.want)
			}
		})
	}
}

func TestCellWidths(t *testing.T) {
	cases := []struct {
		s    string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"中", 2},
		{"a中b", 4},
		{"$ ls", 4},
		{"e\u0301", 1}, // e plus a combining acute
		{"\x1b", 0},
	}
	for _, tc := range cases {
		if got := cellWidths(tc.s); got != tc.want {
			t.Fatalf("cellWidths(%q) = %d, want %d", tc.s, got, tc.want)
		}
	}
}
