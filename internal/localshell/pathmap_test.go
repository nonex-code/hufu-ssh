package localshell

import (
	"runtime"
	"testing"
)

// POSIX is what says whether the shell-scripted probe can be typed into a
// shell at all: cmd, PowerShell, fish, nu, elvish, xonsh and tcsh do not speak
// POSIX sh, and the local commands say why instead of typing a probe that
// would only be a syntax error to them.
func TestPOSIX(t *testing.T) {
	cases := []struct {
		sh   Shell
		want bool
	}{
		{Shell{Key: "cmd", Command: []string{`C:\Windows\System32\cmd.exe`}}, false},
		{Shell{Key: "powershell", Command: []string{"powershell.exe"}}, false},
		{Shell{Key: "pwsh", Command: []string{`C:\Program Files\PowerShell\7\pwsh.exe`}}, false},
		{Shell{Key: "gitbash", Command: []string{`C:\Program Files\Git\bin\bash.exe`}}, true},
		{Shell{Key: "wsl:Ubuntu", Command: []string{"wsl.exe", "-d", "Ubuntu"}}, true},
		{Shell{Key: "bash", Command: []string{"/bin/bash"}}, true},
		{Shell{Key: "zsh", Command: []string{"/bin/zsh"}}, true},
		{Shell{Key: "sh", Command: []string{"/bin/sh"}}, true},
		{Shell{Key: "dash", Command: []string{"/bin/dash"}}, true},
		{Shell{Key: "ksh", Command: []string{"/bin/ksh"}}, true},
		{Shell{Key: "fish", Command: []string{"/usr/bin/fish"}}, false},
		{Shell{Key: "tcsh", Command: []string{"/bin/tcsh"}}, false},
		{Shell{Key: "nu", Command: []string{"/usr/bin/nu"}}, false},
		{Shell{Key: "elvish", Command: []string{"/usr/bin/elvish"}}, false},
		{Shell{Key: "xonsh", Command: []string{"/usr/bin/xonsh"}}, false},
		// HUFU_LOCAL_SHELLS can name anything: only a known POSIX shell is probed.
		{Shell{Key: "env:My shell:0", Command: []string{"/opt/mysh", "-l"}}, false},
		{Shell{Key: "env:fish:1", Command: []string{"/usr/local/bin/fish"}}, false},
	}
	for _, tc := range cases {
		if got := tc.sh.POSIX(); got != tc.want {
			t.Errorf("%+v: POSIX() = %v, want %v", tc.sh, got, tc.want)
		}
	}
}

// The default shell is picked by the platform, not by an empty Command: on
// Unix $SHELL may well be fish or tcsh, and the probe must not be typed into
// it. With no $SHELL at all the fallback is /bin/sh, which is POSIX.
func TestPOSIXDefaultShell(t *testing.T) {
	sh := Shell{Key: "default", Label: "登录 shell"}
	if runtime.GOOS == "windows" {
		// The default on Windows is PowerShell.
		t.Setenv("SHELL", "/usr/bin/bash")
		if sh.POSIX() {
			t.Fatal("the default Windows shell is PowerShell, not POSIX")
		}
		return
	}
	t.Setenv("SHELL", "/usr/bin/fish")
	if sh.POSIX() {
		t.Fatal("$SHELL=fish was taken as POSIX: the probe would be a syntax error")
	}
	t.Setenv("SHELL", "/bin/tcsh")
	if sh.POSIX() {
		t.Fatal("$SHELL=tcsh was taken as POSIX")
	}
	t.Setenv("SHELL", "/bin/bash")
	if !sh.POSIX() {
		t.Fatal("$SHELL=bash was not taken as POSIX")
	}
	t.Setenv("SHELL", "")
	if !sh.POSIX() {
		t.Fatal("with no $SHELL the fallback /bin/sh is POSIX")
	}
}
