package mdview

import (
	"strconv"
	"strings"
	"unicode"
)

// block is one parsed block of the Markdown subset: heading, para, list,
// code, quote, table, hr, mdImage or raw. The parser only reorganizes text;
// no ANSI is chosen here.
type block interface{}

type heading struct {
	level int
	text  string
}

type para struct{ text string }

// listItem is one entry: depth 0 or 1 (two indented levels, the frozen
// subset), ordered with its number, or a bullet. text is still inline Markdown.
type listItem struct {
	depth   int
	ordered bool
	num     int
	text    string
}

type list struct{ items []listItem }

type code struct {
	lang  string
	lines []string
}

type quote struct{ lines []string }

type table struct {
	head []string
	rows [][]string
}

type hr struct{}

// mdImage is an image line: never drawn, printed as text. Named mdImage so it
// does not read like the image package.
type mdImage struct {
	alt string
	url string
}

// raw is anything the subset leaves alone (HTML blocks and the like): printed
// verbatim.
type raw struct{ lines []string }

// Parse turns a document into blocks. It is pure: the same input always gives
// the same blocks, and the renderer is the only thing that adds style.
func Parse(doc string) []block {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	doc = strings.ReplaceAll(doc, "\r", "\n")
	// Drop C0 control bytes and DEL from the document: the renderer's six
	// ANSI codes must be the only escape sequences that reach the terminal,
	// so a remote .md cannot clear the screen or send OSC. Tabs and newlines
	// are kept (newlines are already normalized above).
	doc = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, doc)
	lines := strings.Split(doc, "\n")

	var out []block
	i := 0
	for i < len(lines) {
		ln := lines[i]
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			i++
			continue
		}

		// Fenced code: the body is literal until the closing fence.
		if ch, n, info, ok := fenceOpen(ln); ok {
			var body []string
			i++
			for i < len(lines) && !fenceClose(lines[i], ch, n) {
				body = append(body, lines[i])
				i++
			}
			if i < len(lines) {
				i++ // closing fence
			}
			out = append(out, code{lang: info, lines: body})
			continue
		}

		if lvl, text, ok := atxHeading(ln); ok {
			out = append(out, heading{level: lvl, text: text})
			i++
			continue
		}

		if isHR(ln) {
			out = append(out, hr{})
			i++
			continue
		}

		if i+1 < len(lines) && isTableHead(ln, lines[i+1]) {
			t, next := parseTable(lines, i)
			out = append(out, t)
			i = next
			continue
		}

		if isQuoteLine(ln) {
			var ql []string
			for i < len(lines) && isQuoteLine(lines[i]) {
				s := strings.TrimLeft(lines[i], " ")
				c := strings.TrimPrefix(s[1:], " ")
				ql = append(ql, c)
				i++
			}
			out = append(out, quote{lines: ql})
			continue
		}

		if it, ok := parseListItem(ln); ok {
			items := []listItem{it}
			i++
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if t == "" {
					// A blank line ends the list unless another item follows.
					if i+1 < len(lines) {
						if _, next := parseListItem(lines[i+1]); next {
							i++
							continue
						}
					}
					break
				}
				if next, ok := parseListItem(lines[i]); ok {
					items = append(items, next)
					i++
					continue
				}
				if startsBlock(lines, i) {
					break
				}
				// Lazy continuation belongs to the item above it.
				items[len(items)-1].text += " " + t
				i++
			}
			out = append(out, list{items: items})
			continue
		}

		if img, ok := parseImageLine(trimmed); ok {
			out = append(out, img)
			i++
			continue
		}

		if strings.HasPrefix(trimmed, "<") {
			var rl []string
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				rl = append(rl, lines[i])
				i++
			}
			out = append(out, raw{lines: rl})
			continue
		}

		// Paragraph: soft line breaks join with one space.
		var parts []string
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" && !startsBlock(lines, i) {
			parts = append(parts, strings.TrimSpace(lines[i]))
			i++
		}
		if len(parts) == 0 {
			parts = []string{trimmed}
			i++
		}
		out = append(out, para{text: strings.Join(parts, " ")})
	}
	return out
}

// startsBlock reports whether lines[i] opens a block of its own, which is
// where a paragraph (or a lazy list continuation) stops.
func startsBlock(lines []string, i int) bool {
	ln := lines[i]
	if _, _, _, ok := fenceOpen(ln); ok {
		return true
	}
	if _, _, ok := atxHeading(ln); ok {
		return true
	}
	if isHR(ln) {
		return true
	}
	if isQuoteLine(ln) {
		return true
	}
	if _, ok := parseListItem(ln); ok {
		return true
	}
	if _, ok := parseImageLine(strings.TrimSpace(ln)); ok {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(ln), "<") {
		return true
	}
	if i+1 < len(lines) && isTableHead(ln, lines[i+1]) {
		return true
	}
	return false
}

