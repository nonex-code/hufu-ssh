package vtscreen

import (
	"strings"
	"testing"
)

// text returns the screen's text one line at a time (without trimming), for
// readable failures: line i of the screen is s.line(i).
func line(s *Screen, y int) string {
	ln := s.Lines()[s.Scrollback()+y]
	var b strings.Builder
	for x := 0; x < len(ln.Cells); x++ {
		b.WriteString(ln.Text(x))
	}
	return strings.TrimRight(b.String(), " ")
}

func TestPlainText(t *testing.T) {
	s := New(20, 3)
	s.Feed([]byte("hello"))
	if got := line(s, 0); got != "hello" {
		t.Fatalf("row 0 = %q", got)
	}
	if c := s.Cursor(); c.X != 5 || c.Y != 0 {
		t.Fatalf("cursor = %+v", c)
	}
	s.Feed([]byte("\r\nworld"))
	if got := line(s, 1); got != "world" {
		t.Fatalf("row 1 = %q", got)
	}
	if got := s.Text(); got != "hello\nworld" {
		t.Fatalf("Text = %q", got)
	}
}

func TestWrapAndDeferredWrap(t *testing.T) {
	s := New(5, 3)
	s.Feed([]byte("abcde"))
	// The fifth character filled the row; the cursor stays on it until
	// something is written.
	if c := s.Cursor(); c.X != 4 || c.Y != 0 {
		t.Fatalf("cursor after a full row = %+v", c)
	}
	s.Feed([]byte("f"))
	if got := line(s, 0); got != "abcde" {
		t.Fatalf("row 0 = %q", got)
	}
	if got := line(s, 1); got != "f" {
		t.Fatalf("row 1 = %q", got)
	}
	// A full row wraps soft: Text joins it.
	if got := s.Text(); got != "abcdef" {
		t.Fatalf("Text = %q", got)
	}
}

func TestScrollAndScrollback(t *testing.T) {
	s := New(10, 2)
	s.Feed([]byte("one\r\ntwo\r\nthree"))
	if got := line(s, 0); got != "two" {
		t.Fatalf("row 0 = %q", got)
	}
	if got := line(s, 1); got != "three" {
		t.Fatalf("row 1 = %q", got)
	}
	if s.Scrollback() != 1 {
		t.Fatalf("scrollback = %d", s.Scrollback())
	}
	if got := s.Text(); got != "one\ntwo\nthree" {
		t.Fatalf("Text = %q", got)
	}
}

func TestCursorMovement(t *testing.T) {
	s := New(10, 5)
	var answers []string
	s.SetReply(func(p []byte) { answers = append(answers, string(p)) })
	s.Feed([]byte("\x1b[3;4H"))
	if c := s.Cursor(); c.X != 3 || c.Y != 2 {
		t.Fatalf("cursor = %+v", c)
	}
	s.Feed([]byte("\x1b[2A"))
	if c := s.Cursor(); c.Y != 0 {
		t.Fatalf("CUU: %+v", c)
	}
	s.Feed([]byte("\x1b[2B\x1b[3C\x1b[1D"))
	if c := s.Cursor(); c.X != 5 || c.Y != 2 {
		t.Fatalf("CUD/CUF/CUB: %+v", c)
	}
	s.Feed([]byte("\x1b[6n"))
	if len(answers) != 1 || answers[0] != "\x1b[3;6R" {
		t.Fatalf("CPR = %q", answers)
	}
}

func TestErase(t *testing.T) {
	s := New(6, 3)
	fill := func() { s.Feed([]byte("abcdef\r\ngijklm\r\nnopqrs")) }
	fill()
	s.Feed([]byte("\x1b[1;3H\x1b[K"))
	if got := line(s, 0); got != "ab" {
		t.Fatalf("EL 0 = %q", got)
	}
	s.Feed([]byte("\x1b[2J"))
	if got := line(s, 1); got != "" {
		t.Fatalf("ED 2 left %q", got)
	}
	if got := s.Text(); got != "" {
		t.Fatalf("Text after ED 2 = %q", got)
	}
	s.Feed([]byte("\x1b[Habcdef\x1b[1;4H\x1b[1K"))
	if got := line(s, 0); got != "    ef" {
		t.Fatalf("EL 1 = %q", got)
	}
	s.Feed([]byte("\x1b[1;3H\x1b[2K"))
	if got := line(s, 0); got != "" {
		t.Fatalf("EL 2 = %q", got)
	}
}

func TestInsertDeleteCells(t *testing.T) {
	s := New(8, 2)
	s.Feed([]byte("abcdef\x1b[1;3H\x1b[2@"))
	if got := line(s, 0); got != "ab  cdef" {
		t.Fatalf("ICH = %q", got)
	}
	s.Feed([]byte("\x1b[1;3H\x1b[2P"))
	if got := line(s, 0); got != "abcdef" {
		t.Fatalf("DCH = %q", got)
	}
}

