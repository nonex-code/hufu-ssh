package daemon

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// A pairing request redeems the one-time invitation issued by "server pair",
// writes the device into server.json, and makes its key resolvable at once.
func TestPairDeviceRedeemsPending(t *testing.T) {
	dir := t.TempDir()
	srv, err := servconf.NewServer("test")
	if err != nil {
		t.Fatal(err)
	}
	if err := servconf.SaveServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	const secret = "TEST-SECRET-FRAGMENT"
	if err := pairing.UpsertPending(dir, pairing.Pending{
		Name: "alice-laptop", Kind: "desktop", Caps: []string{"read", "exec"},
		SecretSHA: pairing.HashSecret(secret), ExpiresAt: time.Now().Add(time.Minute),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ledger := NewDeviceLedger(dir, nil)
	s := newTestServer(t, &NetworkOptions{DataDir: dir, Ledger: ledger, ServerID: srv.ServerID, Schema: srv.Schema}, "")

	pub, _, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(fmt.Sprintf(`{"op":"pair","device":{"name":"ignored","pubkey":"ed25519:%s"},"secret":"%s"}`,
		base64.StdEncoding.EncodeToString(pub), secret))

	rep := s.pairDevice(raw)
	if !rep.OK || rep.DeviceID == "" || rep.DeviceName != "alice-laptop" || rep.Kind != "desktop" {
		t.Fatalf("pair reply = %+v (err %+v)", rep, rep.Error)
	}
	if rep.ServerID != srv.ServerID {
		t.Fatalf("server_id = %q, want %q", rep.ServerID, srv.ServerID)
	}
	dev, ok := ledger.Lookup(pub)
	if !ok || dev.ID != rep.DeviceID || dev.Kind != "desktop" {
		t.Fatalf("ledger lookup after pair: ok=%v dev=%+v", ok, dev)
	}
	load, err := servconf.LoadServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range load.TrustedDevices() {
		if d.ID == rep.DeviceID {
			found = true
			if d.PubKey != "ed25519:"+base64.StdEncoding.EncodeToString(pub) {
				t.Fatalf("stored pubkey = %q", d.PubKey)
			}
			if len(d.Caps) != 2 {
				t.Fatalf("stored caps = %v", d.Caps)
			}
		}
	}
	if !found {
		t.Fatal("server.json does not carry the paired device")
	}

	// The secret is one-time: a second redemption is refused.
	again := s.pairDevice(raw)
	if again.OK || again.Error == nil || again.Error.Code != proto.ErrAuth {
		t.Fatalf("second pair with the same secret must fail with ErrAuth: %+v", again)
	}
}

// Pairing is refused when the server was not started with a data directory or
// a ledger, and a malformed public key is a usage error.
func TestPairDeviceNeedsLedgerAndValidKey(t *testing.T) {
	noLedger := newTestServer(t, nil, "")
	rep := noLedger.pairDevice(json.RawMessage(`{"op":"pair","device":{"pubkey":"x"},"secret":"y"}`))
	if rep.OK || rep.Error == nil || rep.Error.Code != proto.ErrUnsupported {
		t.Fatalf("pair without a network ledger: %+v", rep)
	}
	dir := t.TempDir()
	srv, err := servconf.NewServer("test")
	if err != nil {
		t.Fatal(err)
	}
	if err := servconf.SaveServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	ledger := NewDeviceLedger(dir, nil)
	s := newTestServer(t, &NetworkOptions{DataDir: dir, Ledger: ledger, ServerID: srv.ServerID}, "")
	bad := s.pairDevice(json.RawMessage(`{"op":"pair","device":{"pubkey":"nope"},"secret":"x"}`))
	if bad.OK || bad.Error == nil || bad.Error.Code != proto.ErrUsage {
		t.Fatalf("bad pubkey: %+v", bad)
	}
}
