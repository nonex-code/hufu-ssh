package gui

// The browser terminal's key encoding (web-term 1c): what mygo's input events
// turn into for the shell on the other end of the session.
//
// The pure mapping (termKey + termMods + the terminal's modes → bytes) has no
// mygo type in it, so it can move to internal/vtscreen if a daemon-side
// consumer ever needs it; the adapter at the bottom is the one place ui.Key and
// ui.Modifiers appear.

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// termMods is the modifier set the terminal encoder cares about.
type termMods uint8

const (
	termModShift termMods = 1 << iota
	termModAlt
	termModCtrl
)

// termKey names one key the encoder knows. termKeyRune carries its text
// separately (the layout's character, which is what the shell gets).
type termKey int

const (
	termKeyNone termKey = iota
	termKeyRune
	termKeyEnter
	termKeyBackspace
	termKeyTab
	termKeyEscape
	termKeyUp
	termKeyDown
	termKeyRight
	termKeyLeft
	termKeyHome
	termKeyEnd
	termKeyInsert
	termKeyDelete
	termKeyPageUp
	termKeyPageDown
	termKeyF1
	termKeyF2
	termKeyF3
	termKeyF4
	termKeyF5
	termKeyF6
	termKeyF7
	termKeyF8
	termKeyF9
	termKeyF10
	termKeyF11
	termKeyF12
)

// encodeTermKey turns one key press into the bytes the shell expects.
//
//	appCursorKeys  DECCKM: arrows / Home / End in application mode (ESC O A)
//	text           the printable text of a termKeyRune press
//
// Control characters follow the usual convention (Ctrl+A..Z → 0x01..0x1A,
// Ctrl+Space → NUL); Alt prefixes ESC; Shift+Tab is the back-tab CSI.
func encodeTermKey(k termKey, mods termMods, appCursorKeys bool, text string) []byte {
	alt := mods&termModAlt != 0
	prefixAlt := func(b []byte) []byte {
		if alt {
			return append([]byte{0x1b}, b...)
		}
		return b
	}
	switch k {
	case termKeyRune:
		if text == "" {
			return nil
		}
		if mods&termModCtrl != 0 {
			if r := ctrlByteOf(text); r != 0 {
				return prefixAlt([]byte{r})
			}
			return nil
		}
		return prefixAlt([]byte(text))
	case termKeyEnter:
		return prefixAlt([]byte{'\r'})
	case termKeyBackspace:
		return prefixAlt([]byte{0x7f})
	case termKeyTab:
		if mods&termModShift != 0 {
			return prefixAlt([]byte("\x1b[Z"))
		}
		return prefixAlt([]byte{'\t'})
	case termKeyEscape:
		return []byte{0x1b}
	case termKeyUp:
		return prefixAlt(cursorKey('A', appCursorKeys))
	case termKeyDown:
		return prefixAlt(cursorKey('B', appCursorKeys))
	case termKeyRight:
		return prefixAlt(cursorKey('C', appCursorKeys))
	case termKeyLeft:
		return prefixAlt(cursorKey('D', appCursorKeys))
	case termKeyHome:
		return prefixAlt(cursorKey('H', appCursorKeys))
	case termKeyEnd:
		return prefixAlt(cursorKey('F', appCursorKeys))
	case termKeyInsert:
		return prefixAlt([]byte("\x1b[2~"))
	case termKeyDelete:
		return prefixAlt([]byte("\x1b[3~"))
	case termKeyPageUp:
		return prefixAlt([]byte("\x1b[5~"))
	case termKeyPageDown:
		return prefixAlt([]byte("\x1b[6~"))
	}
	// Function keys: SS3 for the first four, the CSI numbers after them.
	fkeys := map[termKey]string{
		termKeyF1: "\x1bOP", termKeyF2: "\x1bOQ", termKeyF3: "\x1bOR", termKeyF4: "\x1bOS",
		termKeyF5: "\x1b[15~", termKeyF6: "\x1b[17~", termKeyF7: "\x1b[18~", termKeyF8: "\x1b[19~",
		termKeyF9: "\x1b[20~", termKeyF10: "\x1b[21~", termKeyF11: "\x1b[23~", termKeyF12: "\x1b[24~",
	}
	if seq, ok := fkeys[k]; ok {
		return prefixAlt([]byte(seq))
	}
	return nil
}

