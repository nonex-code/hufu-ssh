package completer

import "strings"

// Anchor 是用户输入光标在可见屏幕上的位置，0 基格子坐标。
type Anchor struct {
	Row, Col   int  // 光标所在格（0 基），相对可见屏幕
	Cols, Rows int  // 屏幕格数（来自 Screen.Size()）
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
// One thing the text does not show is where the visible screen begins after
// the user wiped it (Ctrl-L, `clear`): Text() keeps the scrollback and the
// rows the screen drew from its top, with nothing marking the seam. A chunk
// that wipes the screen therefore leaves a mark of the text as it was
// (markClearedLocked, called from ObserveBytes before the widget draws the
// chunk), and the lines the text still shares with that moment are the
// scrollback above the screen's content (clearMark.clearedAt).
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
	if c.closed || c.cfg.Screen == nil {
		return a
	}
	cols, rows := c.cfg.Screen.Size()
	if cols <= 0 || rows <= 0 {
		return a
	}
	// The grid is filled in even when there is no cursor to point at: a caller
	// that falls back to a strip of its own still knows how wide the screen is.
	a.Cols, a.Rows = cols, rows
	if c.obs.alt {
		return a
	}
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
	// One read of the screen text, and only the tail of it is kept (the
	// widget copies its scrollback out on every Text() call, so what this
	// saves is the walking, as in screenTextLocked).
	text := c.cfg.Screen.Text()
	lines := strings.Split(tailLinesOf(text, tailLines), "\n")
	if skip, ok := c.clearedSkip(lines, text, cols, rows); ok {
		lines = lines[skip:]
	}
	total := screenRowsOf(lines, cols, rows)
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

// clearedSkip is how many lines at the front of the screen text the visible
// screen no longer shows, because it was wiped and drew its content again
// from the top: the lines still shared with the text as it stood before that
// clear (see clearMark). It answers false when no clear stands inside the
// text, including for a clear older than the tail (a whole screenful has been
// drawn since, which the row cap answers anyway).
func (c *Completer) clearedSkip(lines []string, text string, cols, rows int) (int, bool) {
	m := c.clearMark
	if m == nil || m.cols != cols || m.rows != rows {
		// A mark taken at another size is meaningless: a resize re-wraps the
		// text, so its lines no longer line up.
		return 0, false
	}
	total := textLines(text)
	nowStart := total - len(lines)
	at, ok := m.clearedAt(lines, nowStart, total)
	if !ok {
		return 0, false
	}
	skip := at - nowStart
	if skip < 0 {
		skip = 0
	}
	if skip >= len(lines) {
		skip = len(lines) - 1
	}
	return skip, skip > 0
}

// clearMark is the screen text as it stood before a chunk of output wiped the
// visible screen.
type clearMark struct {
	lines []string // the tail of the text before the chunk
	total int      // how many lines the whole text had then
	cols  int
	rows  int
}

// clearedAt is the index, in the text as it stands now, of the first line the
// screen drew after the clear: every line before it is scrollback the clear
// did not touch, and that the visible screen no longer shows.
//
// A clear leaves the text as it was followed by the new rows, so the shared
// prefix of the two texts is exactly that seam. Only the part both tails cover
// is compared — the lines above it are scrollback the clear cannot change —
// and it answers false when nothing stands there to compare. A new row that
// happens to repeat a line the wiped screen showed makes the prefix run past
// the seam, and the row then comes out higher than the cursor: a bar drawn a
// little high, never a line the user did not type.
func (m *clearMark) clearedAt(lines []string, nowStart, total int) (int, bool) {
	markStart := m.total - len(m.lines)
	from := markStart
	if nowStart > from {
		from = nowStart
	}
	to := m.total
	if total < to {
		to = total
	}
	if from >= to {
		// The two tails do not overlap: the clear stands above them (more
		// than a tail's worth of lines has been drawn since), or the text no
		// longer matches what was marked.
		return 0, false
	}
	i := from
	for ; i < to; i++ {
		if m.lines[i-markStart] != lines[i-nowStart] {
			break
		}
	}
	if i >= total {
		// Nothing drawn since the clear: the mark says nothing yet.
		return 0, false
	}
	return i, true
}

// markClearedLocked samples the screen text before a chunk that wipes the
// visible screen reaches the widget. gui's read path hands the bytes to
// ObserveBytes before the widget draws them, so this is the text just before
// the clear — which is what the seam is found by.
func (c *Completer) markClearedLocked() {
	if c.cfg.Screen == nil {
		return
	}
	cols, rows := c.cfg.Screen.Size()
	if cols <= 0 || rows <= 0 {
		c.clearMark = nil
		return
	}
	text := c.cfg.Screen.Text()
	c.clearMark = &clearMark{
		lines: strings.Split(tailLinesOf(text, tailLines), "\n"),
		total: textLines(text),
		cols:  cols,
		rows:  rows,
	}
}

// clearEffect is what one chunk of output does to the rows the screen keeps.
type clearEffect int

const (
	clearNone clearEffect = iota
	// clearDisplay wipes the visible screen and leaves the scrollback
	// standing (CSI 2 J): the screen then draws its content again from the
	// top while Text() still carries the scrollback above it.
	clearDisplay
	// clearAll wipes the scrollback too (CSI 3 J), or resets the terminal
	// (ESC c): nothing above the screen stands.
	clearAll
)

// clearEffectOf reads one chunk for the sequences that wipe rows, in order,
// as the widget reads them: CSI Ps J with Ps 2 or 3, and ESC c. A sequence
// split across two chunks is not seen — the visible screen is then counted as
// if nothing had been wiped, which is what it was before this existed.
func clearEffectOf(p []byte) clearEffect {
	effect := clearNone
	for i := 0; i < len(p); i++ {
		if p[i] != 0x1b || i+1 >= len(p) {
			continue
		}
		switch p[i+1] {
		case 'c':
			effect = clearAll
			i++
			continue
		case '[':
		default:
			continue
		}
		j := i + 2
		for j < len(p) && (p[j] == ';' || (p[j] >= '0' && p[j] <= '9')) {
			j++
		}
		if j >= len(p) || p[j] != 'J' {
			i = j
			continue
		}
		switch string(p[i+2 : j]) {
		case "2":
			if effect == clearNone {
				effect = clearDisplay
			}
		case "3":
			effect = clearAll
		}
		i = j
	}
	return effect
}

// textLines is how many lines the screen text holds, with the widget's rule
// that a text carries no trailing newline: an empty text is one (empty) line.
func textLines(s string) int {
	if s == "" {
		return 1
	}
	return strings.Count(s, "\n") + 1
}

// screenRowsOf is how many screen rows the lines fill, capped at rows: the
// visible screen shows the last rows rows of the text, so only the tail is
// walked and the scrollback is never measured. One empty line is one row (the
// cursor's row at the top of an empty screen).
//
// It is an estimate in that a logical line's wrap is measured in cells
// (cellWidths) rather than in the widget's own font metrics, and that a
// screen taller than tailLines rows (200) is only measured over that tail —
// for a screen that tall and that full the count stops short and Row comes
// out lower than it is.
func screenRowsOf(lines []string, cols, rows int) int {
	total := 0
	for i := len(lines) - 1; i >= 0 && total < rows; i-- {
		total += lineRows(strings.TrimRight(lines[i], "\r"), cols)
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
	case r >= 0x0300 && r <= 0x036f, // combining diacritics
		r >= 0x200b && r <= 0x200f, // zero width space and marks
		r >= 0xfe00 && r <= 0xfe0f, // variation selectors
		r == 0xfeff:
		return 0
	case r < 0x1100:
		return 1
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
