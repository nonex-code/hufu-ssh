package mdview

import (
	"unicode"
	"unicode/utf8"
)

// runeWidth is how many terminal cells r takes: 0 for combining marks and
// zero-width joiners, 2 for the CJK/emoji ranges in wideRanges, 1 otherwise.
// The table is deliberately small and frozen: the box-drawing runes (│, ─),
// the bullet (•) and the ellipsis (…) all count as 1, which is what the
// terminals this app talks to do.
func runeWidth(r rune) int {
	if r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return 0 // control
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	switch {
	case r >= 0x200B && r <= 0x200F, // zero-width space/joiners
		r >= 0xFE00 && r <= 0xFE0F, // variation selectors
		r == 0xFEFF, r == 0x2060:
		return 0
	}
	for _, rg := range wideRanges {
		if r >= rg[0] && r <= rg[1] {
			return 2
		}
	}
	return 1
}

// wideRanges are the double-width blocks. Emoji take 2 (a documented choice:
// terminals disagree on the ambiguous ranges, which stay 1).
var wideRanges = [...][2]rune{
	{0x1100, 0x115F},   // Hangul Jamo
	{0x2E80, 0xA4CF},   // CJK radicals, kana, CJK unified ideographs
	{0xAC00, 0xD7A3},   // Hangul syllables
	{0xF900, 0xFAFF},   // CJK compatibility ideographs
	{0xFE30, 0xFE6F},   // CJK compatibility forms
	{0xFF00, 0xFF60},   // fullwidth forms
	{0xFFE0, 0xFFE6},   // fullwidth signs
	{0x1F300, 0x1F64F}, // emoji
}

// strWidth is the number of cells s occupies. ANSI escape sequences are
// ignored, so it can measure a rendered line as well as plain text.
func strWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			// Skip CSI: ESC [ params... final byte. A second ESC ends this
			// scan so the outer loop reads it as the start of its own
			// sequence (a truncated CSI must not swallow the next one).
			i++
			if i < len(s) && s[i] == '[' {
				i++
				for i < len(s) {
					b := s[i]
					if b == 0x1b {
						break
					}
					i++
					if b >= 0x40 && b <= 0x7e {
						break
					}
				}
			}
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		w += runeWidth(r)
		i += n
	}
	return w
}