// fenceOpen recognises an opening ``` or ~~~ fence (up to three spaces of
// indent) and returns its character, run length and info string.
func fenceOpen(ln string) (ch byte, n int, info string, ok bool) {
	s := strings.TrimLeft(ln, " ")
	if len(ln)-len(s) > 3 || len(s) < 3 {
		return 0, 0, "", false
	}
	ch = s[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	for n < len(s) && s[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, strings.TrimSpace(s[n:]), true
}

// fenceClose recognises a closing fence: only the same character, at least as
// many of them, nothing else.
func fenceClose(ln string, ch byte, n int) bool {
	s := strings.TrimSpace(ln)
	if len(s) < n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

// atxHeading reads a #..###### line; a closing run of # is dropped when a
// space separates it from the text.
func atxHeading(ln string) (level int, text string, ok bool) {
	s := strings.TrimLeft(ln, " ")
	if len(ln)-len(s) > 3 {
		return 0, "", false
	}
	for level < len(s) && s[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}
	rest := s[level:]
	if rest == "" {
		return level, "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	t := strings.TrimSpace(rest)
	j := len(t)
	for j > 0 && t[j-1] == '#' {
		j--
	}
	if j == 0 || t[j-1] == ' ' || t[j-1] == '\t' {
		t = strings.TrimSpace(t[:j])
	}
	return level, t, true
}

// isHR is a thematic break: three or more of the same - * _ with spaces.
func isHR(ln string) bool {
	s := strings.TrimSpace(ln)
	if len(s) < 3 {
		return false
	}
	var ch byte
	count := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if ch == 0 {
			ch = c
		} else if c != ch {
			return false
		}
		count++
	}
	return count >= 3
}

// isTableHead is a pipe row followed by a delimiter row of matching width.
func isTableHead(head, delim string) bool {
	if !strings.Contains(head, "|") {
		return false
	}
	hc := splitCells(head)
	dc := splitCells(delim)
	if len(hc) == 0 || len(hc) != len(dc) {
		return false
	}
	for _, c := range dc {
		if !isDelimCell(c) {
			return false
		}
	}
	return true
}

func isDelimCell(c string) bool {
	s := strings.TrimSpace(c)
	s = strings.TrimPrefix(s, ":")
	s = strings.TrimSuffix(s, ":")
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '-' {
			return false
		}
	}
	return true
}

// splitCells cuts one pipe row into trimmed cells; \| is a literal pipe.
func splitCells(line string) []string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "|") {
		s = s[1:]
	}
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if s[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(s[i])
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

// parseTable reads the header, the delimiter row and the body rows; it
// returns the index of the first line after the table.
func parseTable(lines []string, i int) (table, int) {
	head := splitCells(lines[i])
	i += 2 // header + delimiter row
	var rows [][]string
	for i < len(lines) {
		ln := lines[i]
		if strings.TrimSpace(ln) == "" || !strings.Contains(ln, "|") {
			break
		}
		if isQuoteLine(ln) || isHR(ln) {
			break
		}
		rows = append(rows, splitCells(ln))
		i++
	}
	return table{head: head, rows: rows}, i
}

// isQuoteLine is a line whose first non-space byte is >.
func isQuoteLine(ln string) bool {
	s := strings.TrimLeft(ln, " ")
	return len(ln)-len(s) <= 3 && strings.HasPrefix(s, ">")
}

// parseListItem recognises "- ", "* ", "+ " and "1. " / "1) " with up to two
// levels of indentation (two spaces each).
func parseListItem(ln string) (listItem, bool) {
	expanded := strings.ReplaceAll(ln, "\t", "  ")
	s := strings.TrimLeft(expanded, " ")
	indent := len(expanded) - len(s)
	if s == "" {
		return listItem{}, false
	}
	depth := indent / 2
	if depth > 1 {
		depth = 1
	}
	if (s[0] == '-' || s[0] == '*' || s[0] == '+') && len(s) > 1 && (s[1] == ' ' || s[1] == '\t') {
		return listItem{depth: depth, text: strings.TrimSpace(s[2:])}, true
	}
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if n > 0 && n+1 < len(s) && (s[n] == '.' || s[n] == ')') && (s[n+1] == ' ' || s[n+1] == '\t') {
		num, err := strconv.Atoi(s[:n])
		if err != nil {
			return listItem{}, false
		}
		return listItem{depth: depth, ordered: true, num: num, text: strings.TrimSpace(s[n+2:])}, true
	}
	return listItem{}, false
}

// parseImageLine is a line that is nothing but ![alt](url).
func parseImageLine(s string) (mdImage, bool) {
	if !strings.HasPrefix(s, "![") {
		return mdImage{}, false
	}
	end := strings.Index(s, "](")
	if end < 0 || !strings.HasSuffix(s, ")") {
		return mdImage{}, false
	}
	url := s[end+2 : len(s)-1]
	if strings.Contains(url, ")") {
		return mdImage{}, false
	}
	return mdImage{alt: s[2:end], url: url}, true
}

// spanKind is one run of inline text: plain, code, strong, emphasis or a
// link's text.
type spanKind int

const (
	sPlain spanKind = iota
	sCode
	sStrong
	sEm
	sLink
)

type span struct {
	kind spanKind
	text string
}

// inline parses the inline subset of one line of text: `code`, **strong**,
// *em* / _em_, [text](url) and ![alt](url). Images become plain text; an
// unmatched marker stays literal.
func inline(s string) []span {
	var out []span
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			out = append(out, span{kind: sPlain, text: plain.String()})
			plain.Reset()
		}
	}
	emit := func(k spanKind, text string) {
		flush()
		out = append(out, span{kind: k, text: text})
	}

	rs := []rune(s)
	i := 0
	for i < len(rs) {
		r := rs[i]
		switch {
		case r == '\\' && i+1 < len(rs) && isPunct(rs[i+1]):
			plain.WriteRune(rs[i+1])
			i += 2

		case r == '`':
			j := i + 1
			for j < len(rs) && rs[j] != '`' {
				j++
			}
			if j < len(rs) {
				emit(sCode, string(rs[i+1:j]))
				i = j + 1
				continue
			}
			plain.WriteRune(r)
			i++

		case r == '!' && i+1 < len(rs) && rs[i+1] == '[':
			if alt, url, next, ok := inlineImage(rs, i); ok {
				plain.WriteString("[图片: " + alt + "] (" + url + ")")
				i = next
				continue
			}
			plain.WriteRune(r)
			i++

		case r == '[':
			if text, url, next, ok := inlineLink(rs, i); ok {
				emit(sLink, text)
				plain.WriteString(" (" + url + ")")
				i = next
				continue
			}
			plain.WriteRune(r)
			i++

		case r == '*' || r == '_':
			next, done := inlineEmphasis(rs, i, &plain, emit)
			i = next
			if !done {
				plain.WriteRune(r)
			}

		default:
			plain.WriteRune(r)
			i++
		}
	}
	flush()
	return out
}

