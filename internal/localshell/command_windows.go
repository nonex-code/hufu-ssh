//go:build windows

package localshell

import (
	"errors"
	"os"
	"os/exec"
)

// command returns the program to run and its arguments, with args[0] what the
// program sees as its name: PowerShell when cmd is empty, as the terminal
// widget starts it.
func command(cmd []string) (path string, args []string, err error) {
	if len(cmd) > 0 {
		path, err = exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, cmd, nil
	}
	for _, name := range []string{"pwsh.exe", "powershell.exe", os.Getenv("COMSPEC"), "cmd.exe"} {
		if p, err := exec.LookPath(name); name != "" && err == nil {
			return p, []string{name}, nil
		}
	}
	return "", nil, errors.New("localshell: no shell found")
}
