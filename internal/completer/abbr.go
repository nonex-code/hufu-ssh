package completer

import (
	"strings"
	"unicode/utf8"
)

// abbrExpand decides what to expand after a token boundary: the line just got
// a space (the trigger), its last complete word is an abbreviation key, and
// the key sits at the start of the line or right after a space.
//
// Why the space: an abbreviation that fired on the key's last letter would
// fight the shell's own completion while it is still being typed; waiting for
// the boundary (plan §4.7) means `kl` followed by space expands, `klg`
// followed by space does not, and deleting the key before the space leaves
// nothing to expand.
func abbrExpand(line string, abbrs []Abbr) (key, value string, ok bool) {
	if len(abbrs) == 0 || !strings.HasSuffix(line, " ") {
		return "", "", false
	}
	body := line[:len(line)-1]
	tok := body
	if i := strings.LastIndexByte(body, ' '); i >= 0 {
		tok = body[i+1:]
	}
	if tok == "" {
		return "", "", false
	}
	for _, a := range abbrs {
		if a.K == "" || a.V == "" {
			continue
		}
		if a.K == tok {
			return a.K, a.V, true
		}
	}
	return "", "", false
}

// abbrBytes is what to send to replace the key and its space with the
// expansion: one backspace per typed character (the space included) and the
// value, ending in a space so the next token can be typed straight away.
func abbrBytes(key, value string) string {
	var b strings.Builder
	for i := 0; i < utf8.RuneCountInString(key)+1; i++ {
		b.WriteByte(0x7f)
	}
	b.WriteString(value)
	if !strings.HasSuffix(value, " ") {
		b.WriteByte(' ')
	}
	return b.String()
}
