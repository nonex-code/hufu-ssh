package daemon

import (
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestParseShellProbe(t *testing.T) {
	shell, osName := parseShellProbe("/bin/bash|Linux\n")
	if shell != "/bin/bash" || osName != "Linux" {
		t.Fatalf("probe = %q / %q", shell, osName)
	}
	if shell, _ := parseShellProbe("hello"); shell != "" {
		t.Fatalf("a command that did not run it must not count: %q", shell)
	}
}

// The init line (issue #18): it is written while the PTY has echo off, so no
// part of it may show on the screen; it must turn echo back on for the human,
// remove its own history entry, add the alias, and clear the prompt row it was
// read at so the next prompt is drawn there.
func TestSessionInitFor(t *testing.T) {
	line := sessionInitFor("/bin/bash", "Linux")
	for _, want := range []string{
		"stty echo", "history -d $HISTCMD", initMarker, "alias ls", "--color=auto", "printf '\\033[1A\\033[2K'",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("bash init missing %q: %q", want, line)
		}
	}
	if !strings.HasSuffix(line, "\n") {
		t.Fatalf("the init must be a whole line: %q", line)
	}
	if n := strings.Count(line, "\n"); n != 1 {
		t.Fatalf("the init must be one line, got %d newlines: %q", n, line)
	}
	// Echo comes back before anything else can fail: a human who cannot see
	// what they type is worse than a shell without the alias.
	if !strings.HasPrefix(line, "stty echo") {
		t.Fatalf("echo is not turned back on first: %q", line)
	}
	// The PTY is in canonical mode when the line is written: a control
	// character in it would be read as an editing key (or a signal) instead
	// of text, and the line would not run.
	if i := strings.IndexAny(line, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\r\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1c\x1d\x1e\x1f"); i >= 0 {
		t.Fatalf("the init carries control character %q: %q", line[i], line)
	}
	// The clear must not jump further than the one prompt row it was read at,
	// and it must not carry the \\r the old line had (the row is already at
	// column zero after the clear, and a carriage return is not needed).
	if strings.Contains(line, "printf '\\r") {
		t.Fatalf("the init still prints a carriage return: %q", line)
	}
	// No prompt-width guesswork: the line clears exactly one row, the prompt
	// row, because nothing of the line itself was ever painted.
	if strings.Count(line, "\\033[1A") != 1 {
		t.Fatalf("the init must move up exactly once: %q", line)
	}

	if got := sessionInitFor("/bin/bash", "Darwin"); !strings.Contains(got, "ls -G") {
		t.Fatalf("BSD ls takes -G: %q", got)
	}
	if strings.Contains(sessionInitFor("/bin/bash", "Linux"), "-G") {
		t.Fatal("GNU ls takes --color, not -G")
	}
	if got := sessionInitFor("/usr/local/bin/bash", "FreeBSD"); !strings.Contains(got, "ls -G") {
		t.Fatalf("bash on FreeBSD takes -G: %q", got)
	}

	// Shells this line cannot be made invisible and clean in are left alone
	// (zsh's zle redraws its buffer whatever the PTY's echo flag, and the
	// plain shells have no line editor that would leave a fresh row).
	for _, shell := range []string{"", "/bin/zsh", "/bin/sh", "/bin/dash", "/bin/ksh", "/usr/bin/fish", "/usr/bin/pwsh", "/usr/bin/nu", `C:\Windows\cmd.exe`} {
		if got := sessionInitFor(shell, "Linux"); got != "" {
			t.Fatalf("%q should not be initialised: %q", shell, got)
		}
	}
}

// Echo is off on the PTY exactly when an init line goes into it: with the line
// the shell's readline would otherwise paint it (issue #18), without one the
// ordinary terminal keeps echo on.
func TestShellPTYModesEcho(t *testing.T) {
	if got := shellPTYModes("")[ssh.ECHO]; got != 1 {
		t.Fatalf("no init line: echo = %d, want 1", got)
	}
	init := sessionInitFor("/bin/bash", "Linux")
	modes := shellPTYModes(init)
	if got := modes[ssh.ECHO]; got != 0 {
		t.Fatalf("with an init line: echo = %d, want 0", got)
	}
	if modes[ssh.TTY_OP_ISPEED] != 14400 || modes[ssh.TTY_OP_OSPEED] != 14400 {
		t.Fatalf("pty speeds changed: %v", modes)
	}
	// The line itself is what turns echo back on, and it does so first.
	if !strings.HasPrefix(init, "stty echo") {
		t.Fatalf("nothing gives echo back: %q", init)
	}
}
