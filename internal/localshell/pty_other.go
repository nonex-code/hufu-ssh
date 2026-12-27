//go:build !darwin && !linux && !windows

package localshell

import "errors"

// ptyOptions are what the platform start takes: the program already resolved.
type ptyOptions struct {
	Path                      string
	Args                      []string
	Dir                       string
	Env                       []string
	Cols, Rows, Width, Height int
}

type sys struct{}

func (p *Pty) start(ptyOptions) error    { return errors.ErrUnsupported }
func (p *Pty) wait() (int, error)        { return 0, errors.ErrUnsupported }
func (p *Pty) Read([]byte) (int, error)  { return 0, errors.ErrUnsupported }
func (p *Pty) Write([]byte) (int, error) { return 0, errors.ErrUnsupported }
func (p *Pty) resize(int, int) error     { return errors.ErrUnsupported }
func (p *Pty) Pid() int                  { return 0 }
func (p *Pty) Close() error              { return nil }
