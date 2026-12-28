package gui

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
)

// The candidate panel floats over the terminal, next to the input row the
// user is typing on. It replaces the strip that sat under the terminal at the
// very bottom of the window, which read as a status line and was easy to miss
// (plan §2.4: an overlay at the cursor instead of a strip at the window's
// edge).
//
// The panel is placed from the terminal element's bounds (the previous
// frame, in window DIPs), the terminal widget's padding and the cursor cell
// completer.Anchor reports: the candidate cell grid is derived from those, so
// the panel follows the cursor as the user types, moves about the line and
// scrolls the screen.
//
// The completion layer takes none of the shell's own keys: Tab, ↑↓, Esc,
// Enter and printable keys go to the shell untouched (bash/zsh's own
// completion and history are the shell's). A candidate is accepted by
// Ctrl+1…8 — the panel numbers its rows for it — or by clicking the row.
// The rows are not focusable and the panel itself takes no pointer, so
// nothing in it can hold the keyboard: a click on a row accepts and asks for
// the terminal's keyboard back (a.askTerminalFocus), and the keyboard never
// moves into the panel.
const (
	// terminalPadX/terminalPadY mirror the padding attachTerminal gives the
	// terminal widget (terminal.Padding{X: 10, Y: 8}): the screen's character
	// grid starts that far inside the element's box.
	terminalPadX float32 = 10
	terminalPadY float32 = 8

	// completerLabelMaxRunes bounds one candidate's label in the panel: a long
	// command line must not stretch the panel past the window. Only the label
	// is cut — accepting still inserts the whole candidate.
	completerLabelMaxRunes = 48

	// The panel's own measures, all in window DIPs. They are fixed numbers so
	// the height the placement works with is exactly the height the panel is
	// built at (Width/Height are set from them).
	completerPanelPadX   float32 = 10
	completerPanelPadY   float32 = 8
	completerPanelRowPad float32 = 6  // inner left/right padding of one row
	completerPanelNumW   float32 = 18 // the 1…8 column, as wide as Ctrl+1…8
	completerPanelHeadH  float32 = 20
	completerPanelSepH   float32 = 1 // the rule under the hint line
	completerPanelRowH   float32 = 20
	completerPanelBorder float32 = 1
	completerPanelMinW   float32 = 200
	completerPanelMaxW   float32 = 560
	completerPanelGap    float32 = 4 // between the input row and the panel
	completerPanelMargin float32 = 4 // keep the panel off the terminal / window edge

	// completerPanelMaxRows is the most candidates the panel shows: Ctrl+1…8
	// reaches eight, and Suggest offers no more than eight anyway
	// (maxCandidates in internal/completer/suggest.go); a guard, not a scroll.
	completerPanelMaxRows = 8
)

// panelPlace is where the candidate panel goes: its top-left corner in window
// DIPs, and whether it was flipped above the input row.
type panelPlace struct {
	X, Y    float32
	Flipped bool
}

