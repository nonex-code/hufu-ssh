//go:build !windows

package localshell

import (
	"os"
	"os/exec"
	"path/filepath"
)

// command returns the program to run and its arguments, with args[0] what the
// program sees as its name: the user's shell as a login shell ("-zsh") when
// cmd is empty, as the terminal widget starts it.
func command(cmd []string) (path string, args []string, err error) {
	if len(cmd) > 0 {
		path, err = exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, cmd, nil
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return shell, []string{"-" + filepath.Base(shell)}, nil
}
