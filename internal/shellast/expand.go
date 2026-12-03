package shellast

import (
	"encoding/base64"
	"encoding/hex"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

func expandCallExpr(cmd *syntax.CallExpr) *string {
	if cmd == nil || len(cmd.Args) < 1 {
		return nil
	}
	name := litVal(cmd.Args[0])
	switch name {
	case "echo", "printf":
		return expandEcho(cmd)
	default:
		return nil
	}
}

func expandEcho(cmd *syntax.CallExpr) *string {
	if len(cmd.Args) < 2 {
		s := ""
		return &s
	}
	var parts []string
	for _, arg := range cmd.Args[1:] {
		if v := litVal(arg); v != "" {
			parts = append(parts, v)
		}
	}
	result := strings.Join(parts, " ")
	return &result
}

// expandBase64 decodes an upstream base64 value.
func expandBase64(upstream string) *string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(upstream))
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(strings.TrimSpace(upstream))
		if err != nil {
			return nil
		}
	}
	s := string(raw)
	return &s
}

func expandXXD(upstream string) *string {
	raw, err := hex.DecodeString(strings.TrimSpace(upstream))
	if err != nil {
		return nil
	}
	s := string(raw)
	return &s
}

func expandTR(upstream, set1, set2 string) *string {
	tr := buildTRMap(set1, set2)
	var buf strings.Builder
	for _, r := range upstream {
		if m, ok := tr[r]; ok {
			buf.WriteRune(m)
		} else {
			buf.WriteRune(r)
		}
	}
	s := buf.String()
	return &s
}

func buildTRMap(from, to string) map[rune]rune {
	m := make(map[rune]rune)
	fr := []rune(from)
	tr := []rune(to)
	for i := 0; i < len(fr); i++ {
		if i < len(tr) {
			m[fr[i]] = tr[i]
		} else {
			m[fr[i]] = tr[len(tr)-1]
		}
	}
	return m
}

// litVal extracts the literal value from an AST word node.
func litVal(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var buf strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			buf.WriteString(stripEscapes(p.Value))
		case *syntax.SglQuoted:
			buf.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, dp := range p.Parts {
				if lit, ok := dp.(*syntax.Lit); ok {
					buf.WriteString(lit.Value)
				}
			}
		default:
			return ""
		}
	}
	return buf.String()
}

// stripEscapes removes backslash escapes from a literal string.
// The shell treats \x as literal x; the parser keeps the backslash in the
// Lit value. A backslash followed by an alphanumeric is always an escape
// (the parser would have consumed it otherwise); backslash before
// punctuation is ambiguous with Windows paths, keep it there.
func stripEscapes(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var buf strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z' ||
				next >= '0' && next <= '9' ||
				strings.ContainsRune(" \"'$`&|;<>(){}[]*?!~#\\", rune(next)) {
				i++ // drop the backslash, keep the escaped char
			}
		}
		buf.WriteByte(s[i])
	}
	return buf.String()
}