func TestScrollRegion(t *testing.T) {
	s := New(8, 4)
	s.Feed([]byte("\x1b[H")) // home
	s.Feed([]byte("a\r\nb\r\nc\r\nd"))
	s.Feed([]byte("\x1b[2;3r")) // region rows 2..3
	s.Feed([]byte("\x1b[3;1H\n"))
	// Only the region scrolled: row 1 and row 4 keep their text.
	if got := line(s, 0); got != "a" {
		t.Errorf("row 0 = %q", got)
	}
	if got := line(s, 1); got != "c" {
		t.Errorf("row 1 = %q", got)
	}
	if got := line(s, 2); got != "" {
		t.Errorf("row 2 = %q", got)
	}
	if got := line(s, 3); got != "d" {
		t.Errorf("row 3 = %q", got)
	}
	if s.Scrollback() != 0 {
		t.Errorf("a scrolling region must not make scrollback, got %d", s.Scrollback())
	}
}

func TestInsertDeleteLines(t *testing.T) {
	s := New(8, 4)
	s.Feed([]byte("a\r\nb\r\nc\r\nd"))
	s.Feed([]byte("\x1b[2;1H\x1b[1L"))
	if got := line(s, 1); got != "" {
		t.Errorf("after IL row 1 = %q", got)
	}
	if got := line(s, 3); got != "c" {
		t.Errorf("after IL row 3 = %q", got)
	}
	s.Feed([]byte("\x1b[2;1H\x1b[1M"))
	// After the insert the rows were a, blank, b, c: deleting row 1 brings b
	// up and pushes c to row 2.
	if got := line(s, 1); got != "b" {
		t.Errorf("after DL row 1 = %q", got)
	}
	if got := line(s, 2); got != "c" {
		t.Errorf("after DL row 2 = %q", got)
	}
	if got := line(s, 3); got != "" {
		t.Errorf("after DL row 3 = %q", got)
	}
}

func TestAlternateScreen(t *testing.T) {
	s := New(10, 3)
	s.Feed([]byte("main\r\n"))
	s.Feed([]byte("\x1b[?1049h"))
	if !s.Modes().AltScreen {
		t.Fatal("alt screen mode not set")
	}
	s.Feed([]byte("\x1b[2;1Halt screen"))
	if got := line(s, 1); got != "alt screen" {
		t.Fatalf("alt row 1 = %q", got)
	}
	s.Feed([]byte("\x1b[?1049l"))
	if s.Modes().AltScreen {
		t.Fatal("alt screen mode still set")
	}
	if got := line(s, 0); got != "main" {
		t.Fatalf("main row 0 = %q", got)
	}
	if c := s.Cursor(); c.Y != 1 {
		t.Fatalf("cursor after leaving the alt screen = %+v", c)
	}
	// The alt screen leaves no scrollback behind.
	if s.Scrollback() != 0 {
		t.Fatalf("scrollback = %d", s.Scrollback())
	}
}

func TestWideCharacters(t *testing.T) {
	s := New(8, 2)
	s.Feed([]byte("中文x"))
	ln := s.Lines()[s.Scrollback()]
	if c := ln.Cells[0]; c.Rune != '中' || c.Width != 2 {
		t.Fatalf("cell 0 = %+v", c)
	}
	if c := ln.Cells[1]; c.Width != 3 {
		t.Fatalf("cell 1 = %+v, want a continuation", c)
	}
	if got := ln.Text(0); got != "中" {
		t.Fatalf("Text(0) = %q", got)
	}
	if c := ln.Cells[4]; c.Rune != 'x' || c.Width != 1 {
		t.Fatalf("cell 4 = %+v", c)
	}
	if c := s.Cursor(); c.X != 5 {
		t.Fatalf("cursor = %+v", c)
	}
	if got := s.Text(); got != "中文x" {
		t.Fatalf("Text = %q", got)
	}
}

func TestWideCharacterAtTheLastColumn(t *testing.T) {
	s := New(4, 2)
	s.Feed([]byte("abc中"))
	// 中 (two cells) does not fit in the last column: it goes to the next row.
	if got := line(s, 0); got != "abc" {
		t.Fatalf("row 0 = %q", got)
	}
	if got := line(s, 1); got != "中" {
		t.Fatalf("row 1 = %q", got)
	}
}

