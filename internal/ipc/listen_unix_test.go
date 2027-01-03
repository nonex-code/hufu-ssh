//go:build unix

package ipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// A second server on the same endpoint refuses to start instead of stealing the
// socket from the live one: that is the rule that keeps two processes from
// holding the same vault.
func TestListenRefusesWhileEndpointIsInUse(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("first listen: %v", err)
	}
	defer ln.Close()

	if _, err := ep.Listen(); err == nil {
		t.Fatal("second listen on a live endpoint must fail")
	} else if !errors.Is(err, ErrEndpointInUse) {
		t.Fatalf("error must wrap ErrEndpointInUse, got %v", err)
	}
}

// The lock is held for as long as the listener is open: once it closes, another
// server may take the endpoint (a restart, or the window taking over on purpose).
func TestListenSucceedsAfterTheFirstListenerClosed(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("first listen: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	ln2, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen after close: %v", err)
	}
	_ = ln2.Close()
}

// A socket nobody answers on is left over from an unclean shutdown: it is
// removed and replaced, not treated as a running server. (This is the common
// case after a crash or a reboot.)
func TestListenReplacesAStaleSocket(t *testing.T) {
	ep := testEndpoint(t)
	addr, err := net.ResolveUnixAddr("unix", ep.Addr)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatalf("raw listen: %v", err)
	}
	raw.SetUnlinkOnClose(false) // leave the file behind, as a crash would
	if err := raw.Close(); err != nil {
		t.Fatalf("raw close: %v", err)
	}
	if _, err := os.Lstat(ep.Addr); err != nil {
		t.Fatalf("stale socket not there: %v", err)
	}

	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen over a stale socket: %v", err)
	}
	_ = ln.Close()
}

// A plain file in the socket's place is still refused: the endpoint must never
// delete a file that is not a socket.
func TestListenRefusesANonSocketAtTheEndpoint(t *testing.T) {
	ep := testEndpoint(t)
	if err := os.MkdirAll(filepath.Dir(ep.Addr), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ep.Addr, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ep.Listen(); err == nil {
		t.Fatal("listen must refuse a non-socket file at the endpoint")
	}
	if _, err := os.Lstat(ep.Addr); err != nil {
		t.Fatalf("the file must be left alone: %v", err)
	}
}

// The single-instance lock belongs to the endpoint, not to its directory: two
// different sockets in one directory are two endpoints and must both be able
// to listen (W8-J1). Before, a directory-level agent.lock refused the second.
func TestTwoEndpointsInOneDirectoryBothListen(t *testing.T) {
	dir := t.TempDir()
	a := FromAddr(filepath.Join(dir, "a.sock"))
	b := FromAddr(filepath.Join(dir, "b.sock"))
	la, err := a.Listen()
	if err != nil {
		t.Fatalf("listen on a: %v", err)
	}
	defer la.Close()
	lb, err := b.Listen()
	if err != nil {
		t.Fatalf("listen on b in the same directory as a: %v", err)
	}
	defer lb.Close()
	for _, p := range []string{a.Addr + ".lock", b.Addr + ".lock"} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("lock file %s: %v", p, err)
		}
	}
	// The same endpoint still refuses a second server.
	if _, err := a.Listen(); err == nil || !errors.Is(err, ErrEndpointInUse) {
		t.Fatalf("second listen on a = %v, want ErrEndpointInUse", err)
	}
}
