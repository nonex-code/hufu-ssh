package gui

// The browser terminal's view helpers (web-term 1b): what one frame of the
// screen turns into for mygo's painter.
//
// Everything here is platform-neutral and testable on the desktop; the js
// widget (termweb_js.go) only calls it. The screen itself is never kept across
// frames: vtscreen.Lines() is the screen's own slice and the next Feed/Resize
// invalidates it, so a view copies the cells it is about to draw.

import (
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/vtscreen"
)

// termFontStack is the browser's monospaced family: the desktop's JetBrains Mono
// is not sent to the page yet, so the browser's own monospace is used.
const termFontStack = "ui-monospace, Menlo, Consolas, monospace"

// termPalette is the 16 colours a ColorIndexed cell resolves against, from the
// same terminal.Theme the desktop draws with (terminalThemes()).
func termPalette(th *TermTheme) *vtscreen.Palette16 {
	if th == nil {
		return nil // vtscreen falls back to the xterm defaults
	}
	var p vtscreen.Palette16
	for i, c := range th.Palette {
		p[i] = [3]uint8{c.R, c.G, c.B}
	}
	return &p
}

// termDefaultColors is a theme's foreground and background as RGB triples (the
// defaults a ColorDefault cell resolves to).
func termDefaultColors(th *TermTheme) (fg, bg [3]uint8) {
	fg, bg = [3]uint8{220, 220, 220}, [3]uint8{20, 20, 20}
	if th == nil {
		return fg, bg
	}
	fg = [3]uint8{th.Foreground.R, th.Foreground.G, th.Foreground.B}
	bg = [3]uint8{th.Background.R, th.Background.G, th.Background.B}
	return fg, bg
}

// termSpan maps one cell's style onto a ui.Span: colours resolved (inverse
// swaps foreground and background, hidden paints the background and no glyph),
// attributes carried over.
func termSpan(c vtscreen.Cell, pal *vtscreen.Palette16, defFG, defBG [3]uint8) ui.Span {
	st := c.Style
	fr, fg, fb := st.FG.Resolve(pal, defFG)
	br, bg, bb := st.BG.Resolve(pal, defBG)
	fgRGB := [3]uint8{fr, fg, fb}
	bgRGB := [3]uint8{br, bg, bb}
	if st.Inverse() {
		fgRGB, bgRGB = bgRGB, fgRGB
	}
	sp := ui.Span{
		Font:          termFontStack,
		Color:         ui.RGB(fgRGB[0], fgRGB[1], fgRGB[2]),
		Background:    ui.RGB(bgRGB[0], bgRGB[1], bgRGB[2]),
		Italic:        st.Italic(),
		Underline:     st.Underline(),
		Strikethrough: st.Strikethrough(),
	}
	if st.Bold() {
		sp.Weight = 700
	} else {
		sp.Weight = 400
	}
	if st.Hidden() {
		// Nothing is drawn: the glyph becomes a space in the background colour.
		sp.Color = sp.Background
	}
	if st.Dim() {
		// Dim the glyph towards the background a little.
		sp.Color = mixColor(fgRGB, bgRGB, 0.6)
	}
	return sp
}

// mixColor blends a towards b by t (0 = a, 1 = b).
func mixColor(a, b [3]uint8, t float32) ui.Color {
	ch := func(x, y uint8) uint8 { return uint8(float32(x)*(1-t) + float32(y)*t) }
	return ui.RGB(ch(a[0], b[0]), ch(a[1], b[1]), ch(a[2], b[2]))
}

// termVisibleRows copies the rows a view of `rows` lines shows with `scroll`
// lines scrolled back (0 = the live screen). Each returned Line carries its own
// cells copy, whatever the screen holds.
//
// The copy is deliberate: vtscreen's Lines() is the screen's own slice, and the
// next Feed invalidates it — a view paints outside the screen's lock from here.
func termVisibleRows(scr *vtscreen.Screen, rows, scroll int) []vtscreen.Line {
	cols, srows := scr.Size()
	if cols <= 0 || rows <= 0 {
		return nil
	}
	lines := scr.Lines()
	top := len(lines) - srows // the screen starts here; above it is scrollback
	start := top - scroll
	if start < 0 {
		start = 0
	}
	if max := len(lines) - rows; start > max {
		start = max
	}
	if start < 0 {
		start = 0
	}
	out := make([]vtscreen.Line, 0, rows)
	for i := start; i < start+rows; i++ {
		ln := vtscreen.Line{Cells: make([]vtscreen.Cell, cols)}
		if i >= 0 && i < len(lines) {
			copy(ln.Cells, lines[i].Cells)
			ln.Wrapped = lines[i].Wrapped
		}
		out = append(out, ln)
	}
	return out
}
