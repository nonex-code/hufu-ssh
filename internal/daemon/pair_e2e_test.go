package daemon

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/vault"
)

// pairTestEndpoint is a local endpoint this test can listen on: a named pipe
// on Windows, a temporary unix socket elsewhere.
func pairTestEndpoint(t *testing.T, dir string) ipc.Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(fmt.Sprintf(`\\.\pipe\hufu-w2a-pair-%d-%d`, os.Getpid(), time.Now().UnixNano()))
	}
	return ipc.FromAddr(filepath.Join(dir, "run", "agent.sock"))
}

// TestPairThenTLSClientConnects runs the whole chain over a real TLS listener:
// a pairing invitation is redeemed over ServerTLSConfigPairing by a device that
// has no certificate yet, and that device then connects with mTLS and is
// recognised as itself — without restarting the server.
func TestPairThenTLSClientConnects(t *testing.T) {
	dir := t.TempDir()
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
	netOpts := &NetworkOptions{
		Addr:         "127.0.0.1:0",
		TLS:          tlsCfg,
		Lookup:       ledger.Lookup,
		ServerID:     srv.ServerID,
		Schema:       srv.Schema,
		RemoteUnlock: false,
		DataDir:      dir,
		Ledger:       ledger,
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
	s, err := New(Options{
		Config: cfg, Endpoint: pairTestEndpoint(t, dir), VaultPath: vaultPath,
		AuditPath: filepath.Join(dir, "audit.log"), Network: netOpts,
		OwnVault: true, VaultKey: "correct-horse",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Serve(ctx); err != nil {
			t.Logf("Serve error: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		s.Shutdown()
		<-done
	})

	var addr string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a := s.NetworkAddr(); a != "" {
			addr = a
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("tls listener never came up")
	}

	const secret = "E2E-PAIR-SECRET"
	if err := pairing.UpsertPending(dir, pairing.Pending{
		Name: "alice-laptop", Kind: "desktop", Caps: []string{"read"},
		SecretSHA: pairing.HashSecret(secret), ExpiresAt: time.Now().Add(time.Minute),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	devPub, devPriv, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, serverauth.PairClientTLSConfig(id.Pin()))
	if err != nil {
		t.Fatalf("pair dial: %v", err)
	}
	req := fmt.Sprintf(`{"op":"pair","device":{"name":"x","pubkey":"ed25519:%s"},"secret":"%s"}`,
		base64.StdEncoding.EncodeToString(devPub), secret)
	if _, err := conn.Write([]byte(req + "\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	_ = conn.Close()
	if err != nil {
		t.Fatalf("read pair reply: %v", err)
	}
	var rep struct {
		OK       bool         `json:"ok"`
		DeviceID string       `json:"device_id"`
		Error    *proto.Error `json:"error"`
	}
	if err := json.Unmarshal(line, &rep); err != nil {
		t.Fatalf("pair reply %q: %v", line, err)
	}
	if !rep.OK || rep.DeviceID == "" {
		t.Fatalf("pair reply = %s", line)
	}

	// The client side of the pairing: its own key plus the server entry.
	clientDir := t.TempDir()
	if err := serverauth.SaveServerKey(pairing.DeviceKeyPath(clientDir), devPriv); err != nil {
		t.Fatal(err)
	}
	if err := pairing.UpsertServer(clientDir, pairing.Server{
		Addr: addr, Pin: id.Fingerprint(), ServerID: srv.ServerID,
		DeviceID: rep.DeviceID, DeviceName: "alice-laptop", Kind: "desktop",
		Caps: []string{"read"}, PairedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUFU_STATE_DIR", clientDir)

	// mTLS with the freshly paired device, no restart in between.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	resp, err := ipc.RoundTrip(ctx2, ipc.FromAddr("tls://"+addr), proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("mTLS RoundTrip after pairing: %v", err)
	}
	if !resp.OK {
		t.Fatalf("hosts after pairing: %+v", resp.Error)
	}
}
