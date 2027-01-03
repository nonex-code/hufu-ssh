//go:build unix

package ipc

import (
	"errors"
	"os"
	"syscall"
)

// endpointLockPath is the lock file that keeps two servers from sharing one
// endpoint: it is derived from the endpoint itself (<endpoint>.lock) and sits
// next to the socket, in a directory this package already made 0700.
//
// It is per endpoint, not per directory: two different sockets in one
// directory are two endpoints and must not refuse each other (W8-J1). The
// directory-level "agent.lock" of the first cut did refuse them.
func endpointLockPath(addr string) string { return addr + ".lock" }

// acquireEndpointLock takes an exclusive, non-blocking flock on the endpoint's
// lock file and returns the function that gives it back. A second server on
// the same endpoint fails at once with ErrEndpointInUse instead of racing.
func acquireEndpointLock(addr string) (func(), error) {
	path := endpointLockPath(addr)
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
