package vtscreen

import "testing"

// TestLinesCarryWhatTheViewDraws checks the API a window draws with: the
// lines, the cells with their styles, the graphemes, the cursor and the modes.
func TestLinesCarryWhatTheViewDraws(t *testing.T) {
	s := New(8, 2)
	s.Feed([]byte("\x1b[1;31m红\x1b[0mx\r\ny"))
	lines := s.Lines()
	if len(lines) != s.Scrollback()+2 {
		t.Fatalf("lines = %d, want scrollback+rows (%d)", len(lines), s.Scrollback()+2)
	}
	top := lines[len(lines)-2]
	if len(top.Cells) != 8 {
		t.Fatalf("row has %d cells, want 8", len(top.Cells))
	}
	if c := top.Cells[0]; c.Width != 2 || !c.Style.Bold() || c.Style.FG.Kind != ColorIndexed || c.Style.FG.Idx != 1 {
		t.Fatalf("wide cell = %+v", c)
	}
	if top.Cells[1].Width != 3 {
		t.Fatalf("the cell after a wide character = %+v, want a continuation", top.Cells[1])
	}
	if got := top.Text(0); got != "红" {
		t.Fatalf("Text(0) = %q", got)
	}
	if c := top.Cells[2]; c.Rune != 'x' || c.Style.Bold() || c.Style.FG.Kind != ColorDefault {
		t.Fatalf("cell after the reset = %+v", c)
	}
	cur := s.Cursor()
	if cur.X != 1 || cur.Y != 1 || !cur.Visible || cur.Shape != CursorBlock {
		t.Fatalf("cursor = %+v", cur)
	}
	if m := s.Modes(); !m.Wrap || m.AltScreen || m.AppCursorKeys {
		t.Fatalf("modes = %+v", m)
	}
}
