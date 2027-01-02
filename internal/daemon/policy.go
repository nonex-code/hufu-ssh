package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// checkLocalPath confines a client-supplied path to the protected paths and,
// when the user configured them, the allowed roots. An empty root list means
// "no directory restriction": the deny-list still keeps the vault, the audit
// log and the user's SSH directory out of reach, but the old behaviour of
// restricting uploads to the daemon's working directory is gone.
func (s *Server) checkLocalPath(p string, roots []string, mustExist bool) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errf(proto.ErrUsage, "local path is required")
	}
	abs, err := filepath.Abs(expandHome(p))
	if err != nil {
		return "", errf(proto.ErrPathDenied, "resolve %q: %v", p, err)
	}
	abs = filepath.Clean(abs)
	real := evalExisting(abs)

	if mustExist {
		if fi, err := os.Stat(abs); err != nil {
			return "", errf(proto.ErrPathDenied, "local file %s is not readable: %v", abs, err)
		} else if fi.IsDir() {
			return "", errf(proto.ErrPathDenied, "local path %s is a directory", abs)
		}
	}

	for _, prot := range s.protected {
		if withinPath(prot, real) || withinPath(prot, abs) {
			return "", errf(proto.ErrPathDenied, "local path %s is protected", abs)
		}
	}
	// The audit log rotates beside itself as audit.log.<stamp>: the whole
	// prefix is off limits, not just the file that exists right now.
	for _, pref := range s.protectedPrefixes {
		if underPrefix(pref, real) || underPrefix(pref, abs) {
			return "", errf(proto.ErrPathDenied, "local path %s is protected", abs)
		}
	}

	// No roots configured: allow any non-protected path. Users who want a
	// narrower policy can set defaults.upload_roots / download_roots.
	if len(roots) == 0 {
		return abs, nil
	}

	for _, root := range roots {
		if withinPath(evalExisting(root), real) || withinPath(evalExisting(root), abs) {
			return abs, nil
		}
	}
	return "", errf(proto.ErrPathDenied,
		"local path %s is outside the allowed roots (%s); adjust defaults.upload_roots / download_roots",
		abs, strings.Join(roots, ", "))
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// evalExisting resolves symlinks for the longest existing prefix of p so that
// a symlink cannot be used to hop out of an allowed root.
func evalExisting(p string) string {
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	base := filepath.Base(p)
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	return filepath.Join(evalExisting(dir), base)
}

// underPrefix reports whether target is base itself, or sits under a name
// that extends base with a dot (audit.log -> audit.log.2027...). A sibling
// that merely shares the first letters (audit.log2) is not matched.
func underPrefix(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	t, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	return t == b || strings.HasPrefix(t, b+".") || strings.HasPrefix(t, b+string(filepath.Separator))
}

func withinPath(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	t, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
