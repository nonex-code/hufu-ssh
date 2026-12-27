//go:build darwin || linux

// Adapted from the terminal widget's own pseudo-terminal
// (github.com/egoist/mygo plugins/terminal/internal/pty, MIT License,
// Copyright (c) 2026 MyGo contributors): that package is internal to the
// module and cannot be imported here, and a local tab needs a Conn of its own
// to be wrapped by the termcmd layer.

package localshell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// ptyOptions are what the platform start takes: the program already resolved.
type ptyOptions struct {
	Path                      string
	Args                      []string
	Dir                       string
	Env                       []string
	Cols, Rows, Width, Height int
}

type sys struct {
	master *os.File
	cmd    *exec.Cmd
}

func (p *Pty) start(o ptyOptions) error {
	master, slaveName, err := openMaster()
	if err != nil {
		return err
	}
	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return fmt.Errorf("localshell: opening %s: %w", slaveName, err)
	}
	defer slave.Close() // the child has its own copies
	if err := setSize(master, o.Cols, o.Rows, o.Width, o.Height); err != nil {
		master.Close()
		return err
	}
	cmd := &exec.Cmd{Path: o.Path, Args: o.Args, Dir: o.Dir, Env: o.Env, Stdin: slave, Stdout: slave, Stderr: slave}
	// A session of its own, whose controlling terminal is the slave (the
	// child's descriptor 0), so that the terminal's signals reach the
	// process group in the foreground.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		return err
	}
	p.master, p.cmd = master, cmd
	return nil
}

func (p *Pty) wait() (int, error) {
	err := p.cmd.Wait()
	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		if ws, ok := e.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return e.ExitCode(), nil
	}
	return 0, err
}

// Read reads the output of the shell; it returns io.EOF once no process has
// the terminal open any more, or after Close.
func (p *Pty) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil && n == 0 {
		// Linux reports EIO when the last process with the terminal open
		// closes it.
		if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) {
			err = io.EOF
		}
	}
	return n, err
}

// Write types b into the terminal.
func (p *Pty) Write(b []byte) (int, error) {
	n, err := p.master.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = ErrClosed
	}
	return n, err
}

// resize sets the size of the terminal, which sends the shell SIGWINCH.
func (p *Pty) resize(cols, rows int) error {
	return setSize(p.master, cols, rows, 0, 0)
}

// Pid returns the shell's process ID.
func (p *Pty) Pid() int { return p.cmd.Process.Pid }

// Close closes the terminal, which hangs up the processes that have it: they
// get SIGHUP. It does not wait for them to exit.
func (p *Pty) Close() error { return p.master.Close() }

func setSize(f *os.File, cols, rows, width, height int) error {
	ws := struct{ row, col, xpixel, ypixel uint16 }{clamp(rows), clamp(cols), clamp(width), clamp(height)}
	return ioctl(f, syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
}

func clamp(v int) uint16 { return uint16(max(0, min(v, 0xFFFF))) }

// ioctl calls ioctl on f with a pointer, which it converts in the system
// call, so that what it points to stays put meanwhile.
func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	c, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	err = c.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	})
	if err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}
