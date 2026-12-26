package facts

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Resolve looks up one dot path inside a snapshot. It is what a check's
// "path" refers to:
//
//	sshd.effective.PermitRootLogin        map key (case-insensitive fallback)
//	os.version_id                         nested map key
//	users.empty_password.count          array length
//	keys[0].type                          array index
//	keys[?type=='ssh-ed25519'].count      filter then length
//	audit.services.auditd                 map built from key=value lines
//
// A missing path reports ok=false; the check evaluator turns that into SKIP,
// never into PASS, so an unreadable host can never look compliant.
func Resolve(f Facts, path string) (any, bool) {
	var root any
	b, err := json.Marshal(f)
	if err != nil {
		return nil, false
	}
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, false
	}
	return walk(root, splitPath(path))
}

func splitPath(path string) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	var segs []string
	var cur strings.Builder
	depth := 0
	for _, r := range path {
		switch r {
		case '[':
			depth++
			cur.WriteRune(r)
		case ']':
			if depth > 0 {
				depth--
			}
			cur.WriteRune(r)
		case '.':
			if depth > 0 {
				cur.WriteRune(r)
				continue
			}
			segs = append(segs, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	segs = append(segs, cur.String())
	return segs
}

func walk(cur any, segs []string) (any, bool) {
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		next, ok := step(cur, seg)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func step(cur any, seg string) (any, bool) {
	// "count" is the length of an array, so a check can say
	// "no account has an empty password": users.empty_password.count == 0.
	if seg == "count" {
		if arr, ok := cur.([]any); ok {
			return float64(len(arr)), true
		}
		return nil, false
	}
	name := seg
	var selectors []string
	if i := strings.IndexByte(seg, '['); i >= 0 {
		name = seg[:i]
		rest := seg[i:]
		for len(rest) > 0 && rest[0] == '[' {
			j := strings.IndexByte(rest, ']')
			if j < 0 {
				return nil, false
			}
			selectors = append(selectors, rest[1:j])
			rest = rest[j+1:]
		}
		if strings.TrimSpace(rest) != "" {
			return nil, false
		}
	}
	cur = lookup(cur, name)
	if cur == nil && name != "" {
		return nil, false
	}
	for _, sel := range selectors {
		next, ok := apply(cur, sel)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, cur != nil
}

func lookup(cur any, name string) any {
	m, ok := cur.(map[string]any)
	if !ok {
		return nil
	}
	if v, ok := m[name]; ok {
		return v
	}
	// sshd -T prints lower-case keys; a pack author writes PermitRootLogin.
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

func apply(cur any, sel string) (any, bool) {
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return nil, false
	}
	if strings.HasPrefix(sel, "?") {
		cond := strings.TrimSpace(sel[1:])
		arr, ok := cur.([]any)
		if !ok {
			return nil, false
		}
		field, want, ne, ok := parseCond(cond)
		if !ok {
			return nil, false
		}
		out := []any{}
		for _, el := range arr {
			got := lookup(el, field)
			eq := looseEqual(got, want)
			if eq != ne {
				out = append(out, el)
			}
		}
		return out, true
	}
	arr, ok := cur.([]any)
	if !ok {
		return nil, false
	}
	n, err := strconv.Atoi(sel)
	if err != nil || n < 0 || n >= len(arr) {
		return nil, false
	}
	return arr[n], true
}

// parseCond reads "field==literal" or "field!=literal". The literal is a
// quoted string, a number, true/false, or a bare word.
func parseCond(cond string) (field string, want any, ne bool, ok bool) {
	var lhs, rhs string
	switch {
	case strings.Contains(cond, "!="):
		lhs, rhs, _ = strings.Cut(cond, "!=")
		ne = true
	case strings.Contains(cond, "=="):
		lhs, rhs, _ = strings.Cut(cond, "==")
	default:
		return "", nil, false, false
	}
	field = strings.TrimSpace(lhs)
	rhs = strings.TrimSpace(rhs)
	if field == "" {
		return "", nil, false, false
	}
	return field, parseLiteral(rhs), ne, true
}

func parseLiteral(s string) any {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}

// Equal compares a resolved facts value with a literal (a JSON value or a
// string a pack author wrote): numbers compare numerically, booleans by value,
// everything else by its string form.
func Equal(got, want any) bool { return looseEqual(got, want) }

// looseEqual compares a JSON value with a filter literal or an expected
// value: numbers compare numerically, booleans by value, everything else by
// its string form so a pack author can write "yes" without re-encoding it.
func looseEqual(got, want any) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	switch g := got.(type) {
	case bool:
		switch w := want.(type) {
		case bool:
			return g == w
		case string:
			b, err := strconv.ParseBool(w)
			return err == nil && g == b
		}
		return false
	case float64:
		switch w := want.(type) {
		case float64:
			return g == w
		case int:
			return g == float64(w)
		case int64:
			return g == float64(w)
		case string:
			f, err := strconv.ParseFloat(w, 64)
			return err == nil && g == f
		}
		return false
	case string:
		switch w := want.(type) {
		case string:
			return g == w
		default:
			return g == stringify(w)
		}
	default:
		return stringify(got) == stringify(want)
	}
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
