//go:build unix

package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// A socket that is unlinked and re-bound by another process (an older hufu-ssh
// window, say) must not go unnoticed: the server writes an audit record and
// stops listening, instead of sharing the vault with a second writer forever.
func TestEndpointGuardNoticesATakenOverSocket(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "audit.log")
	ep := ipc.FromAddr(filepath.Join(dir, "run", "agent.sock"))
	srv, err := daemon.New(daemon.Options{
		Config:        cfg,
		Endpoint:      ep,
		VaultPath:     filepath.Join(dir, "vault"),
		AuditPath:     auditPath,
		Logger:        log.New(io.Discard, "", 0),
		EndpointGuard: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		srv.Shutdown()
	})

	waitFor(t, 3*time.Second, func() bool {
		_, err := os.Lstat(ep.Addr)
		return err == nil
	}, "endpoint socket to appear")

	// Take the endpoint over the way an older build does: remove the socket
	// file and bind a new listener at the same path.
	if err := os.Remove(ep.Addr); err != nil {
		t.Fatalf("remove socket: %v", err)
	}
	other, err := net.Listen("unix", ep.Addr)
	if err != nil {
		t.Fatalf("rebind endpoint: %v", err)
	}
	defer other.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop after its endpoint was taken over")
	}

	var found bool
	f, err := os.Open(auditPath)
	if err != nil {
		t.Fatalf("audit log: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e struct {
			Op     string `json:"op"`
			Actor  string `json:"actor"`
			Source string `json:"source"`
			OK     bool   `json:"ok"`
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue
		}
		if e.Op == "endpoint_stolen" {
			found = true
			if e.Actor != "system" || e.OK {
				t.Fatalf("endpoint_stolen record = %+v, want actor=system ok=false", e)
			}
		}
	}
	if !found {
		t.Fatal("audit log has no endpoint_stolen record")
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
