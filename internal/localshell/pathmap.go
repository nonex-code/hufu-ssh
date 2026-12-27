package localshell

import (
	"path/filepath"
	"strings"
)

// POSIX reports whether the shell takes commands written in the POSIX shell
// language (printf, $PWD, pipes and the rest). A local tab's commands are
// answered by the window itself and read the shell's own view of the
// filesystem, so this is what says whether a shell scripted line can be sent
// to it at all: cmd and PowerShell cannot, and say so instead of hanging on a
// probe they would only print an error for.
func (sh Shell) POSIX() bool {
	if len(sh.Command) == 0 {
		// The platform's own default shell: /bin/sh and friends on Unix,
		// PowerShell on Windows.
		return !isWindows()
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(sh.Command[0]), ".exe"))
	switch base {
	case "cmd", "powershell", "pwsh":
		return false
	}
	return true
}
