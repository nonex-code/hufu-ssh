// Package vtscreen is the terminal emulator of the browser front end: it turns
// the raw bytes of a session (internal/wire's session.out) into a grid of cells
// that the window draws itself.
//
// It exists because libghostty-vt — the emulator mygo's terminal plugin loads —
// has no browser build (plugins/terminal/internal/vt/ffi_other.go:8), so the
// desktop's terminal cannot run in a wasm page (docs/web-term.md). This package
// is the standard VT subset an xterm-256color program uses: the cursor, the
// scroll region, the alternate screen, SGR attributes and colours, erasing and
// inserting, the DEC special graphics charset, UTF-8 with wide and combining
// characters, and the part of the OSC and DCS streams that changes what is
// shown.
//
// It imports nothing from mygo, so its tests need no window and the same code
// could run in the daemon one day.
package vtscreen

import (
	"strings"
)

// defaultScrollback is how many lines above the screen a Screen keeps unless
// SetScrollback says otherwise: about the 10 MB of output a mygo terminal keeps.
const defaultScrollback = 2000

// Screen is a terminal: a grid of cells, a cursor, and the scrollback above it.
//
// A Screen is not safe for concurrent use: the window feeds it from the
// session's reader and reads it while drawing, and must keep those to one
// goroutine (or hold a lock of its own).
type Screen struct {
	cols, rows int

	// lines is the scrollback followed by the screen: the screen's first row
	// is lines[top].
	lines []Line
	top   int

	curX, curY int
	style      Style
	wrapNext   bool
	// lastX, lastY is the cell the last character went to: a combining mark
	// that follows it joins that cell.
	lastX, lastY int
	haveLast     bool

	curVisible bool
	curShape   CursorShape

	saved *cursorState
	alt   *altState

	scrollTop, scrollBot int

	modes Modes
	title string
	dir   string

	// The character sets: the DEC special graphics set and ASCII, for G0 and
	// G1; SO selects G1, SI G0.
	g0Graphics, g1Graphics bool
	shiftOut               bool

	tabstops []bool

	maxScrollback int
	reply         func([]byte)

	pending []byte
	p       parser
}

// altState is the main screen while the alternate screen shows.
type altState struct {
	lines []Line
	curX  int
	curY  int
	style Style
}

// cursorState is what DECSC keeps.
type cursorState struct {
	x, y     int
	style    Style
	wrapNext bool
}

// New returns an empty screen of that size. The cursor is at the top left, the
// cursor keys are in normal mode, wrapping is on and the scroll region is the
// whole screen.
func New(cols, rows int) *Screen {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	s := &Screen{
		cols:          cols,
		rows:          rows,
		curVisible:    true,
		maxScrollback: defaultScrollback,
	}
	s.lines = make([]Line, rows)
	for i := range s.lines {
		s.lines[i] = s.blankLine(cols)
	}
	s.scrollBot = rows - 1
	s.modes.Wrap = true
	s.resetTabstops()
	return s
}

func (s *Screen) blankLine(cols int) Line { return Line{Cells: make([]Cell, cols)} }

// blankCell is a cell erased with the background the SGR state names (BCE, as
// xterm erases).
func (s *Screen) blankCell() Cell { return Cell{Style: Style{BG: s.style.BG}} }

func (s *Screen) resetTabstops() {
	s.tabstops = make([]bool, s.cols)
	for i := 8; i < s.cols; i += 8 {
		s.tabstops[i] = true
	}
}

// Feed reads what the program wrote. Bytes may be split anywhere: a sequence
// or a UTF-8 rune may be carried over to the next call.
func (s *Screen) Feed(p []byte) {
	if len(s.pending) > 0 {
		buf := make([]byte, 0, len(s.pending)+len(p))
		buf = append(buf, s.pending...)
		buf = append(buf, p...)
		s.pending = s.pending[:0]
		p = buf
	}
	s.p.feed(s, p)
}

// Size returns the screen's size in cells.
func (s *Screen) Size() (cols, rows int) { return s.cols, s.rows }