// inlineEmphasis reads **strong** or *em* at rs[i] (also __ / _), returns the
// index after it. done is false when nothing matched and the marker is
// literal. _ only opens and closes at word boundaries so a_b_c stays intact.
func inlineEmphasis(rs []rune, i int, plain *strings.Builder, emit func(spanKind, string)) (next int, done bool) {
	r := rs[i]
	if r == '_' && i > 0 && isWordRune(rs[i-1]) {
		return i + 1, false
	}
	// Strong first: two markers.
	if i+1 < len(rs) && rs[i+1] == r {
		if i+2 < len(rs) && rs[i+2] != ' ' && rs[i+2] != '\t' {
			j := i + 2
			for ; j+1 < len(rs); j++ {
				if rs[j] == r && rs[j+1] == r && rs[j-1] != ' ' && rs[j-1] != '\t' {
					if r == '_' && j+2 < len(rs) && isWordRune(rs[j+2]) {
						continue
					}
					emit(sStrong, string(rs[i+2:j]))
					return j + 2, true
				}
			}
		}
		if r == '_' {
			return i + 1, false
		}
		// A lone ** with nothing to close is literal; fall through to * after
		// writing one marker so it is not re-read.
		return i + 1, false
	}
	if i+1 >= len(rs) || rs[i+1] == ' ' || rs[i+1] == '\t' {
		return i + 1, false
	}
	j := i + 1
	for ; j < len(rs); j++ {
		if rs[j] == r && rs[j-1] != ' ' && rs[j-1] != '\t' {
			if r == '_' && j+1 < len(rs) && isWordRune(rs[j+1]) {
				continue
			}
			emit(sEm, string(rs[i+1:j]))
			return j + 1, true
		}
	}
	return i + 1, false
}

// inlineLink reads [text](url) at rs[i] == '['.
func inlineLink(rs []rune, i int) (text, url string, next int, ok bool) {
	j := i + 1
	for j < len(rs) && rs[j] != ']' {
		if rs[j] == '[' {
			return "", "", 0, false
		}
		j++
	}
	if j+1 >= len(rs) || rs[j+1] != '(' {
		return "", "", 0, false
	}
	k := j + 2
	for k < len(rs) && rs[k] != ')' {
		if rs[k] == '(' {
			return "", "", 0, false
		}
		k++
	}
	if k >= len(rs) {
		return "", "", 0, false
	}
	return string(rs[i+1 : j]), string(rs[j+2 : k]), k + 1, true
}

// inlineImage reads ![alt](url) at rs[i] == '!'.
func inlineImage(rs []rune, i int) (alt, url string, next int, ok bool) {
	if i+1 >= len(rs) || rs[i+1] != '[' {
		return "", "", 0, false
	}
	j := i + 2
	for j < len(rs) && rs[j] != ']' {
		if rs[j] == '[' {
			return "", "", 0, false
		}
		j++
	}
	if j+1 >= len(rs) || rs[j+1] != '(' {
		return "", "", 0, false
	}
	k := j + 2
	for k < len(rs) && rs[k] != ')' {
		k++
	}
	if k >= len(rs) {
		return "", "", 0, false
	}
	return string(rs[i+2 : j]), string(rs[j+2 : k]), k + 1, true
}

func isPunct(r rune) bool {
	if r < 0x80 {
		switch {
		case r >= '!' && r <= '/', r >= ':' && r <= '@', r >= '[' && r <= '`', r >= '{' && r <= '~':
			return true
		}
		return false
	}
	return unicode.IsPunct(r) || unicode.IsSymbol(r)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
