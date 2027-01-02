//go:build unix

package ipc

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// EndpointLockName is the lock file that keeps two servers from sharing one
// endpoint directory. It sits next to the socket, in a directory this package
// already made 0700.
const EndpointLockName = "agent.lock"

// acquireEndpointLock takes an exclusive, non-blocking flock on the endpoint's
// lock file and returns the function that gives it back. A second server on
// the same endpoint fails at once with ErrEndpointInUse instead of racing.
func acquireEndpointLock(addr string) (func(), error) {
	path := filepath.Join(filepath.Dir(addr), EndpointLockName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrEndpointInUse
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
