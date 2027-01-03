package daemon

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/vault"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

func newTestServer(t *testing.T, net *NetworkOptions, key string) *Server {
	t.Helper()
	dir := t.TempDir()
	vaultPath := dir + "/vault"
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
	s, err := New(Options{Config: cfg, VaultPath: vaultPath, AuditPath: dir + "/audit.log", Network: net, OwnVault: true, VaultKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	return s
}

// The capability table is fail-closed and the human-only rule is applied on
// top: a machine device may not call unlock or vault_lock even with admin.
func TestMuxGateCaps(t *testing.T) {
	s := newTestServer(t, nil, "")
	human := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(human, "server_info"); perr != nil {
		t.Fatalf("read cap must allow server_info: %+v", perr)
	}
	if perr := s.muxGate(human, "exec"); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("missing exec cap must be blocked, got %+v", perr)
	}
	if perr := s.muxGate(human, "vault_lock"); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("missing admin cap must be blocked, got %+v", perr)
	}
	if perr := s.muxGate(human, "no_such_op"); perr == nil || perr.Code != proto.ErrUnsupported {
		t.Fatalf("unknown op must be refused (fail-closed), got %+v", perr)
	}

	machine := wire.DeviceIdentity{ID: "d2", Kind: wire.DeviceMCP, Caps: []string{"read", "exec", "admin"}}
	if perr := s.muxGate(machine, "vault_lock"); perr == nil || perr.Code != proto.ErrBlocked ||
		!strings.Contains(perr.Message, "human-only") {
		t.Fatalf("a machine device must be refused a human-only op, got %+v", perr)
	}
	if perr := s.muxGate(machine, "exec"); perr != nil {
		t.Fatalf("machine device with exec must pass exec: %+v", perr)
	}
}

// unlock from a network device is refused while the switch is off, refused
// again once the limiter has had enough attempts, and never puts the
// passphrase into the error text. A local IPC connection may always unlock
// (rule a of the one-protocol round): its peer credentials are the
// authentication, so no remote-unlock switch applies.
func TestHandleUnlockGuards(t *testing.T) {
	raw := json.RawMessage(`{"passphrase":"correct-horse"}`)
	noNet := newTestServer(t, nil, "")
	resp := noNet.handleUnlock(wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI}, raw, false)
	if resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("network unlock without the switch must be blocked, got %+v", resp)
	}
	// The same server, same request, on the local transport: allowed.
	if loc := noNet.handleUnlock(localDevice(), raw, true); !loc.OK || loc.Error != nil {
		t.Fatalf("local unlock without a network switch must succeed: %+v", loc.Error)
	}
	if noNet.vaultLocked() {
		t.Fatal("vault must report unlocked after a local unlock")
	}

	netOn := newTestServer(t, &NetworkOptions{RemoteUnlock: true}, "")
	dev := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI}
	ok := netOn.handleUnlock(dev, raw, false)
	if !ok.OK || ok.Error != nil {
		t.Fatalf("unlock with the right passphrase should succeed: %+v", ok.Error)
	}
	if netOn.vaultLocked() {
		t.Fatal("vault must report unlocked after a successful unlock")
	}
	wrong := netOn.handleUnlock(dev, json.RawMessage(`{"passphrase":"nope"}`), false)
	if wrong.Error == nil || wrong.Error.Code != proto.ErrAuth {
		t.Fatalf("wrong passphrase must be ErrAuth, got %+v", wrong)
	}
	if strings.Contains(wrong.Error.Message, "nope") {
		t.Fatal("the error message must never echo the passphrase")
	}
	// The limiter allows five per minute; the sixth is refused without
	// touching the vault.
	for i := 0; i < 6; i++ {
		resp = netOn.handleUnlock(dev, json.RawMessage(`{"passphrase":"nope"}`), false)
	}
	if resp.Error == nil || resp.Error.Code != proto.ErrBlocked || !strings.Contains(resp.Error.Message, "too many") {
		t.Fatalf("expected rate limiting, got %+v", resp.Error)
	}
	if missing := netOn.handleUnlock(dev, json.RawMessage(`{}`), false); missing.Error == nil || missing.Error.Code != proto.ErrUsage {
		t.Fatalf("an unlock without a passphrase must be a usage error, got %+v", missing)
	}
}

