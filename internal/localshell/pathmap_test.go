package localshell

import "testing"

// POSIX is what says whether a shell-scripted probe can be typed into a shell
// at all: cmd and PowerShell cannot, and the local commands say so instead of
// waiting for an answer that never comes.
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
	}
	for _, tc := range cases {
		if got := tc.sh.POSIX(); got != tc.want {
			t.Errorf("%+v: POSIX() = %v, want %v", tc.sh, got, tc.want)
		}
	}
}
