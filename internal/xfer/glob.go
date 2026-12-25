package xfer

import "strings"

// hasMeta reports whether a path carries wildcards. The remote shell never
// sees the line, so any glob in a transfer command is expanded here.
func hasMeta(p string) bool { return strings.ContainsAny(p, "*?[") }

// match is the shell's glob match over one path segment: * takes any run, ?
// one rune, [abc] / [a-z] / [^abc] one rune of (or not of) a set. A name that
// starts with a dot only matches a pattern that starts with a dot, as in the
// shell; ** is a * like any other.
func match(pattern, name string) bool {
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") {
		return false
	}
	return matchRunes([]rune(pattern), []rune(name))
}

func matchRunes(p, n []rune) bool {
	for len(p) > 0 {
		switch p[0] {
		case '*':
			for len(p) > 1 && p[1] == '*' {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(n); i++ {
				if matchRunes(p[1:], n[i:]) {
					return true
				}
			}
			return false
		case '?':
			if len(n) == 0 {
				return false
			}
			p, n = p[1:], n[1:]
		case '[':
			if len(n) == 0 {
				return false
			}
			rest, closed, matched := matchClass(p, n[0])
			if !closed {
				// No closing bracket: a literal [.
				if n[0] != '[' {
					return false
				}
				p, n = p[1:], n[1:]
				continue
			}
			if !matched {
				return false
			}
			p, n = rest, n[1:]
		default:
			if len(n) == 0 || p[0] != n[0] {
				return false
			}
			p, n = p[1:], n[1:]
		}
	}
	return len(n) == 0
}

// matchClass matches one rune against a [...] class that starts at p[0].
func matchClass(p []rune, r rune) (rest []rune, closed, matched bool) {
	i := 1
	neg := false
	if i < len(p) && (p[i] == '!' || p[i] == '^') {
		neg = true
		i++
	}
	found := false
	first := true
	for i < len(p) {
		if p[i] == ']' && !first {
			return p[i+1:], true, found != neg
		}
		first = false
		if i+2 < len(p) && p[i+1] == '-' && p[i+2] != ']' {
			if r >= p[i] && r <= p[i+2] {
				found = true
			}
			i += 3
			continue
		}
		if p[i] == r {
			found = true
		}
		i++
	}
	return nil, false, false
}

// splitPattern splits a pattern into the directory to list and the last
// segment to match in it. Wildcards in the directory part are not supported:
// a transfer command is not a shell, and expanding them segment by segment
// would invite reading more than the human typed.
func splitPattern(p string) (dir, base string, ok bool) {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "", p, hasMeta(p)
	}
	dir, base = p[:i], p[i+1:]
	if dir == "" {
		dir = "/"
	}
	if hasMeta(dir) || base == "" || !hasMeta(base) {
		return "", "", false
	}
	return dir, base, true
}

// joinPosix joins a directory and a name the way the remote side writes paths.
func joinPosix(dir, name string) string {
	switch {
	case dir == "" || dir == ".":
		return name
	case strings.HasSuffix(dir, "/"):
		return dir + name
	default:
		return dir + "/" + name
	}
}

// splitDir splits a remote or local path into its directory and last segment.
func splitDir(p string) (dir, base string) {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return ".", p
	}
	if i == 0 {
		return "/", p[1:]
	}
	return p[:i], p[i+1:]
}
