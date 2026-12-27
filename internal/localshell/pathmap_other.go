//go:build !windows

package localshell

// isWindows reports whether this process runs on Windows.
func isWindows() bool { return false }

// LocalPath maps a path as the shell writes it to a path of this machine's
// filesystem: on Unix the shell's paths are this machine's paths, unchanged.
func (sh Shell) LocalPath(p string) (string, error) { return p, nil }
