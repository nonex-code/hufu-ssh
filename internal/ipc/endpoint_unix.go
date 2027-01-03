//go:build !windows && !js

package ipc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const defaultNetwork = "unix"

func defaultEndpoint() (Endpoint, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	base := filepath.Join(dir, fmt.Sprintf("hufu-ssh-%d", os.Getuid()))
	return Endpoint{Addr: filepath.Join(base, "agent.sock")}, nil
}

// liveProbeTimeout bounds the "is anybody still answering on this socket?" test
// used to tell a stale socket from a live listener. It is short because it only
// runs once, at listen time.
const liveProbeTimeout = 200 * time.Millisecond

func liveListener(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), liveProbeTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func listen(e Endpoint) (net.Listener, error) {
	dir := filepath.Dir(e.Addr)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create runtime dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("secure runtime dir: %w", err)
	}
	// One live server per endpoint (the lock file is named after the socket, so
	// two sockets in the same directory do not refuse each other). The lock is
	// taken before the socket is looked at, so two servers racing for the same
	// endpoint cannot both conclude the other one is gone.
	release, err := acquireEndpointLock(e.Addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", e.Addr, err)
	}
	if fi, err := os.Lstat(e.Addr); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			release()
			return nil, fmt.Errorf("%s exists and is not a socket", e.Addr)
		}
		// A socket somebody still answers on belongs to a live listener:
		// refuse to start instead of stealing it. A socket nobody answers on
		// was left behind by an unclean shutdown, and is safe to replace.
		if liveListener(e.Addr) {
			release()
			return nil, fmt.Errorf("listen on %s: %w", e.Addr, ErrEndpointInUse)
		}
		_ = os.Remove(e.Addr)
	}
	ln, err := net.Listen("unix", e.Addr)
	if err != nil {
		release()
		return nil, err
	}
	if err := os.Chmod(e.Addr, 0o600); err != nil {
		ln.Close()
		release()
		return nil, fmt.Errorf("secure socket: %w", err)
	}
	return &lockedListener{Listener: ln, release: release}, nil
}

// lockedListener holds the endpoint lock for as long as the listener is open.
type lockedListener struct {
	net.Listener
	once    sync.Once
	release func()
}

func (l *lockedListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() {
		if l.release != nil {
			l.release()
		}
	})
	return err
}

func dial(ctx context.Context, e Endpoint) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", e.Addr)
}
