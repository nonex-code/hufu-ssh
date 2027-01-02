package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/vault"
)

// A server given a tls:// endpoint has no local IPC listener: it must not try
// to bind the "host:port" as a socket path (which would leave a stray file
// named after the address in the working directory).
func TestServeWithTLSEndpointCreatesNoSocketFile(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	t.Chdir(work)

	srv, err := servconf.NewServer("test")
	if err != nil {
		t.Fatal(err)
	}
	if err := servconf.SaveServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	key, _, _, err := serverauth.LoadOrGenerateServerKey(servconf.KeyPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	id, err := serverauth.NewIdentity(key, "hufu-ssh", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewDeviceLedger(dir, nil)
	tlsCfg, err := serverauth.ServerTLSConfigPairing(id, ledger.Lookup)
	if err != nil {
		t.Fatal(err)
	}
	vaultPath := filepath.Join(dir, "vault")
	plain, err := config.EmptyPayload()
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Save(vaultPath, plain, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(plain, dir)
	if err != nil {
		t.Fatal(err)
	}
	const addr = "127.0.0.1:7448"
	s, err := New(Options{
		Config: cfg, Endpoint: ipc.FromAddr("tls://" + addr), VaultPath: vaultPath,
		AuditPath: filepath.Join(dir, "audit.log"), OwnVault: true, VaultKey: "correct-horse",
		Network: &NetworkOptions{
			Addr: "127.0.0.1:0", TLS: tlsCfg, Lookup: ledger.Lookup,
			ServerID: srv.ServerID, Schema: srv.Schema, DataDir: dir, Ledger: ledger,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Serve(ctx)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.NetworkAddr() == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if s.NetworkAddr() == "" {
		cancel()
		<-done
		t.Fatal("tls listener never came up")
	}
	cancel()
	s.Shutdown()
	<-done

	if _, err := os.Lstat(filepath.Join(work, addr)); err == nil {
		t.Fatalf("Serve created a socket file named %q in the working directory", addr)
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("Serve left files in the working directory: %v", names)
	}
}
