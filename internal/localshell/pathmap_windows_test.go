//go:build windows

package localshell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Git Bash tab writes /c/... and /tmp/...: the window reads those files
// through the Windows paths they name.
func TestLocalPathMSYS(t *testing.T) {
	sh := Shell{Key: "gitbash", Label: "Git Bash", Command: []string{`C:\Program Files\Git\bin\bash.exe`}}
	cases := map[string]string{
		`/c/Users/me/AGENTS.md`: `C:\Users\me\AGENTS.md`,
		`/d/x`:                  `D:\x`,
		`/c`:                    `C:\`,
		`/tmp`:                  os.TempDir(),
		`/tmp/a/b`:              filepath.Join(os.TempDir(), "a", "b"),
		`C:\already\windows`:    `C:\already\windows`,
		`\\server\share\f`:      `\\server\share\f`,
	}
	for in, want := range cases {
		got, err := sh.LocalPath(in)
		if err != nil {
			t.Fatalf("LocalPath(%q) = %v", in, err)
		}
		// Exactly: a drive letter is uppercased, so a mapping that kept the
		// lowercase /c it was given would be a different Windows path.
		if got != want {
			t.Fatalf("LocalPath(%q) = %q, want %q", in, got, want)
		}
	}
	// A path that names nothing of this machine is an error, never a silent
	// miss that would read the wrong file.
	if got, err := sh.LocalPath("/usr/bin/env"); err == nil {
		t.Fatalf("LocalPath(/usr/bin/env) = %q, want an error", got)
	}
}

// A WSL tab's filesystem is the distro's, reached through the \\wsl.localhost
// share (or \\wsl$ on builds that only have that one); the distribution comes
// from the shell's own command line (-d), and a path with no distribution to
// reach is refused.
func TestLocalPathWSL(t *testing.T) {
	origVisible := wslShareVisible
	t.Cleanup(func() {
		wslShareVisible = origVisible
		wslRoots.Delete("Ubuntu")
		wslRoots.Delete("Debian")
	})
	// Only the newer share answers here; it is the one that must be used.
	wslRoots.Delete("Ubuntu")
	wslShareVisible = func(root string) bool { return strings.HasPrefix(root, `\\wsl.localhost\`) }

	sh := Shell{Key: "wsl:Ubuntu", Label: "WSL · Ubuntu", Command: []string{"wsl.exe", "-d", "Ubuntu"}}
	got, err := sh.LocalPath("/home/dev/workspace/AGENTS.md")
	if err != nil {
		t.Fatalf("LocalPath: %v", err)
	}
	if want := `\\wsl.localhost\Ubuntu\home\dev\workspace\AGENTS.md`; got != want {
		t.Fatalf("LocalPath = %q, want %q", got, want)
	}
	// A relative path cannot be a file of this machine: the shell's cwd is
	// inside the distro, which no Windows path names on its own.
	if _, err := sh.LocalPath("AGENTS.md"); err == nil {
		t.Fatal("a relative path was mapped, want an error")
	}
	// A Windows path passes through for every shell.
	if got, err := sh.LocalPath(`C:\Users\me\a.txt`); err != nil || got != `C:\Users\me\a.txt` {
		t.Fatalf("Windows path = %q %v", got, err)
	}

	// An older Windows only has \\wsl$\<distro>.
	wslRoots.Delete("Debian")
	wslShareVisible = func(root string) bool { return strings.HasPrefix(root, `\\wsl$\`) }
	old := Shell{Key: "wsl:Debian", Label: "WSL · Debian", Command: []string{"wsl.exe", "--distribution=Debian"}}
	if got, err := old.LocalPath("/srv/x"); err != nil || got != `\\wsl$\Debian\srv\x` {
		t.Fatalf("old share = %q %v", got, err)
	}

	// An unknown distribution is refused, not guessed.
	wslShareVisible = func(string) bool { return false }
	if _, err := wslRoot("Fedora"); err == nil {
		t.Fatal("an unseen distribution must be refused")
	}
	if _, err := wslRoot(""); err == nil {
		t.Fatal("an unknown distribution must be refused")
	}
}

// cmd and PowerShell have no POSIX view: their absolute Windows paths pass
// through, and a POSIX one is refused with a sentence rather than read as
// something else.
func TestLocalPathNativeWindowsShell(t *testing.T) {
	sh := Shell{Key: "pwsh", Label: "PowerShell 7", Command: []string{`C:\Program Files\PowerShell\7\pwsh.exe`}}
	if got, err := sh.LocalPath(`C:\Users\me\AGENTS.md`); err != nil || got != `C:\Users\me\AGENTS.md` {
		t.Fatalf("Windows path = %q %v", got, err)
	}
	if _, err := sh.LocalPath("/home/dev/AGENTS.md"); err == nil {
		t.Fatal("a POSIX path was mapped by a native Windows shell, want an error")
	}
}