// Cursor returns where the cursor is, whether it shows, and its shape.
func (s *Screen) Cursor() Cursor {
	return Cursor{X: s.curX, Y: s.curY, Shape: s.curShape, Visible: s.curVisible}
}

// Modes returns the terminal's modes, the ones a keyboard encoder and a window
// need to know about.
func (s *Screen) Modes() Modes { return s.modes }

// Title returns what the program set as the title (OSC 0, 1 or 2), or "".
func (s *Screen) Title() string { return s.title }

// Dir returns the working directory the program reported (OSC 7), or "".
func (s *Screen) Dir() string { return s.dir }

// Scrollback returns how many lines Lines has above the screen.
func (s *Screen) Scrollback() int { return s.top }

// Lines returns the scrollback and the screen as lines, oldest first: the last
// Size rows of the result are the screen. The lines are the Screen's own and
// are valid until the next Feed, Resize or SetScrollback: the window reads
// them while it draws and does not keep or change them.
func (s *Screen) Lines() []Line { return s.lines }

// SetReply sets where the terminal's answers to the program go: the cursor
// position it reports (CSI 6 n), the device attributes it claims (CSI c). They
// travel the way the program's input does. Without one, answers are dropped.
func (s *Screen) SetReply(w func([]byte)) { s.reply = w }

func (s *Screen) send(b []byte) {
	if s.reply != nil && len(b) > 0 {
		s.reply(b)
	}
}

// SetScrollback sets how many lines above the screen are kept; the oldest go
// first when it shrinks.
func (s *Screen) SetScrollback(n int) {
	if n < 0 {
		n = 0
	}
	s.maxScrollback = n
	s.trimScrollback()
}

