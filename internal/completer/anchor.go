package completer

import "strings"

// Anchor 是用户输入光标在可见屏幕上的位置，0 基格子坐标。
type Anchor struct {
	Row, Col   int // 光标所在格（0 基），相对可见屏幕
	Cols, Rows int // 屏幕格数（来自 Screen.Size()）
	OK         bool // 位置未知时为 false
}

// Anchor reports where the user's input cursor stands on the visible screen,
// in 0-based cells, so the window can draw the candidate bar next to it
// instead of at the bottom of the pane.
//
// The terminal widget exports no cursor position (only Text, Size, Snapshot,
// Feed, Send), so the cursor is worked out from the screen text. What the
// widget's Text() really returns, measured on a live widget in anchor_test.go:
//
//   - the screen plus its scrollback, with soft-wrapped lines unwrapped: one
//     logical line may be longer than the screen is wide;
//   - each row's trailing spaces trimmed, and no trailing blank rows and no
//     trailing newline: a screen whose only content is the prompt reads as
//     "user@host:~$" (trailing space gone), and an empty screen as "";
//   - a blank row in the middle is an ordinary empty logical line ("a\n\nb").
//
// So the rows the text fills are counted from its tail (screenRowsOf) and the
// cursor is taken to be on the last of them — the shell draws its input line
// last — and at the end of that line (prompt + the tracked draft).
//
// OK is false when there is nothing to anchor on: no Screen, a non-positive
// size, an alternate screen (a full-screen program owns the grid), or a draft
// that neither the tracker nor the screen can give.
func (c *Completer) Anchor() Anchor {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.anchorLocked()
}

func (c *Completer) anchorLocked() Anchor {
	var a Anchor
	if c.closed || c.cfg.Screen == nil || c.obs.alt {
		return a
	}
	cols, rows := c.cfg.Screen.Size()
	if cols <= 0 || rows <= 0 {
		return a
	}
	a.Cols, a.Rows = cols, rows
	// The draft: the shadow tracker's line, or — for a line the tracker lost
	// (arrows, Home/End, Tab, Ctrl-A/E/K/R) — the draft read off the screen,
	// the same one refreshLocked computed the candidates for.
	line, ok := c.line.Line()
	if !ok {
		line, ok = c.screenDraftLocked()
		if !ok {
			return a
		}
	}
	text := c.screenTextLocked()
	total := screenRowsOf(text, cols, rows)
	if total <= 0 {
		return a
	}
	a.Row = total - 1
	cells := promptCells(c.prompt, line, text) + cellWidths(line)
	a.Col = cells % cols
	if cells > 0 && a.Col == 0 {
		// The line fills its row exactly: a terminal leaves the cursor on the
		// last cell of that row (pending wrap) until the next character is
		// printed, so the cursor is at cols-1 and not at the start of the row
		// below.
		a.Col = cols - 1
	}
	a.OK = true
	return a
}

// screenRowsOf is how many screen rows the screen text fills, capped at rows:
// the visible screen shows the last rows rows of the text, so only the tail is
// walked and the scrollback is never measured. An empty text is one row (the
// cursor's row at the top of an empty screen).
//
// It is an estimate in two ways: a logical line's wrap is measured in cells
// (cellWidths) rather than in the widget's own font metrics, and a screen
// taller than tailLines rows (200) is only measured over that tail — for a
// screen that tall and that full the count stops short and Row comes out
// lower than it is.
func screenRowsOf(text string, cols, rows int) int {
	if text == "" {
		return 1
	}
	total := 0
	for i := len(text); i > 0 && total < rows; {
		j := strings.LastIndexByte(text[:i], '\n')
		line := strings.TrimRight(text[j+1:i], "\r")
		i = j
		total += lineRows(line, cols)
	}
	if total > rows {
		total = rows
	}
	return total
}

// lineRows is how many screen rows one logical line occupies: an empty line
// holds one, a longer one wraps every cols cells (cols > 0).
func lineRows(line string, cols int) int {
	w := cellWidths(line)
	if w <= 0 {
		return 1
	}
	return (w + cols - 1) / cols
}

// promptCells is the width in cells of the prompt as the screen drew it.
//
// The widget trims a row's trailing spaces, so a prompt that ends in one
// ("user@host:~$ ") is learned as "user@host:~$" and comes out one cell short
// — one cell to the left of where the cursor really is. The row the draft
// stands on has that space in its middle, so when that row reads as exactly
// the remembered prompt followed by the draft, its drawn width says how much
// room the prompt really took. Only a row that ends in the draft is used, so a
// screen that lags behind the typing (the echo has not come back yet) falls
// back to the remembered prompt rather than to a stale row.
func promptCells(prompt, line, text string) int {
	cells := cellWidths(prompt)
	row, _, ok := lastScreenRow(text)
	if !ok {
		return cells
	}
	rest, ok := promptRemainder(row, prompt)
	if !ok || strings.TrimRight(line, " ") != rest {
		return cells
	}
	if drawn := cellWidths(row) - cellWidths(rest); drawn > cells {
		cells = drawn
	}
	return cells
}

// cellWidths is the width in cells of s on a terminal: a full-width (CJK)
// character takes two, the rest one. It is an estimate — combining marks are
// counted as zero and emoji sequences as the sum of their runes — matching
// what a terminal's own wcwidth gives for the text a command line holds.
func cellWidths(s string) int {
	n := 0
	for _, r := range s {
		n += cellWidth(r)
	}
	return n
}

// cellWidth is how many cells one rune takes (see cellWidths).
func cellWidth(r rune) int {
	switch {
	case r < 0x20 || r == 0x7f:
		return 0
	case r < 0x1100:
		return 1
	case r >= 0x0300 && r <= 0x036f, // combining diacritics
		r >= 0x200b && r <= 0x200f, // zero width space and marks
		r >= 0xfe00 && r <= 0xfe0f, // variation selectors
		r == 0xfeff:
		return 0
	case r >= 0x1100 && r <= 0x115f, // Hangul Jamo
		r >= 0x2e80 && r <= 0x303e, // CJK radicals, punctuation
		r >= 0x3041 && r <= 0x33ff, // kana, CJK compatibility
		r >= 0x3400 && r <= 0x4dbf, // CJK extension A
		r >= 0x4e00 && r <= 0x9fff, // CJK unified ideographs
		r >= 0xa000 && r <= 0xa4cf, // Yi
		r >= 0xa960 && r <= 0xa97f, // Hangul Jamo extended A
		r >= 0xac00 && r <= 0xd7a3, // Hangul syllables
		r >= 0xf900 && r <= 0xfaff, // CJK compatibility ideographs
		r >= 0xfe10 && r <= 0xfe19, // vertical forms
		r >= 0xfe30 && r <= 0xfe6f, // CJK compatibility forms
		r >= 0xff00 && r <= 0xff60, // full-width forms
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f, // emoji
		r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x20000 && r <= 0x3fffd: // CJK extensions B and later
		return 2
	}
	return 1
}