// cursorKey is one of the four arrows, or Home/End, in the normal (CSI) or the
// application (SS3) form DECCKM selects.
func cursorKey(final byte, app bool) []byte {
	if app {
		return []byte{0x1b, 'O', final}
	}
	return []byte{0x1b, '[', final}
}

// ctrlByteOf maps the keyboard character of a Ctrl+<key> press onto its control
// code: a..z → 0x01..0x1a, '@'/' ' → NUL, '[' / '\' / ']' / '^' / '_' as in a
// terminal's usual table. 0 means "no control code for this one".
func ctrlByteOf(text string) byte {
	if text == "" {
		return 0
	}
	c := text[0]
	switch {
	case c >= 'a' && c <= 'z':
		return c - 'a' + 1
	case c >= 'A' && c <= 'Z':
		return c - 'A' + 1
	}
	switch c {
	case '@', ' ', '2':
		return 0
	case '[':
		return 0x1b
	case '\\':
		return 0x1c
	case ']':
		return 0x1d
	case '^', '6':
		return 0x1e
	case '_', '-':
		return 0x1f
	case '?', '8':
		return 0x7f
	}
	return 0
}

// bracketedPaste wraps pasted text when the program asked for it (mode 2004).
func bracketedPaste(text string, on bool) []byte {
	if !on {
		return []byte(text)
	}
	return []byte("\x1b[200~" + strings.ReplaceAll(text, "\x1b[201~", "") + "\x1b[201~")
}

// --- the mygo adapter (the only place ui.Key / ui.Modifiers appear) ---------

// termKeyOf maps a mygo key onto the encoder's table, preferring the physical
// key when the layout gave no character.
func termKeyOf(key, physical ui.Key) termKey {
	switch key {
	case ui.KeyEnter:
		return termKeyEnter
	case ui.KeyBackspace:
		return termKeyBackspace
	case ui.KeyTab:
		return termKeyTab
	case ui.KeyEscape:
		return termKeyEscape
	case ui.KeyUp:
		return termKeyUp
	case ui.KeyDown:
		return termKeyDown
	case ui.KeyRight:
		return termKeyRight
	case ui.KeyLeft:
		return termKeyLeft
	case ui.KeyHome:
		return termKeyHome
	case ui.KeyEnd:
		return termKeyEnd
	case ui.KeyInsert:
		return termKeyInsert
	case ui.KeyDelete:
		return termKeyDelete
	case ui.KeyPageUp:
		return termKeyPageUp
	case ui.KeyPageDown:
		return termKeyPageDown
	case ui.KeyF1:
		return termKeyF1
	case ui.KeyF2:
		return termKeyF2
	case ui.KeyF3:
		return termKeyF3
	case ui.KeyF4:
		return termKeyF4
	case ui.KeyF5:
		return termKeyF5
	case ui.KeyF6:
		return termKeyF6
	case ui.KeyF7:
		return termKeyF7
	case ui.KeyF8:
		return termKeyF8
	case ui.KeyF9:
		return termKeyF9
	case ui.KeyF10:
		return termKeyF10
	case ui.KeyF11:
		return termKeyF11
	case ui.KeyF12:
		return termKeyF12
	}
	_ = physical
	return termKeyNone
}

// termModsOf maps mygo's modifier bits onto the encoder's.
func termModsOf(m ui.Modifiers) termMods {
	var out termMods
	if m&ui.Shift != 0 {
		out |= termModShift
	}
	if m&ui.Alt != 0 {
		out |= termModAlt
	}
	if m&ui.Ctrl != 0 {
		out |= termModCtrl
	}
	return out
}

// keyRuneText is the character a key press types: mygo delivers printable keys
// as InputText, so a key-down with a letter is the Ctrl/Alt form and takes its
// letter from the code point.
func keyRuneText(key ui.Key, physical ui.Key) string {
	for _, k := range []ui.Key{key, physical} {
		if k >= ui.KeyA && k <= ui.KeyZ {
			return string(rune('a' + (k - ui.KeyA)))
		}
	}
	return ""
}