// vault_lock drops the key and the catalogue but the server keeps serving:
// server_info still answers (unlocked:false) and other ops are refused with
// ErrLocked. It must not shut the process down.
func TestVaultLockKeepsServing(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	if s.vaultLocked() {
		t.Fatal("a server created with a key starts unlocked")
	}
	dev := localDevice()
	if resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r1", proto.Request{Op: "vault_lock"}, nil); resp.Error != nil {
		t.Fatalf("vault_lock failed: %+v", resp.Error)
	}
	if !s.vaultLocked() {
		t.Fatal("vault must be locked after vault_lock")
	}
	if info := s.serverInfo(dev); info.Unlocked {
		t.Fatal("server_info must report unlocked:false while locked")
	}
	if info := s.serverInfo(dev); info.Proto != wire.Proto || info.MinProto != wire.MinProto || len(info.Device.Caps) != len(serverauth.AllCaps) {
		t.Fatalf("unexpected server_info: %+v", info)
	}
	resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r2", proto.Request{Op: proto.OpHosts}, nil)
	if resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("hosts while locked must be ErrLocked, got %+v", resp)
	}
	// Still serving: the server's closed channel is untouched.
	select {
	case <-s.closed:
		t.Fatal("vault_lock must not stop the server")
	default:
	}
}

// A legacy (proto 1) request is refused on a network transport: it never
// reaches dispatch there, while the same shift on a local socket is served.
func TestLegacyRefusedOnNetworkTransport(t *testing.T) {
	s := newTestServer(t, nil, "")
	for _, tc := range []struct {
		transport string
		allowed   bool
	}{
		{"tls", false},
		{"unix", true},
	} {
		client, server := net.Pipe()
		go s.serveConn(server, tc.transport)
		_, _ = client.Write([]byte(`{"op":"hosts"}` + "\n"))
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
		frame, err := wire.NewReader(client).Next()
		if tc.allowed {
			if err != nil {
				t.Fatalf("%s: legacy request should be answered: %v", tc.transport, err)
			}
			if frame.Kind != wire.KindLegacy {
				t.Fatalf("%s: unexpected frame %q", tc.transport, frame.Kind)
			}
		} else if err == nil {
			t.Fatalf("%s: a legacy request must not be answered on a network transport", tc.transport)
		}
		_ = client.Close()
	}
}

// A locked vault answers ErrLocked, and that code maps onto exit 2 (the
// unlock/connect class in proto.ExitCodeFor) — not 5 (blocked) and not 1.
func TestLockedRefusalExitCode(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	dev := localDevice()
	if resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r1", proto.Request{Op: "vault_lock"}, nil); resp.Error != nil {
		t.Fatalf("vault_lock: %+v", resp.Error)
	}
	resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r2", proto.Request{Op: proto.OpHosts}, nil)
	if resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("want ErrLocked, got %+v", resp)
	}
	if got := resp.ExitCodeFor(); got != proto.ExitConnect {
		t.Fatalf("ErrLocked maps to exit %d, want %d (ExitConnect)", got, proto.ExitConnect)
	}
}

// The capability table is internal/opcap's: a removed op is refused, and a
// subscription topic is checked against its own capability.
func TestOpcapGates(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	dev := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(dev, "lock"); perr == nil || perr.Code != proto.ErrUnsupported {
		t.Fatalf("removed op lock must be refused, got %+v", perr)
	}
	if perr := subscribeGate(dev, []string{"approvals"}); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("subscribing to approvals needs approve, got %+v", perr)
	}
	if perr := subscribeGate(dev, []string{"alerts"}); perr != nil {
		t.Fatalf("read may subscribe to alerts: %+v", perr)
	}
	if perr := subscribeGate(dev, []string{"nope"}); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("an unknown topic must be refused (fail closed), got %+v", perr)
	}
	resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "sub-1", proto.Request{Op: "subscribe"},
		json.RawMessage(`{"topics":["alerts"]}`))
	if resp.Error != nil || !resp.OK {
		t.Fatalf("subscribe on the mux path: %+v", resp)
	}
	s.bus.dropSub("sub-1")
}
