//go:build !windows

package xfer

import (
	"os"
	"sync"
	"syscall"
)

var umaskMu sync.Mutex

// withUmask reports the process umask. Reading it means setting it, so the
// change is held under a lock and put straight back; it runs once per new
// file at most, and a session transfers one thing at a time.
func withUmask() os.FileMode {
	umaskMu.Lock()
	defer umaskMu.Unlock()
	m := syscall.Umask(0)
	syscall.Umask(m)
	return os.FileMode(m)
}

// newFileMode is what a new file gets: the source's mode, filtered by umask,
// as cp does.
func newFileMode(src os.FileMode) os.FileMode {
	return src &^ withUmask()
}
