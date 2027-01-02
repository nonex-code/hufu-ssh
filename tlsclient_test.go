package main

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// A tls:// endpoint is never autostarted: only the local IPC endpoint has an
// agent this process may start (and a local human to unlock it).
func TestTLSEndpointNeverAutostarts(t *testing.T) {
	ep := ipc.FromAddr("tls://127.0.0.1:1")
	start := time.Now()
	if err := ensureAgent(context.Background(), ep); err != nil {
		t.Fatalf("ensureAgent on a tls endpoint: %v (must be a no-op, not a spawn)", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("ensureAgent(tls) took %s: it must not try to start anything", d)
	}
}

// A server that answers and refuses our device (pin mismatch here) is an auth
// failure — code auth_failed, exit 2 — never "the daemon is down" (exit 6), and
// the CLI must not sit in an autostart wait for it.
func TestTLSPinMismatchIsAuthNotDaemonDown(t *testing.T) {
	_, srvKey, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := serverauth.NewIdentity(srvKey, "hufu-ssh", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := id.TLSCertificate()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequestClientCert,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
			}(c)
		}
	}()

	// Client state pins a different server key.
	dir := t.TempDir()
	_, devKey, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := serverauth.SaveServerKey(pairing.DeviceKeyPath(dir), devKey); err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := serverauth.NewIdentity(otherKey, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := pairing.UpsertServer(dir, pairing.Server{
		Addr: addr, Pin: serverauth.FormatPin(other.Pin()), DeviceID: "d1",
		DeviceName: "t", Kind: "desktop", Caps: []string{"read"}, PairedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUFU_STATE_DIR", dir)

	start := time.Now()
	resp := callAgent(context.Background(), ipc.FromAddr("tls://"+addr), proto.Request{Op: proto.OpHosts})
	if resp.Error == nil || resp.Error.Code != proto.ErrAuth {
		t.Fatalf("error = %+v, want code %q", resp.Error, proto.ErrAuth)
	}
	if got := resp.ExitCodeFor(); got != proto.ExitConnect {
		t.Fatalf("exit code = %d, want %d (auth)", got, proto.ExitConnect)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("callAgent took %s: a refused handshake must not wait on autostart/handover", d)
	}
	if resp.OK {
		t.Fatal("a refused request must not be reported as ok")
	}
}