// Text returns the text of the screen and its scrollback, with soft-wrapped
// lines joined and trailing spaces trimmed — the same text mygo's terminal
// gives (plugins/terminal/internal/vt/terminal.go:566), so a session read on
// the desktop and in a browser says the same thing.
func (s *Screen) Text() string {
	last := len(s.lines) - 1
	for last >= 0 && s.lineBlank(last) {
		last--
	}
	if last < 0 {
		return ""
	}
	var b strings.Builder
	var logical []byte
	flush := func() {
		b.WriteString(strings.TrimRight(string(logical), " "))
		b.WriteByte('\n')
		logical = logical[:0]
	}
	for i := 0; i <= last; i++ {
		logical = s.lineText(logical, i)
		if i == last || !s.lines[i].Wrapped {
			flush()
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (s *Screen) lineBlank(i int) bool {
	for _, c := range s.lines[i].Cells {
		if c.Rune != 0 && c.Rune != ' ' {
			return false
		}
	}
	return true
}

// lineText appends line i's characters to dst, blanks as spaces.
func (s *Screen) lineText(dst []byte, i int) []byte {
	ln := &s.lines[i]
	for x := 0; x < len(ln.Cells); x++ {
		c := ln.Cells[x]
		switch c.Width {
		case 2:
			dst = append(dst, ln.Text(x)...)
			x++ // the cell after a wide character holds nothing
		case 3:
			// a continuation whose lead is gone: nothing to show
		default:
			if c.Rune == 0 {
				dst = append(dst, ' ')
			} else {
				dst = append(dst, ln.Text(x)...)
			}
		}
	}
	return dst
}

// Resize sets the screen's size. Lines keep their content; a line that grows
// is padded with blanks, one that shrinks is cut. Rows are added at the bottom
// and removed from it. Text is not reflowed (docs/web-term.md, phase 3).
func (s *Screen) Resize(cols, rows int) {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	if cols == s.cols && rows == s.rows {
		return
	}
	oldRows := s.rows
	for i := range s.lines {
		s.lines[i] = resizeLine(s.lines[i], cols)
	}
	if s.alt != nil {
		for i := range s.alt.lines {
			s.alt.lines[i] = resizeLine(s.alt.lines[i], cols)
		}
	}
	switch {
	case rows > oldRows:
		for i := 0; i < rows-oldRows; i++ {
			s.lines = append(s.lines, s.blankLine(cols))
		}
	case rows < oldRows:
		// cut the screen's rows from the bottom; the scrollback stays
		if end := s.top + rows; end < len(s.lines) {
			s.lines = s.lines[:end]
		}
	}
	if s.alt != nil {
		s.alt.lines = resizeAlt(s.alt.lines, cols, rows)
	}
	s.cols, s.rows = cols, rows
	s.scrollTop, s.scrollBot = 0, rows-1
	s.curX = clamp(s.curX, 0, cols-1)
	s.curY = clamp(s.curY, 0, rows-1)
	s.wrapNext = false
	s.haveLast = false
	s.resetTabstops()
}

// resizeAlt fixes the main screen held aside while the alternate screen shows.
func resizeAlt(lines []Line, cols, rows int) []Line {
	for i := range lines {
		lines[i] = resizeLine(lines[i], cols)
	}
	for len(lines) < rows {
		lines = append(lines, Line{Cells: make([]Cell, cols)})
	}
	if len(lines) > rows {
		lines = lines[:rows]
	}
	return lines
}

func resizeLine(ln Line, cols int) Line {
	switch {
	case len(ln.Cells) < cols:
		cells := make([]Cell, cols)
		copy(cells, ln.Cells)
		ln.Cells = cells
	case len(ln.Cells) > cols:
		ln.Cells = ln.Cells[:cols]
	}
	for x := range ln.comb {
		if x >= cols {
			delete(ln.comb, x)
		}
	}
	fixWide(&ln)
	return ln
}

// fixWide blanks the halves of a wide character whose partner is gone, as a
// shift or a cut leaves them. The cell keeps its style, so the background of a
// damaged character does not turn into a hole.
func fixWide(ln *Line) {
	for x := 0; x < len(ln.Cells); x++ {
		switch ln.Cells[x].Width {
		case 2:
			if x+1 >= len(ln.Cells) || ln.Cells[x+1].Width != 3 {
				ln.Cells[x].Rune, ln.Cells[x].Width = 0, 0
			}
		case 3:
			if x == 0 || ln.Cells[x-1].Width != 2 {
				ln.Cells[x].Rune, ln.Cells[x].Width = 0, 0
			}
		}
	}
}

func (s *Screen) clearComb(ln *Line, x int) {
	if ln.comb != nil {
		delete(ln.comb, x)
	}
}

func (s *Screen) clearCombRange(ln *Line, from, to int) {
	if ln.comb == nil {
		return
	}
	for x := from; x < to; x++ {
		delete(ln.comb, x)
	}
}

// writeCell puts a cell at (y, x) on the screen, blanking the other half of a
// wide character it lands on.
func (s *Screen) writeCell(y, x int, c Cell) {
	if y < 0 || y >= s.rows || x < 0 || x >= s.cols {
		return
	}
	ln := &s.lines[s.top+y]
	switch ln.Cells[x].Width {
	case 2:
		if x+1 < s.cols && ln.Cells[x+1].Width == 3 {
			ln.Cells[x+1] = s.blankCell()
		}
	case 3:
		if x > 0 && ln.Cells[x-1].Width == 2 {
			ln.Cells[x-1] = s.blankCell()
		}
	}
	ln.Cells[x] = c
	s.clearComb(ln, x)
}

// put writes one character at the cursor and moves it.
func (s *Screen) put(r rune) {
	r = s.charset(r)
	w := runeWidth(r)
	if w == 0 {
		s.combine(r)
		return
	}
	if w > s.cols {
		return
	}
	if s.wrapNext && s.modes.Wrap {
		// The row is full and the next character came: this is where the line
		// soft-wraps (Text joins the two rows).
		s.lines[s.top+s.curY].Wrapped = true
		s.carriageReturn()
		s.lineFeed()
	}
	s.wrapNext = false
	if !s.modes.Wrap && s.curX+w > s.cols {
		s.curX = s.cols - w
	}
	if w == 2 && s.curX == s.cols-1 {
		// A wide character does not fit in the last column: it is dropped and
		// the cursor wraps first (as xterm does).
		s.eraseCells(s.curY, s.curX, 1)
		if s.modes.Wrap {
			s.lines[s.top+s.curY].Wrapped = true
			s.carriageReturn()
			s.lineFeed()
		} else {
			s.curX = s.cols - 2
		}
	}
	if s.modes.Insert {
		s.insertCells(w)
	}
	s.writeCell(s.curY, s.curX, Cell{Rune: r, Width: uint8(w), Style: s.style})
	if w == 2 {
		s.writeCell(s.curY, s.curX+1, Cell{Width: 3, Style: s.style})
	}
	s.lastX, s.lastY, s.haveLast = s.curX, s.curY, true
	if s.curX+w < s.cols {
		s.curX += w
	} else {
		s.curX = s.cols - 1
		s.wrapNext = s.modes.Wrap
	}
}

// combine attaches a combining mark (a zero-width character) to the cell the
// last character went to.
func (s *Screen) combine(r rune) {
	if !s.haveLast || s.lastY < 0 || s.lastY >= s.rows {
		return
	}
	ln := &s.lines[s.top+s.lastY]
	x := s.lastX
	if x < 0 || x >= s.cols {
		return
	}
	if ln.comb == nil {
		ln.comb = map[int][]rune{}
	}
	ln.comb[x] = append(ln.comb[x], r)
}

func (s *Screen) eraseCells(y, x, n int) {
	if y < 0 || y >= s.rows {
		return
	}
	ln := &s.lines[s.top+y]
	if x < 0 {
		n += x
		x = 0
	}
	if x+n > s.cols {
		n = s.cols - x
	}
	for i := 0; i < n; i++ {
		ln.Cells[x+i] = s.blankCell()
	}
	s.clearCombRange(ln, x, x+n)
}

func (s *Screen) eraseWholeLine(y int) {
	if y < 0 || y >= s.rows {
		return
	}
	ln := &s.lines[s.top+y]
	for i := range ln.Cells {
		ln.Cells[i] = s.blankCell()
	}
	ln.comb = nil
	ln.Wrapped = false
}

func (s *Screen) carriageReturn() {
	s.curX = 0
	s.wrapNext = false
}

// lineFeed moves the cursor down one row, scrolling the scroll region at its
// bottom.
func (s *Screen) lineFeed() {
	s.wrapNext = false
	switch {
	case s.curY == s.scrollBot:
		s.scrollUp(1)
	case s.curY < s.rows-1:
		s.curY++
	}
}

// reverseIndex moves the cursor up one row, scrolling the scroll region down at
// its top (ESC M).
func (s *Screen) reverseIndex() {
	s.wrapNext = false
	switch {
	case s.curY == s.scrollTop:
		s.scrollDown(1)
	case s.curY > 0:
		s.curY--
	}
}

// scrollUp moves the scroll region's lines up by n. Lines that leave a full
// main screen become scrollback.
func (s *Screen) scrollUp(n int) {
	if n < 1 {
		n = 1
	}
	h := s.scrollBot - s.scrollTop + 1
	if n > h {
		n = h
	}
	if s.scrollTop == 0 && s.scrollBot == s.rows-1 && !s.modes.AltScreen {
		for i := 0; i < n; i++ {
			s.lines = append(s.lines, s.blankLine(s.cols))
			s.top++
		}
		s.trimScrollback()
		return
	}
	for i := 0; i < n; i++ {
		for y := s.scrollTop; y < s.scrollBot; y++ {
			s.lines[s.top+y] = s.lines[s.top+y+1]
		}
		s.lines[s.top+s.scrollBot] = s.blankLine(s.cols)
	}
}

// scrollDown moves the scroll region's lines down by n; the ones pushed off the
// bottom are lost.
func (s *Screen) scrollDown(n int) {
	if n < 1 {
		n = 1
	}
	h := s.scrollBot - s.scrollTop + 1
	if n > h {
		n = h
	}
	for i := 0; i < n; i++ {
		for y := s.scrollBot; y > s.scrollTop; y-- {
			s.lines[s.top+y] = s.lines[s.top+y-1]
		}
		s.lines[s.top+s.scrollTop] = s.blankLine(s.cols)
	}
}

func (s *Screen) trimScrollback() {
	if s.modes.AltScreen {
		return
	}
	if extra := s.top - s.maxScrollback; extra > 0 {
		n := copy(s.lines, s.lines[extra:])
		s.lines = s.lines[:n]
		s.top -= extra
	}
}

// insertCells shifts the rest of the line right from the cursor (ICH, and
// insert mode).
func (s *Screen) insertCells(n int) {
	if n < 1 {
		n = 1
	}
	if n > s.cols-s.curX {
		n = s.cols - s.curX
	}
	ln := &s.lines[s.top+s.curY]
	copy(ln.Cells[s.curX+n:], ln.Cells[s.curX:])
	for i := 0; i < n; i++ {
		ln.Cells[s.curX+i] = s.blankCell()
	}
	s.clearCombRange(ln, s.curX, s.curX+n)
	fixWide(ln)
}

// deleteCells shifts the rest of the line left over the cursor (DCH).
func (s *Screen) deleteCells(n int) {
	if n < 1 {
		n = 1
	}
	if n > s.cols-s.curX {
		n = s.cols - s.curX
	}
	ln := &s.lines[s.top+s.curY]
	copy(ln.Cells[s.curX:], ln.Cells[s.curX+n:])
	for i := 0; i < n; i++ {
		ln.Cells[s.cols-n+i] = s.blankCell()
	}
	s.clearCombRange(ln, s.curX, s.cols)
	fixWide(ln)
}

// insertLines opens n blank lines at the cursor, inside the scroll region (IL).
func (s *Screen) insertLines(n int) {
	if s.curY < s.scrollTop || s.curY > s.scrollBot {
		return
	}
	if n < 1 {
		n = 1
	}
	if n > s.scrollBot-s.curY+1 {
		n = s.scrollBot - s.curY + 1
	}
	for y := s.scrollBot; y >= s.curY+n; y-- {
		s.lines[s.top+y] = s.lines[s.top+y-n]
	}
	for i := 0; i < n; i++ {
		s.lines[s.top+s.curY+i] = s.blankLine(s.cols)
	}
	s.curX, s.wrapNext = 0, false
}

// deleteLines removes n lines at the cursor and closes the gap (DL).
func (s *Screen) deleteLines(n int) {
	if s.curY < s.scrollTop || s.curY > s.scrollBot {
		return
	}
	if n < 1 {
		n = 1
	}
	if n > s.scrollBot-s.curY+1 {
		n = s.scrollBot - s.curY + 1
	}
	for y := s.curY; y+n <= s.scrollBot; y++ {
		s.lines[s.top+y] = s.lines[s.top+y+n]
	}
	for y := s.scrollBot - n + 1; y <= s.scrollBot; y++ {
		s.lines[s.top+y] = s.blankLine(s.cols)
	}
	s.curX, s.wrapNext = 0, false
}

// eraseDisplay is ED: 0 cursor to the end, 1 the start to the cursor, 2 the
// whole screen, 3 the scrollback.
func (s *Screen) eraseDisplay(mode int) {
	switch mode {
	case 0:
		s.eraseCells(s.curY, s.curX, s.cols-s.curX)
		for y := s.curY + 1; y < s.rows; y++ {
			s.eraseWholeLine(y)
		}
	case 1:
		for y := 0; y < s.curY; y++ {
			s.eraseWholeLine(y)
		}
		s.eraseCells(s.curY, 0, s.curX+1)
	case 2:
		for y := 0; y < s.rows; y++ {
			s.eraseWholeLine(y)
		}
	case 3:
		s.lines = s.lines[s.top:]
		s.top = 0
		s.haveLast = false
	}
}

// eraseLine is EL: 0 cursor to the end of the line, 1 the start to the cursor,
// 2 the whole line.
func (s *Screen) eraseLine(mode int) {
	switch mode {
	case 0:
		s.eraseCells(s.curY, s.curX, s.cols-s.curX)
	case 1:
		s.eraseCells(s.curY, 0, s.curX+1)
	case 2:
		s.eraseWholeLine(s.curY)
	}
}

// setCursor moves the cursor, clamped to the screen.
func (s *Screen) setCursor(x, y int) {
	s.curX = clamp(x, 0, s.cols-1)
	s.curY = clamp(y, 0, s.rows-1)
	s.wrapNext = false
}

// setScrollRegion is DECSTBM: the top and bottom rows of the scroll region,
// both included, in cells counted from 1. An empty or invalid region is the
// whole screen.
func (s *Screen) setScrollRegion(top, bottom int) {
	top--
	bottom--
	if top < 0 {
		top = 0
	}
	if bottom < 0 || bottom >= s.rows {
		bottom = s.rows - 1
	}
	if bottom-top < 1 {
		top, bottom = 0, s.rows-1
	}
	s.scrollTop, s.scrollBot = top, bottom
	s.setCursor(0, 0)
}

func (s *Screen) saveCursor() {
	saved := cursorState{x: s.curX, y: s.curY, style: s.style, wrapNext: s.wrapNext}
	s.saved = &saved
}

func (s *Screen) restoreCursor() {
	if s.saved == nil {
		s.setCursor(0, 0)
		s.style = Style{}
		return
	}
	s.curX = clamp(s.saved.x, 0, s.cols-1)
	s.curY = clamp(s.saved.y, 0, s.rows-1)
	s.style = s.saved.style
	s.wrapNext = false
}

// enterAlt shows the alternate screen, keeping the main screen aside.
func (s *Screen) enterAlt(saveCursor bool) {
	if s.modes.AltScreen {
		return
	}
	if saveCursor {
		s.saveCursor()
	}
	main := make([]Line, s.rows)
	copy(main, s.lines[s.top:s.top+s.rows])
	s.alt = &altState{lines: main, curX: s.curX, curY: s.curY, style: s.style}
	screen := make([]Line, s.rows)
	for i := range screen {
		screen[i] = s.blankLine(s.cols)
	}
	s.lines = append(s.lines[:s.top:s.top], screen...)
	s.modes.AltScreen = true
	s.scrollTop, s.scrollBot = 0, s.rows-1
	s.curX, s.curY = 0, 0
	s.wrapNext = false
	s.haveLast = false
}

// leaveAlt goes back to the main screen, restoring the cursor when asked
// (mode 1049 restores it; 47 and 1047 leave it where it is).
func (s *Screen) leaveAlt(restore bool) {
	if !s.modes.AltScreen || s.alt == nil {
		return
	}
	alt := s.alt
	s.lines = append(s.lines[:s.top:s.top], alt.lines...)
	s.alt = nil
	s.modes.AltScreen = false
	s.scrollTop, s.scrollBot = 0, s.rows-1
	if restore {
		s.curX = clamp(alt.curX, 0, s.cols-1)
		s.curY = clamp(alt.curY, 0, s.rows-1)
		s.style = alt.style
	}
	s.wrapNext = false
	s.haveLast = false
}

func (s *Screen) reset() {
	// RIS: everything back to how a new screen starts, keeping the size and
	// the scrollback.
	s.saved, s.alt = nil, nil
	s.modes = Modes{Wrap: true}
	s.style = Style{}
	s.title, s.dir = "", ""
	s.curVisible = true
	s.curShape = CursorBlock
	s.scrollTop, s.scrollBot = 0, s.rows-1
	main := make([]Line, s.rows)
	for i := range main {
		main[i] = s.blankLine(s.cols)
	}
	s.lines = append(s.lines[:s.top:s.top], main...)
	s.curX, s.curY = 0, 0
	s.wrapNext, s.haveLast = false, false
	s.resetTabstops()
}

func (s *Screen) tab() {
	x := s.curX + 1
	for x < s.cols && !s.tabstops[x] {
		x++
	}
	s.curX = clamp(x, 0, s.cols-1)
	s.wrapNext = false
}

func (s *Screen) backTab(n int) {
	if n < 1 {
		n = 1
	}
	for n > 0 {
		x := s.curX - 1
		for x > 0 && !s.tabstops[x] {
			x--
		}
		s.curX = clamp(x, 0, s.cols-1)
		n--
	}
	s.wrapNext = false
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
