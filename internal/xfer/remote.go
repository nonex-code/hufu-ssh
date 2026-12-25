package xfer

import (
	"io"
	"os"
	"time"

	"github.com/pkg/sftp"
)

// FileInfo is what the transfer commands need to know about one entry, on
// either side.
type FileInfo struct {
	Name    string
	Size    int64
	Mode    os.FileMode
	Mtime   time.Time
	IsDir   bool
	IsLink  bool
	Special bool // FIFO, socket or device: never transferred
}

// fileInfoOf folds an os.FileInfo into the few facts the rules use.
func fileInfoOf(fi os.FileInfo) FileInfo {
	m := fi.Mode()
	return FileInfo{
		Name:    fi.Name(),
		Size:    fi.Size(),
		Mode:    m,
		Mtime:   fi.ModTime(),
		IsDir:   m.IsDir(),
		IsLink:  m&os.ModeSymlink != 0,
		Special: m&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0,
	}
}

// Remote is the remote side of a transfer: the SFTP channel on the session's
// own connection, behind an interface so the rules can be tested without one.
type Remote interface {
	Home() (string, error)
	Lstat(p string) (FileInfo, error)
	Stat(p string) (FileInfo, error)
	ReadDir(p string) ([]FileInfo, error)
	Open(p string) (io.ReadCloser, error)
	// Create makes or truncates p with the given mode: uploads write a .part
	// through it before renaming into place.
	Create(p string, mode os.FileMode) (io.WriteCloser, error)
	Mkdir(p string) error
	MkdirAll(p string) error
	Chmod(p string, mode os.FileMode) error
	Rename(oldPath, newPath string) error
	Remove(p string) error
	SetMtime(p string, mtime time.Time) error
	RealPath(p string) (string, error)
	// Close releases the channel: one is opened per command run.
	Close() error
}

// sftpRemote is the Remote a session's SFTP channel gives.
type sftpRemote struct{ sc *sftp.Client }

// NewSFTPRemote wraps an SFTP client (the shell's own channel) as a Remote.
func NewSFTPRemote(sc *sftp.Client) Remote { return &sftpRemote{sc: sc} }

func (r *sftpRemote) Home() (string, error) { return r.sc.RealPath(".") }

func (r *sftpRemote) Lstat(p string) (FileInfo, error) {
	fi, err := r.sc.Lstat(p)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoOf(fi), nil
}

func (r *sftpRemote) Stat(p string) (FileInfo, error) {
	fi, err := r.sc.Stat(p)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoOf(fi), nil
}

func (r *sftpRemote) ReadDir(p string) ([]FileInfo, error) {
	entries, err := r.sc.ReadDir(p)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, fileInfoOf(e))
	}
	return out, nil
}

func (r *sftpRemote) Open(p string) (io.ReadCloser, error) { return r.sc.Open(p) }

func (r *sftpRemote) Mkdir(p string) error { return r.sc.Mkdir(p) }

func (r *sftpRemote) MkdirAll(p string) error { return r.sc.MkdirAll(p) }

func (r *sftpRemote) SetMtime(p string, mtime time.Time) error { return r.sc.Chtimes(p, mtime, mtime) }

func (r *sftpRemote) RealPath(p string) (string, error) { return r.sc.RealPath(p) }

func (r *sftpRemote) Create(p string, mode os.FileMode) (io.WriteCloser, error) {
	return r.sc.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}

func (r *sftpRemote) Chmod(p string, mode os.FileMode) error { return r.sc.Chmod(p, mode) }

func (r *sftpRemote) Rename(oldPath, newPath string) error { return r.sc.Rename(oldPath, newPath) }

func (r *sftpRemote) Remove(p string) error { return r.sc.Remove(p) }

func (r *sftpRemote) Close() error { return r.sc.Close() }
