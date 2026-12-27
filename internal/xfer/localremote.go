package xfer

import (
	"errors"
	"io"
	"os"
	"time"
)

// LocalOptions configure a Remote over this machine's own filesystem: the
// "remote" side of a transfer when the terminal runs a shell on this machine
// (a local shell tab), so mdview, xup and xdn work there by the same rules
// instead of not working at all.
type LocalOptions struct {
	// Home is the shell's home directory in the shell's own notation (~ is
	// this); asked only when a path needs it.
	Home func() (string, error)
	// Map turns a path as the shell writes it (a POSIX path in WSL, /c/... in
	// Git Bash, a plain path elsewhere) into a path of this machine's
	// filesystem. Nil leaves paths as they are.
	Map func(string) (string, error)
}

type localRemote struct{ o LocalOptions }

// NewLocalRemote wraps this machine's filesystem as a Remote.
func NewLocalRemote(o LocalOptions) Remote { return &localRemote{o: o} }

func (r *localRemote) at(p string) (string, error) {
	if r.o.Map == nil {
		return p, nil
	}
	return r.o.Map(p)
}

func (r *localRemote) Home() (string, error) {
	if r.o.Home == nil {
		return "", errors.New("没有本机主目录")
	}
	return r.o.Home()
}

func (r *localRemote) Lstat(p string) (FileInfo, error) {
	q, err := r.at(p)
	if err != nil {
		return FileInfo{}, err
	}
	fi, err := os.Lstat(q)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoOf(fi), nil
}

func (r *localRemote) Stat(p string) (FileInfo, error) {
	q, err := r.at(p)
	if err != nil {
		return FileInfo{}, err
	}
	fi, err := os.Stat(q)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoOf(fi), nil
}

func (r *localRemote) ReadDir(p string) ([]FileInfo, error) {
	q, err := r.at(p)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(q)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			continue // vanished between the listing and the stat
		}
		out = append(out, fileInfoOf(fi))
	}
	return out, nil
}

func (r *localRemote) Open(p string) (io.ReadCloser, error) {
	q, err := r.at(p)
	if err != nil {
		return nil, err
	}
	return os.Open(q)
}

// Create makes or truncates p with the given mode. The mode is the part's
// 0600 and the rename carries the real one (Chmod), as uploads do.
func (r *localRemote) Create(p string, mode os.FileMode) (io.WriteCloser, error) {
	q, err := r.at(p)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(q, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
}

func (r *localRemote) Mkdir(p string) error {
	q, err := r.at(p)
	if err != nil {
		return err
	}
	return os.Mkdir(q, 0o755)
}

func (r *localRemote) MkdirAll(p string) error {
	q, err := r.at(p)
	if err != nil {
		return err
	}
	return os.MkdirAll(q, 0o755)
}

func (r *localRemote) Chmod(p string, mode os.FileMode) error {
	q, err := r.at(p)
	if err != nil {
		return err
	}
	return os.Chmod(q, mode)
}

func (r *localRemote) Rename(oldPath, newPath string) error {
	from, err := r.at(oldPath)
	if err != nil {
		return err
	}
	to, err := r.at(newPath)
	if err != nil {
		return err
	}
	return os.Rename(from, to)
}

func (r *localRemote) Remove(p string) error {
	q, err := r.at(p)
	if err != nil {
		return err
	}
	return os.Remove(q)
}

func (r *localRemote) SetMtime(p string, mtime time.Time) error {
	q, err := r.at(p)
	if err != nil {
		return err
	}
	return os.Chtimes(q, mtime, mtime)
}

// RealPath returns p as it is: the paths this Remote is given are already the
// shell's own absolute paths, which is what RealPath answers with.
func (r *localRemote) RealPath(p string) (string, error) { return p, nil }

// Close releases nothing: the filesystem of this machine is not a channel
// opened for one command.
func (r *localRemote) Close() error { return nil }

var _ Remote = (*localRemote)(nil)
