package mdview

import (
	"fmt"
	"strings"
)

// The fixed ANSI vocabulary: bold, italic, underline, dim, cyan, reset. No
// theme, no OSC, no alternate screen. Every line the renderer returns ends in
// a reset so no style leaks onto the shell prompt.
const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiItalic = "\x1b[3m"
	ansiUnder  = "\x1b[4m"
	ansiCyan   = "\x1b[36m"
)

// Render draws a document as terminal lines, each no wider than the usable
// width and each ending in a reset. cols is the terminal width; the usable
// width keeps one column spare so the terminal never wraps a line by itself.
func Render(doc string, cols int) []string {
	usable := usableWidth(cols)
	var out []string
	for _, b := range Parse(doc) {
		lines := renderBlock(b, usable)
		if len(lines) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, ansiReset) // one blank line between blocks
		}
		out = append(out, lines...)
	}
	return out
}

// RenderString is Render joined with CRLF and a trailing CRLF.
func RenderString(doc string, cols int) string {
	lines := Render(doc, cols)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// usableWidth is the number of cells a line may fill: the terminal width
// less one column (issue #4 plan R4-4), never less than 1. cols <= 0 falls
// back to 80. There is no larger floor: the acceptance tests wrap at cols 10
// and 6 (§6 case 3), and a narrow terminal should still be drawn to fit it.
func usableWidth(cols int) int {
	if cols <= 0 {
		cols = 80
	}
	if cols-1 < 1 {
		return 1
	}
	return cols - 1
}

func renderBlock(b block, usable int) []string {
	switch v := b.(type) {
	case heading:
		var base string
		switch v.level {
		case 1:
			base = ansiBold + ansiUnder
		case 2:
			base = ansiBold
		default:
			base = ansiBold + ansiCyan
		}
		return wrapLines(inline(v.text), usable, "", "", base)

	case para:
		return wrapLines(inline(v.text), usable, "", "", "")

	case list:
		return renderList(v, usable)

	case code:
		return renderCode(v, usable)

	case quote:
		// wrapLines subtracts the prefix width itself; the bar is not counted
		// twice.
		var out []string
		for _, ql := range v.lines {
			out = append(out, wrapLines(inline(ql), usable, "│ ", "│ ", ansiDim)...)
		}
		return out

	case table:
		return renderTable(v, usable)

	case hr:
		return []string{finish(strings.Repeat("─", usable))}

	case mdImage:
		text := fmt.Sprintf("[图片: %s] (%s)", v.alt, v.url)
		return wrapLines([]span{{kind: sPlain, text: text}}, usable, "", "", "")

	case raw:
		// Verbatim text (HTML and the like): no inline parsing, but a line
		// still never exceeds the usable width — a long <div> wraps hard.
		out := make([]string, 0, len(v.lines))
		for _, rl := range v.lines {
			for _, chunk := range wrapPlain(rl, usable) {
				out = append(out, finish(chunk))
			}
		}
		return out
	}
	return nil
}

// wrapLines wraps spans to the usable width under a first/rest prefix pair
// and renders each line with the given base style.
func wrapLines(spans []span, usable int, firstPrefix, restPrefix, base string) []string {
	width := usable - strWidth(firstPrefix)
	if width < 1 {
		width = 1
	}
	lines := wrapSpans(spans, width)
	out := make([]string, 0, len(lines))
	for i, ls := range lines {
		p := restPrefix
		if i == 0 {
			p = firstPrefix
		}
		out = append(out, renderStyled(p, ls, base))
	}
	return out
}

func renderList(l list, usable int) []string {
	var out []string
	for _, it := range l.items {
		indent := strings.Repeat("  ", it.depth)
		marker := "• "
		if it.ordered {
			marker = fmt.Sprintf("%d. ", it.num)
		}
		first := indent + marker
		rest := indent + strings.Repeat(" ", strWidth(marker))
		out = append(out, wrapLines(inline(it.text), usable, first, rest, "")...)
	}
	return out
}

// renderCode dims the whole block and prefixes every line with │ ; the code
// is never interpreted and wraps hard at the usable width.
func renderCode(c code, usable int) []string {
	width := usable - 2
	if width < 1 {
		width = 1
	}
	var out []string
	for _, cl := range c.lines {
		for _, chunk := range wrapPlain(cl, width) {
			out = append(out, finish(ansiDim+"│ "+chunk))
		}
	}
	return out
}

// renderTable pads every column to its widest cell, marks the header with a
// ─┼─ rule, and shrinks the widest columns (truncating with …) until the
// table fits the usable width. Cells carry no inline style.
func renderTable(t table, usable int) []string {
	ncol := len(t.head)
	for _, row := range t.rows {
		if len(row) > ncol {
			ncol = len(row)
		}
	}
	if ncol == 0 {
		return nil
	}
	cell := func(r []string, i int) string {
		if i < len(r) {
			return r[i]
		}
		return ""
	}
	widths := make([]int, ncol)
	for i := 0; i < ncol; i++ {
		w := strWidth(cell(t.head, i))
		for _, row := range t.rows {
			if x := strWidth(cell(row, i)); x > w {
				w = x
			}
		}
		if w < 3 {
			w = 3
		}
		widths[i] = w
	}
	sepW := 3 * (ncol - 1)
	for {
		total := sepW
		for _, w := range widths {
			total += w
		}
		if total <= usable {
			break
		}
		widest := -1
		for i, w := range widths {
			if w > 1 && (widest < 0 || w > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			break
		}
		widths[widest]--
	}
	rowLine := func(cells []string) string {
		parts := make([]string, ncol)
		for i := 0; i < ncol; i++ {
			c := fitWidth(cell(cells, i), widths[i])
			parts[i] = c + strings.Repeat(" ", widths[i]-strWidth(c))
		}
		return strings.Join(parts, " │ ")
	}
	out := []string{finish(rowLine(t.head))}
	segs := make([]string, ncol)
	for i, w := range widths {
		segs[i] = strings.Repeat("─", w)
	}
	out = append(out, finish(strings.Join(segs, "─┼─")))
	for _, row := range t.rows {
		out = append(out, finish(rowLine(row)))
	}
	return out
}

// fitWidth cuts s to w cells, ending in … when it had to cut.
func fitWidth(s string, w int) string {
	if strWidth(s) <= w {
		return s
	}
	if w <= 0 {
		return ""
	}
	if w == 1 {
		return "…"
	}
	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := runeWidth(r)
		if cur+rw > w-1 {
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	b.WriteString("…")
	return b.String()
}

// wrapSpans splits styled runs into lines of at most width cells. A wide rune
// is never split; the space a line breaks at is dropped, and so is a space
// that would land at the start of a line.
func wrapSpans(spans []span, width int) [][]span {
	if width < 1 {
		width = 1
	}
	var lines [][]span
	var cur []span
	curW := 0
	add := func(kind spanKind, r rune) {
		if n := len(cur); n > 0 && cur[n-1].kind == kind {
			cur[n-1].text += string(r)
			return
		}
		cur = append(cur, span{kind: kind, text: string(r)})
	}
	trimTrailing := func() {
		for len(cur) > 0 {
			last := &cur[len(cur)-1]
			t := strings.TrimRight(last.text, " ")
			curW -= strWidth(last.text) - strWidth(t)
			if t == "" {
				cur = cur[:len(cur)-1]
				continue
			}
			last.text = t
			return
		}
	}
	flush := func() {
		trimTrailing()
		lines = append(lines, cur)
		cur = nil
		curW = 0
	}
	for _, sp := range spans {
		for _, r := range sp.text {
			w := runeWidth(r)
			if r == ' ' && curW == 0 {
				continue // never a space at the start of a line
			}
			if curW+w > width && curW > 0 {
				flush()
				if r == ' ' {
					continue
				}
			}
			add(sp.kind, r)
			curW += w
		}
	}
	if len(cur) > 0 || len(lines) == 0 {
		trimTrailing()
		lines = append(lines, cur)
	}
	return lines
}

// wrapPlain cuts a line into chunks of at most width cells and keeps every
// rune, spaces included: code is not reflowed.
func wrapPlain(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	if s == "" {
		return []string{""}
	}
	var out []string
	var b strings.Builder
	cur := 0
	for _, r := range s {
		w := runeWidth(r)
		if cur+w > width && cur > 0 {
			out = append(out, b.String())
			b.Reset()
			cur = 0
		}
		b.WriteRune(r)
		cur += w
	}
	out = append(out, b.String())
	return out
}

// spanCode is the ANSI code a span kind opens with; plain text has none.
func spanCode(k spanKind) string {
	switch k {
	case sCode:
		return ansiDim
	case sStrong:
		return ansiBold
	case sEm:
		return ansiItalic
	case sLink:
		return ansiUnder
	}
	return ""
}

// spansANSI writes spans under a base style. Each styled run resets back to
// the base afterwards, so a heading's style survives an inline code span.
func spansANSI(spans []span, base string) string {
	var b strings.Builder
	if base != "" {
		b.WriteString(base)
	}
	for _, sp := range spans {
		code := spanCode(sp.kind)
		if code == "" {
			b.WriteString(sp.text)
			continue
		}
		b.WriteString(code)
		b.WriteString(sp.text)
		b.WriteString(ansiReset)
		if base != "" {
			b.WriteString(base)
		}
	}
	s := b.String()
	if base != "" {
		s = strings.TrimSuffix(s, base)
	}
	return s
}

// renderStyled puts a prefix in front of styled spans under a base style.
// The base is opened once, before the prefix, so the prefix carries it too.
func renderStyled(prefix string, spans []span, base string) string {
	body := spansANSI(spans, base)
	if base != "" {
		body = strings.TrimPrefix(body, base)
		return finish(base + prefix + body)
	}
	return finish(prefix + body)
}

// finish guarantees a line ends in a reset.
func finish(s string) string {
	if strings.HasSuffix(s, ansiReset) {
		return s
	}
	return s + ansiReset
}