func TestCombiningMark(t *testing.T) {
	s := New(6, 1)
	s.Feed([]byte("e\u0301x"))
	ln := s.Lines()[s.Scrollback()]
	if got := ln.Text(0); got != "e\u0301" {
		t.Fatalf("Text(0) = %q, want e + U+0301", got)
	}
	if got := ln.Text(1); got != "x" {
		t.Fatalf("Text(1) = %q", got)
	}
	if c := s.Cursor(); c.X != 2 {
		t.Fatalf("cursor = %+v", c)
	}
}

func TestSGR(t *testing.T) {
	s := New(20, 1)
	s.Feed([]byte("\x1b[1;3;31mX\x1b[0mY"))
	ln := s.Lines()[s.Scrollback()]
	x := ln.Cells[0]
	if !x.Style.Bold() || !x.Style.Italic() {
		t.Errorf("attrs = %+v", x.Style)
	}
	if x.Style.FG.Kind != ColorIndexed || x.Style.FG.Idx != 1 {
		t.Errorf("fg = %+v", x.Style.FG)
	}
	y := ln.Cells[1]
	if y.Style.Attr != 0 || y.Style.FG.Kind != ColorDefault {
		t.Errorf("reset did not clear: %+v", y.Style)
	}
	s.Feed([]byte("\x1b[38;5;196m\x1b[48;2;1;2;3mZ"))
	z := ln.Cells[2]
	if z.Style.FG.Kind != ColorRGB || z.Style.FG.R != 255 || z.Style.FG.G != 0 {
		t.Errorf("256-colour fg = %+v", z.Style.FG)
	}
	if z.Style.BG.Kind != ColorRGB || z.Style.BG.G != 2 || z.Style.BG.B != 3 {
		t.Errorf("truecolour bg = %+v", z.Style.BG)
	}
	// The colon form names the same colours.
	s.Feed([]byte("\x1b[0m\x1b[38:2::10:20:30mW"))
	w := ln.Cells[3]
	if w.Style.FG.Kind != ColorRGB || w.Style.FG.R != 10 || w.Style.FG.G != 20 || w.Style.FG.B != 30 {
		t.Errorf("colon form fg = %+v", w.Style.FG)
	}
	// The first 16 stay palette entries, so a theme switch repaints them.
	s.Feed([]byte("\x1b[0m\x1b[32;100mP"))
	p := ln.Cells[4]
	if p.Style.FG.Kind != ColorIndexed || p.Style.FG.Idx != 2 {
		t.Errorf("fg 32 = %+v", p.Style.FG)
	}
	if p.Style.BG.Kind != ColorIndexed || p.Style.BG.Idx != 8 {
		t.Errorf("bg 100 = %+v", p.Style.BG)
	}
}

func TestEraseUsesBackgroundColour(t *testing.T) {
	s := New(6, 1)
	s.Feed([]byte("\x1b[41mab\x1b[K"))
	ln := s.Lines()[s.Scrollback()]
	if c := ln.Cells[4]; c.Rune != 0 || c.Style.BG.Kind != ColorIndexed || c.Style.BG.Idx != 1 {
		t.Fatalf("erased cell = %+v, want a blank with the red background", c)
	}
}

func TestOSCTitleAndDir(t *testing.T) {
	s := New(10, 2)
	s.Feed([]byte("\x1b]0;user@host: ~\x07hi"))
	if got := s.Title(); got != "user@host: ~" {
		t.Fatalf("title = %q", got)
	}
	if got := line(s, 0); got != "hi" {
		t.Fatalf("row = %q", got)
	}
	s.Feed([]byte("\x1b]7;file://host/home/user%20x\x1b\\"))
	if got := s.Dir(); got != "/home/user x" {
		t.Fatalf("dir = %q", got)
	}
}

func TestDCSIsSwallowed(t *testing.T) {
	s := New(20, 1)
	s.Feed([]byte("\x1bPq#0;2;0;0;0#1!10~\x1b\\ok"))
	if got := line(s, 0); got != "ok" {
		t.Fatalf("row = %q", got)
	}
}

func TestDECGraphicsCharset(t *testing.T) {
	s := New(10, 1)
	s.Feed([]byte("\x1b(0lqk\x1b(Bx"))
	if got := line(s, 0); got != "┌─┐x" {
		t.Fatalf("row = %q", got)
	}
}

func TestModesTracked(t *testing.T) {
	s := New(10, 2)
	if !s.Modes().Wrap {
		t.Fatal("wrap must start on")
	}
	s.Feed([]byte("\x1b[?1h\x1b[?2004h\x1b[?1002h\x1b[?1006h\x1b[?25l\x1b[?2026h"))
	m := s.Modes()
	if !m.AppCursorKeys || !m.BracketedPaste || m.MouseMode != 1002 || !m.MouseSGR || !m.SyncOutput {
		t.Fatalf("modes = %+v", m)
	}
	if s.Cursor().Visible {
		t.Fatal("cursor should be hidden")
	}
	s.Feed([]byte("\x1b[?1002l\x1b[?25h"))
	if m := s.Modes(); m.MouseMode != 0 || !s.Cursor().Visible {
		t.Fatalf("modes after reset = %+v, visible %v", m, s.Cursor().Visible)
	}
}