// placeCompleterPanel places a panelW×panelH panel next to the cursor cell a
// reports in the terminal whose box is term (window DIPs), inside a window
// winW×winH DIPs.
//
// The cell grid is what the terminal draws:
//
//	cellW = (term.W - 2*terminalPadX) / a.Cols
//	cellH = (term.H - 2*terminalPadY) / a.Rows
//	x     = term.X + terminalPadX + a.Col*cellW
//	y     = term.Y + terminalPadY + (a.Row+1)*cellH + gap   (under the input row)
//
// If the panel does not fit under the input row (past the terminal's bottom or
// the window's) it flips above it:
//
//	y = term.Y + terminalPadY + a.Row*cellH - panelH - gap
//
// If it fits on neither side (a short terminal) it is kept inside the
// terminal's box. Horizontally it starts at the cursor cell and is clamped
// first inside the terminal, then inside the window.
//
// With no usable cursor cell (a.OK false, or a grid of no size) it degrades to
// the terminal's lower left corner — inside the terminal, not the window's
// bottom edge.
func placeCompleterPanel(term ui.Rect, winW, winH float32, a completer.Anchor, panelW, panelH float32) panelPlace {
	clamp := func(v, lo, hi float32) float32 {
		if hi < lo {
			hi = lo
		}
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	// keepX keeps the panel inside the terminal's box, then inside the window.
	keepX := func(x float32, r ui.Rect) float32 {
		x = clamp(x, r.X+completerPanelMargin, r.X+r.W-panelW-completerPanelMargin)
		if winW > 0 {
			x = clamp(x, completerPanelMargin, winW-panelW-completerPanelMargin)
		}
		return x
	}
	keepY := func(y float32, r ui.Rect) float32 {
		y = clamp(y, r.Y+completerPanelMargin, r.Y+r.H-panelH-completerPanelMargin)
		if winH > 0 {
			y = clamp(y, completerPanelMargin, winH-panelH-completerPanelMargin)
		}
		return y
	}

	// A frame that has no bounds for the terminal yet (its first frame) falls
	// back to the window, so the panel still lands somewhere sensible.
	if term.W <= 0 || term.H <= 0 {
		term = ui.Rect{X: 0, Y: 0, W: winW, H: winH}
	}

	innerW := term.W - 2*terminalPadX
	innerH := term.H - 2*terminalPadY
	if !a.OK || a.Cols <= 0 || a.Rows <= 0 || innerW <= 0 || innerH <= 0 {
		// The cursor's cell is unknown: sit inside the terminal's lower left
		// corner rather than at the window's bottom edge.
		return panelPlace{
			X: keepX(term.X+completerPanelMargin, term),
			Y: keepY(term.Y+term.H-panelH-completerPanelMargin, term),
		}
	}

	cellW := innerW / float32(a.Cols)
	cellH := innerH / float32(a.Rows)
	x := keepX(term.X+terminalPadX+float32(a.Col)*cellW, term)

	rowTop := term.Y + terminalPadY + float32(a.Row)*cellH
	rowBottom := rowTop + cellH
	// What the panel must stay above: the terminal's bottom, or the window's
	// when the terminal runs past it (never the case today, but cheap).
	bottomLimit := term.Y + term.H - completerPanelMargin
	if winH > 0 && winH-completerPanelMargin < bottomLimit {
		bottomLimit = winH - completerPanelMargin
	}

	y := rowBottom + completerPanelGap
	flipped := false
	if y+panelH > bottomLimit {
		// No room under the input row: flip above it.
		y = rowTop - panelH - completerPanelGap
		flipped = true
	}
	// Neither side has room (a short terminal): keep it inside the terminal
	// rather than half off it.
	y = keepY(y, term)
	return panelPlace{X: x, Y: y, Flipped: flipped}
}

// completerPanelHeight is the height the panel is built at for n candidate
// rows: border, padding, the hint line, its rule and the rows.
func completerPanelHeight(n int) float32 {
	return 2*completerPanelBorder + 2*completerPanelPadY + completerPanelHeadH + completerPanelSepH + float32(n)*completerPanelRowH
}

// approxTextW estimates how wide s is at size: a CJK glyph takes the font
// size, a Latin one a little over half of it. Only the panel's width comes
// from it; each line is SingleLine and ellipsizes if the estimate was short.
func approxTextW(s string, size float32) float32 {
	var w float32
	for _, r := range s {
		if r > 0x2E80 {
			w += size
		} else {
			w += size * 0.6
		}
	}
	return w
}

// completerPanelWidth is the panel's width: the widest line it holds, clamped
// to a readable range and to the window.
func completerPanelWidth(labels []string, winW float32) float32 {
	w := approxTextW(tr("补全"), fontMicro) + gapSmall + approxTextW(tr("Ctrl+1…8 或点击接受 · Tab 归 shell"), fontMicro)
	for _, l := range labels {
		if v := approxTextW(l, fontSmall) + completerPanelNumW; v > w {
			w = v
		}
	}
	w += 2*completerPanelBorder + 2*completerPanelPadX + 2*completerPanelRowPad
	if w < completerPanelMinW {
		w = completerPanelMinW
	}
	if w > completerPanelMaxW {
		w = completerPanelMaxW
	}
	if winW > 0 && w > winW-2*completerPanelMargin {
		w = winW - 2*completerPanelMargin
	}
	return w
}

// completerOverlay draws the candidate panel over the terminal of the tab in
// front, next to the input row. el is the terminal element just built: its
// Bounds() is the previous frame's box in window DIPs. Nothing is drawn while
// there is nothing to offer — no empty overlay is left behind.
func (a *App) completerOverlay(c *ui.Context, t *ui.Theme, tb *terminalTab, el ui.Element) {
	if tb.completer == nil || a.activeTerminal() != tb {
		// Only the terminal holding the keyboard shows candidates: in a split
		// every pane is built, and a pane nobody types in has no input row.
		return
	}
	cands := tb.completer.Suggest()
	if len(cands) == 0 {
		return
	}
	if len(cands) > completerPanelMaxRows {
		cands = cands[:completerPanelMaxRows]
	}
	labels := make([]string, len(cands))
	for i, cd := range cands {
		labels[i] = truncateRunes(cd.Text, completerLabelMaxRunes)
	}

	anchor := tb.completer.Anchor()
	if anchor.Cols <= 0 || anchor.Rows <= 0 {
		// A screen with no size yet still has a grid the terminal knows.
		if tb.term != nil {
			anchor.Cols, anchor.Rows = tb.term.Size()
		}
	}
	winW, winH := c.Size()
	panelW := completerPanelWidth(labels, winW)
	panelH := completerPanelHeight(len(labels))
	at := placeCompleterPanel(el.Bounds(), winW, winH, anchor, panelW, panelH)

	ui.Overlay(c, func() {
		// The panel box takes no pointer: only its candidate rows do, so a
		// click in the padding or on the hint reaches the terminal under it.
		panel := ui.Column(c.Key("completer:panel")).Absolute().Left(at.X).Top(at.Y).
			Width(panelW).Height(panelH).
			Background(t.Surface).Border(completerPanelBorder, t.Accent).
			Radius(radiusTab).Padding(completerPanelPadY, completerPanelPadX).
			Clip().PassThrough().Label("completer:panel")
		panel.Children(func() {
			// The hint line: what this is, and how a candidate is accepted. It
			// ignores input whole (the flag is inherited by the texts inside it),
			// so a click on it reaches the terminal under the panel.
			ui.Row(c).Height(completerPanelHeadH).FillWidth().Gap(gapSmall).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
				ui.Text(c, tr("补全")).FontSize(fontMicro).TextColor(t.Accent).SingleLine()
				ui.Spacer(c)
				ui.Text(c, tr("Ctrl+1…8 或点击接受 · Tab 归 shell")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
			ui.Box(c).Height(completerPanelSepH).FillWidth().Background(t.Border).IgnoreInput(true)
			for i, label := range labels {
				// One row per candidate, numbered as Ctrl+1…8 accepts them. A
				// row is a click target and nothing else: it is not focusable,
				// so a click on it cannot move the keyboard into the panel.
				row := ui.Row(c).Height(completerPanelRowH).FillWidth().AlignItems(ui.Center).
					Padding(0, completerPanelRowPad).Cursor(ui.CursorPointer)
				row.Children(func() {
					ui.Text(c, strconv.Itoa(i+1)).Width(completerPanelNumW).
						FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
					ui.Text(c, label).FontSize(fontSmall).TextColor(t.Text).SingleLine()
				})
				if row.Clicked() {
					// i is the candidate's index in Suggest(), which is what the
					// labels were cut from.
					if tb.completer.Accept(i) {
						// The click was the panel's, not the terminal's: hand the
						// keyboard back to the terminal (issue #20).
						a.askTerminalFocus()
					}
				}
			}
		})
	})
}
