package vtscreen

import "strings"

// diff shows the two texts line by line, marking the lines that differ and
// pointing at the first byte that does, so a mismatch is readable in a test
// log.
func diff(got, want string) string {
	var b strings.Builder
	gl := strings.Split(got, "\n")
	wl := strings.Split(want, "\n")
	b.WriteString("ours / ghostty, line by line:\n")
	for i := 0; i < len(gl) || i < len(wl); i++ {
		var g, w string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		mark := "  "
		if g != w {
			mark = "! "
		}
		b.WriteString(mark + "ours:    " + quote(g) + "\n")
		if g != w {
			b.WriteString(mark + "ghostty: " + quote(w) + "\n")
		}
	}
	b.WriteString(wordDiff(got, want))
	return b.String()
}

func quote(s string) string {
	s = strings.ReplaceAll(s, "\x1b", "\\e")
	s = strings.ReplaceAll(s, "\r", "\\r")
	s = strings.ReplaceAll(s, "\t", "\\t")
	return s
}

// wordDiff points at the first place the two strings differ.
func wordDiff(got, want string) string {
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	if i == len(got) && i == len(want) {
		return ""
	}
	at := func(s string) string {
		lo := i - 20
		if lo < 0 {
			lo = 0
		}
		hi := i + 30
		if hi > len(s) {
			hi = len(s)
		}
		return quote(s[lo:hi])
	}
	return "first difference at byte " + itoa(i) + ":\n  ours:    …" + at(got) + "…\n  ghostty: …" + at(want) + "…\n"
}
