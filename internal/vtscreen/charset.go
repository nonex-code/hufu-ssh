package vtscreen

// decGraphics is the DEC special graphics character set (the "line drawing"
// set), which a program selects with ESC ( 0 and draws boxes with: `q` is a
// horizontal line, `x` a vertical one, `l` a corner. It maps 0x60-0x7e; 0x5f is
// a blank.
var decGraphics = [31]rune{
	'◆', '▒', '␉', '␌', '␍', '␊', '°', '±',
	'␤', '␋', '┘', '┐', '┌', '└', '┼', '⎺',
	'⎻', '─', '⎼', '⎽', '├', '┤', '┴', '┬',
	'│', '≤', '≥', 'π', '≠', '£', '·',
}

// charset maps a character through the character set in use.
func (s *Screen) charset(r rune) rune {
	graphics := s.g0Graphics
	if s.shiftOut {
		graphics = s.g1Graphics
	}
	if !graphics {
		return r
	}
	switch {
	case r == 0x5f:
		return ' '
	case r >= 0x60 && r <= 0x7e:
		return decGraphics[r-0x60]
	}
	return r
}
