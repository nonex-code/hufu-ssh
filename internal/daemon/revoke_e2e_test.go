package daemon

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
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

// Revoking a device edits server.json; the ledger re-reads it on every
// handshake, so the revoked device is refused on its very next connection —
// without restarting the server.
func TestRevokedDeviceRefusedWithoutRestart(t *testing.T) {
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
		Addr: "127.0.0.1:0", TLS: tlsCfg, Lookup: ledger.Lookup,
		ServerID: srv.ServerID, Schema: srv.Schema, DataDir: dir, Ledger: ledger,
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
		_ = s.Serve(ctx)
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

	// Pair a device.
	const secret = "REVOKE-TEST-SECRET"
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
	if err := json.Unmarshal(line, &rep); err != nil || !rep.OK {
		t.Fatalf("pair reply %q: %v", line, err)
	}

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

	ep := ipc.FromAddr("tls://" + addr)
	call := func() (proto.Response, error) {
		cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer ccancel()
		return ipc.RoundTrip(cctx, ep, proto.Request{Op: proto.OpHosts})
	}
	if resp, err := call(); err != nil || !resp.OK {
		t.Fatalf("paired device must be accepted: %+v err=%v", resp, err)
	}

	// Revoke it in server.json, exactly as "hufu-ssh server device revoke" does.
	load, err := servconf.LoadServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if load.Server == nil || len(load.Server.Devices) == 0 {
		t.Fatal("server.json holds no device to revoke")
	}
	for i := range load.Server.Devices {
		load.Server.Devices[i].Revoked = true
	}
	if err := servconf.SaveServer(dir, load.Server); err != nil {
		t.Fatal(err)
	}

	// No restart: the very next handshake is refused as an auth failure.
	if _, err := call(); err == nil {
		t.Fatal("a revoked device must be refused on its next connection")
	} else if !errors.Is(err, ipc.ErrAuthFailed) {
		t.Fatalf("revoked device error = %v, want ErrAuthFailed", err)
	}
}
