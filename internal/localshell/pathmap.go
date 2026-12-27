package localshell

import (
	"os"
	"path/filepath"
	"strings"
)

// POSIX reports whether the shell takes commands written in the POSIX shell
// language (printf, $PWD, case … esac and the rest). A local tab's commands
// are answered by the window itself and read the shell's own view of the
// filesystem, so this is what says whether the one-line probe can be typed
// into the shell at all: a shell that is not POSIX (cmd and PowerShell on
// Windows, fish, nu, elvish, xonsh or tcsh elsewhere) would print a syntax
// error instead of an answer, and a relative path then says why instead of
// hanging on a question the shell cannot answer.
//
// The list is what is POSIX, not what is not: a shell added to the menu
// tomorrow (or named in HUFU_LOCAL_SHELLS) is not probed until it is known to
// read the probe, and an absolute path never needs a probe anyway.
func (sh Shell) POSIX() bool {
	if len(sh.Command) == 0 {
		// The platform's own default shell: $SHELL on Unix, PowerShell on
		// Windows.
		if isWindows() {
			return false
		}
		shell := strings.TrimSpace(os.Getenv("SHELL"))
		if shell == "" {
			// /bin/sh is the fallback, which is POSIX.
			return true
		}
		return posixShell(filepath.Base(shell))
	}
	return posixShell(filepath.Base(sh.Command[0]))
}

// posixShell reports whether a shell's file name is one that speaks POSIX sh.
// wsl is on the list because the Windows launcher starts a Linux shell inside,
// which does.
func posixShell(base string) bool {
	switch strings.ToLower(strings.TrimSuffix(base, ".exe")) {
	case "sh", "bash", "zsh", "dash", "ash", "ksh", "ksh93", "mksh", "pdksh", "psh", "posh", "yash", "busybox", "wsl":
		return true
	}
	return false
}
