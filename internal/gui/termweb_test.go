package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/vtscreen"
)

// TestEncodeTermKey: the browser terminal's key encoding (web-term 1c) — the
// bytes a shell expects for each key, with DECCKM and the modifiers.
func TestEncodeTermKey(t *testing.T) {
	cases := []struct {
		name string
		k    termKey
		mods termMods
		app  bool
		text string
		want string
	}{
		{"printable text", termKeyRune, 0, false, "ls", "ls"},
		{"ctrl+c", termKeyRune, termModCtrl, false, "c", "\x03"},
		{"ctrl+z upper layout", termKeyRune, termModCtrl, false, "Z", "\x1a"},
		{"alt+x", termKeyRune, termModAlt, false, "x", "\x1bx"},
		{"enter", termKeyEnter, 0, false, "", "\r"},
		{"backspace", termKeyBackspace, 0, false, "", "\x7f"},
		{"tab", termKeyTab, 0, false, "", "\t"},
		{"shift+tab", termKeyTab, termModShift, false, "", "\x1b[Z"},
		{"escape", termKeyEscape, 0, false, "", "\x1b"},
		{"up normal", termKeyUp, 0, false, "", "\x1b[A"},
		{"down app", termKeyDown, 0, true, "", "\x1bOB"},
		{"left app", termKeyLeft, 0, true, "", "\x1bOD"},
		{"right normal", termKeyRight, 0, false, "", "\x1b[C"},
		{"home normal", termKeyHome, 0, false, "", "\x1b[H"},
		{"end app", termKeyEnd, 0, true, "", "\x1bOF"},
		{"delete", termKeyDelete, 0, false, "", "\x1b[3~"},
		{"insert", termKeyInsert, 0, false, "", "\x1b[2~"},
		{"pgup", termKeyPageUp, 0, false, "", "\x1b[5~"},
		{"pgdn", termKeyPageDown, 0, false, "", "\x1b[6~"},
		{"f1", termKeyF1, 0, false, "", "\x1bOP"},
		{"f5", termKeyF5, 0, false, "", "\x1b[15~"},
		{"f12", termKeyF12, 0, false, "", "\x1b[24~"},
		{"alt+up", termKeyUp, termModAlt, false, "", "\x1b\x1b[A"},
		{"empty rune", termKeyRune, 0, false, "", ""},
	}
	for _, tc := range cases {
		got := string(encodeTermKey(tc.k, tc.mods, tc.app, tc.text))
		if got != tc.want {
			t.Errorf("%s: encodeTermKey = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestBracketedPaste(t *testing.T) {
	if got := string(bracketedPaste("hi", false)); got != "hi" {
		t.Fatalf("paste off = %q", got)
	}
	if got := string(bracketedPaste("hi", true)); got != "\x1b[200~hi\x1b[201~" {
		t.Fatalf("paste on = %q", got)
	}
	// A paste that carries the end mark cannot end the region early.
	if got := string(bracketedPaste("a\x1b[201~b", true)); got != "\x1b[200~ab\x1b[201~" {
		t.Fatalf("nested end mark = %q", got)
	}
}

// TestTermSpanStyles: inverse swaps colours, hidden paints the background as
// the text colour, indexed colours resolve through the theme palette.
func TestTermSpanStyles(t *testing.T) {
	fg := [3]uint8{200, 200, 200}
	bg := [3]uint8{10, 20, 30}
	pal := termPalette(&TermTheme{})
	if pal == nil {
		t.Fatal("no palette for a theme")
	}
	// A red indexed foreground in reverse video: fg/bg swap.
	c := vtscreen.Cell{Rune: 'x', Width: 1, Style: vtscreen.Style{
		FG:   vtscreen.Color{Kind: vtscreen.ColorIndexed, Idx: 1},
		Attr: vtscreen.AttrInverse | vtscreen.AttrBold,
	}}
	sp := termSpan(c, pal, fg, bg)
	if sp.Weight != 700 {
		t.Fatalf("bold weight = %d, want 700", sp.Weight)
	}
	if sp.Color != uiRGB(bg) {
		t.Fatalf("inverse fg = %+v, want the default background %v", sp.Color, bg)
	}
	if sp.Background == uiRGB(bg) || sp.Background == uiRGB(fg) {
		t.Fatalf("inverse bg = %+v, want the resolved red", sp.Background)
	}

	// Hidden: nothing is drawn — the glyph takes the background colour.
	c2 := vtscreen.Cell{Rune: 's', Width: 1, Style: vtscreen.Style{Attr: vtscreen.AttrHidden}}
	sp2 := termSpan(c2, pal, fg, bg)
	if sp2.Color != sp2.Background {
		t.Fatalf("hidden cell colour = %+v, want its background %+v", sp2.Color, sp2.Background)
	}
}

// uiRGB turns a triple into the ui colour the span carries.
func uiRGB(c [3]uint8) ui.Color { return ui.RGB(c[0], c[1], c[2]) }

// TestTermVisibleRows copies the rows a view draws: the screen's own slice is
// invalidated by the next Feed, the copy is not.
func TestTermVisibleRows(t *testing.T) {
	scr := vtscreen.New(6, 2)
	scr.Feed([]byte("one\r\ntwo"))
	rows := termVisibleRows(scr, 2, 0)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if got := rows[0].Text(0); got != "o" {
		t.Fatalf("first cell = %q", got)
	}
	if cols, _ := scr.Size(); len(rows[0].Cells) != cols {
		t.Fatalf("row width = %d, want %d", len(rows[0].Cells), cols)
	}
	// The next Feed replaces the screen's lines; the frame already copied keeps
	// what it drew.
	scr.Feed([]byte("\r\nthree"))
	if got := rows[0].Text(0); got != "o" {
		t.Fatalf("the copied row changed after a Feed: %q", got)
	}
	// Scrolling back one line shows the scrollback row (after the screen
	// scrolled the first line up).
	back := termVisibleRows(scr, 2, 1)
	if len(back) != 2 {
		t.Fatalf("scrolled rows = %d", len(back))
	}
}
