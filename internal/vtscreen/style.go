package vtscreen

// The attributes of a cell's text: the SGR parameters that change how the
// glyph is drawn, as a bitmap.
const (
	AttrBold uint16 = 1 << iota
	AttrDim
	AttrItalic
	AttrUnderline
	AttrBlink
	AttrInverse
	AttrHidden
	AttrStrike
)

// Style is how a cell is drawn.
type Style struct {
	FG, BG Color
	Attr   uint16
}

// The attributes, one accessor each: the window drawing the grid asks these
// rather than testing bits.
func (s Style) Bold() bool          { return s.Attr&AttrBold != 0 }
func (s Style) Dim() bool           { return s.Attr&AttrDim != 0 }
func (s Style) Italic() bool        { return s.Attr&AttrItalic != 0 }
func (s Style) Underline() bool     { return s.Attr&AttrUnderline != 0 }
func (s Style) Blink() bool         { return s.Attr&AttrBlink != 0 }
func (s Style) Inverse() bool       { return s.Attr&AttrInverse != 0 }
func (s Style) Hidden() bool        { return s.Attr&AttrHidden != 0 }
func (s Style) Strikethrough() bool { return s.Attr&AttrStrike != 0 }

// Cell is one cell of the grid.
type Cell struct {
	// Rune is the character in the cell; 0 for a cell that was never written
	// or that is the second half of a wide character (see Width).
	Rune rune
	// Width is 1 for a normal cell, 2 for a wide character, 3 for the cell
	// after it (which holds nothing: skip it when drawing), and 0 for a blank
	// cell.
	Width uint8
	Style Style
}

// Line is one line of the grid.
type Line struct {
	// Cells is the line, one per column; its length is the screen's width.
	Cells []Cell
	// Wrapped is true when the line is one soft-wrapped part of a longer
	// logical line: what follows is the same line, not the next.
	Wrapped bool
	// comb holds the combining marks by column, for the cells that have them
	// (a nil map on almost every line).
	comb map[int][]rune
}

// Text returns the grapheme shown at column x: the cell's character followed by
// any combining marks. A blank cell is a space. The second half of a wide
// character is "" — draw the wide cell and skip it.
func (l Line) Text(x int) string {
	if x < 0 || x >= len(l.Cells) {
		return ""
	}
	c := l.Cells[x]
	if c.Rune == 0 {
		return " "
	}
	comb := l.comb[x]
	if len(comb) == 0 {
		return string(c.Rune)
	}
	r := make([]rune, 0, 1+len(comb))
	r = append(r, c.Rune)
	r = append(r, comb...)
	return string(r)
}

// Cursor is where the cursor is and how it looks.
type Cursor struct {
	X, Y  int // 0-based, in cells; Y on the screen (not the scrollback)
	Shape CursorShape
	// Visible is false while a program hides the cursor (mode 25).
	Visible bool
}

// CursorShape is the shape a program asked the cursor to take (DECSCUSR).
type CursorShape uint8

const (
	CursorBlock CursorShape = iota
	CursorUnderline
	CursorBar
)

// Modes are the terminal modes that change what the program is sent back, and
// what a window has to know: the keyboard's shapes, the mouse, the alternate
// screen.
type Modes struct {
	// AppCursorKeys is DECCKM: the cursor keys send SS3 (ESC O A) rather than
	// CSI (ESC [ A).
	AppCursorKeys bool
	// AppKeypad is ESC = : the numeric keypad sends application sequences.
	AppKeypad bool
	// Wrap is DECAWM: a character past the last column wraps to the next line
	// (true unless a program turned it off).
	Wrap bool
	// Insert is IRM: writing shifts the rest of the line right.
	Insert bool
	// AltScreen is the alternate screen (modes 47, 1047, 1049).
	AltScreen bool
	// BracketedPaste is 2004: pasted text is wrapped in ESC [ 200 ~ ... ESC [ 201 ~.
	BracketedPaste bool
	// FocusEvent is 1004: focus changes are reported to the program.
	FocusEvent bool
	// MouseMode is 0 (off), 1000 (clicks), 1002 (button motion), 1003 (any motion).
	MouseMode int
	// MouseSGR is 1006: SGR mouse reports (ESC [ < b ; x ; y M).
	MouseSGR bool
	// MousePixels is 1016: mouse coordinates in pixels.
	MousePixels bool
	// SyncOutput is 2026: the program is in the middle of a synchronized
	// update; the window should not draw until it ends.
	SyncOutput bool
	// CursorBlink is mode 12 (the program lets the cursor blink).
	CursorBlink bool
}
