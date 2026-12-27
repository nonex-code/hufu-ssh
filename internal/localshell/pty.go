package localshell

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
)

// ErrClosed is returned by Write and Resize after Close.
var ErrClosed = errors.New("localshell: pty closed")

// PtyOptions describe a shell to start in a pseudo-terminal of this machine.
type PtyOptions struct {
	// Command is the shell and its arguments, as Shell.Command: empty starts
	// the platform's login shell ($SHELL, or PowerShell on Windows).
	Command []string
	// Dir is the working directory: the user's home when empty.
	Dir string
	// Env adds to this process's environment, as "KEY=value".
	Env []string
	// Cols and Rows are the size of the terminal in cells.
	Cols, Rows int
}

// Pty is a shell of this machine running in a pseudo-terminal of our own:
// Read returns its output, Write types into it, and Resize tells it the
// size of the screen.
//
// It exists because a local terminal tab now and then has to be the Conn of
// the terminal widget rather than a Command the widget starts: only a Conn
// can be wrapped by the termcmd layer (internal/gui/termcmd.go), which is
// what lets mdview/xup/xdn be answered here instead of by the shell. The
// widget's own pseudo-terminal is internal to that module, so the window
// starts the shell itself and hands the widget this Conn.
//
// A Pty is io.ReadWriteCloser and tells the size through Resize, which is
// what the terminal widget asks a Conn for by type assertion.
type Pty struct {
	sys
	waitOnce sync.Once
	code     int
	waitErr  error
	exited   chan struct{}
}

// Start starts o.Command in a pseudo-terminal of the given size.
func Start(o PtyOptions) (*Pty, error) {
	if o.Cols <= 0 || o.Rows <= 0 {
		o.Cols, o.Rows = 80, 24
	}
	path, args, err := command(o.Command)
	if err != nil {
		return nil, err
	}
	dir := o.Dir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	p := &Pty{exited: make(chan struct{})}
	if err := p.start(ptyOptions{
		Path: path, Args: args, Dir: dir, Env: environment(o.Env),
		Cols: o.Cols, Rows: o.Rows,
	}); err != nil {
		return nil, err
	}
	go func() {
		p.waitOnce.Do(func() { p.code, p.waitErr = p.wait() })
		close(p.exited)
	}()
	return p, nil
}

// Wait waits for the shell to exit and returns its exit code.
func (p *Pty) Wait() (int, error) {
	<-p.exited
	return p.code, p.waitErr
}

// Resize sets the size of the terminal in cells.
func (p *Pty) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	return p.resize(cols, rows)
}

// environment returns the shell's environment: this process's with the
// terminal's own variables, as the terminal widget sets them for a Command.
func environment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if runtime.GOOS != "windows" && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}