func TestSplitFeedMatchesWholeFeed(t *testing.T) {
	in := []byte("\x1b[1;31m红色\x1b[0m text\x1b]0;标题\x07\x1b[2;1Hsecond中\r\n")
	whole := New(20, 4)
	whole.Feed(in)

	for _, size := range []int{1, 2, 3, 7} {
		s := New(20, 4)
		for i := 0; i < len(in); i += size {
			end := i + size
			if end > len(in) {
				end = len(in)
			}
			s.Feed(in[i:end])
		}
		if s.Text() != whole.Text() {
			t.Errorf("split by %d: Text = %q, want %q", size, s.Text(), whole.Text())
		}
		if s.Title() != whole.Title() {
			t.Errorf("split by %d: title = %q", size, s.Title())
		}
		if s.Cursor() != whole.Cursor() {
			t.Errorf("split by %d: cursor = %+v, want %+v", size, s.Cursor(), whole.Cursor())
		}
	}
}

func TestResize(t *testing.T) {
	s := New(10, 3)
	s.Feed([]byte("abcdefghij\r\nkl"))
	s.Resize(5, 2)
	if cols, rows := s.Size(); cols != 5 || rows != 2 {
		t.Fatalf("size = %d,%d", cols, rows)
	}
	if got := line(s, 0); got != "abcde" {
		t.Fatalf("row 0 = %q", got)
	}
	if got := line(s, 1); got != "kl" {
		t.Fatalf("row 1 = %q", got)
	}
	s.Resize(8, 4)
	if got := line(s, 0); got != "abcde" {
		t.Fatalf("row 0 after growing = %q", got)
	}
	if got := line(s, 3); got != "" {
		t.Fatalf("row 3 after growing = %q", got)
	}
	// The cursor is clamped into the new screen.
	s.Feed([]byte("\x1b[4;8H"))
	s.Resize(4, 2)
	if c := s.Cursor(); c.X != 3 || c.Y != 1 {
		t.Fatalf("cursor after shrinking = %+v", c)
	}
}

func TestResetRestoresDefaults(t *testing.T) {
	s := New(8, 2)
	s.Feed([]byte("\x1b[?1h\x1b[31mtext\x1b[?1049h"))
	s.Feed([]byte("\x1bc")) // RIS
	m := s.Modes()
	if m.AppCursorKeys || m.AltScreen || !m.Wrap {
		t.Fatalf("modes after RIS = %+v", m)
	}
	if s.Cursor().X != 0 || s.Cursor().Y != 0 {
		t.Fatalf("cursor after RIS = %+v", s.Cursor())
	}
	if s.Text() != "" {
		t.Fatalf("text after RIS = %q", s.Text())
	}
}

func TestTabStops(t *testing.T) {
	s := New(20, 1)
	s.Feed([]byte("\tx"))
	if c := s.Cursor(); c.X != 9 {
		t.Fatalf("cursor after a tab = %+v", c)
	}
	s.Feed([]byte("\x1b[Z"))
	if c := s.Cursor(); c.X != 8 {
		t.Fatalf("cursor after a back tab = %+v", c)
	}
}

func TestBackspaceAtColumnZero(t *testing.T) {
	s := New(5, 1)
	s.Feed([]byte("\b\bx"))
	if got := line(s, 0); got != "x" {
		t.Fatalf("row = %q", got)
	}
}

func TestDSRAndDA(t *testing.T) {
	s := New(10, 5)
	var got []string
	s.SetReply(func(p []byte) { got = append(got, string(p)) })
	s.Feed([]byte("\x1b[2;3H\x1b[6n"))
	s.Feed([]byte("\x1b[c"))
	s.Feed([]byte("\x1b[>c"))
	want := []string{"\x1b[2;3R", "\x1b[?1;2c", "\x1b[>0;276;0c"}
	if len(got) != len(want) {
		t.Fatalf("answers = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("answer %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestScrollbackLimit(t *testing.T) {
	s := New(4, 1)
	s.SetScrollback(2)
	s.Feed([]byte("a\r\nb\r\nc\r\nd"))
	if s.Scrollback() != 2 {
		t.Fatalf("scrollback = %d", s.Scrollback())
	}
	// Two lines above the screen, the screen's own row last.
	if got := s.Text(); got != "b\nc\nd" {
		t.Fatalf("Text = %q", got)
	}
}
