//go:build !js

package ipc

import (
	"context"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// The dialer reads its state from the shared pairing files (internal/pairing):
// servers.json carries the pin, device.key the key — the exact files
// `hufu-ssh connect` writes.
func TestTLSRoundTripFromPairingFiles(t *testing.T) {
	addr, pin, cliPriv := tlsMuxServerForClient(t, proto.Response{OK: true, Hosts: []proto.HostInfo{{Alias: "prod"}}})
	dir := t.TempDir()
	if err := serverauth.SaveServerKey(pairing.DeviceKeyPath(dir), cliPriv); err != nil {
		t.Fatal(err)
	}
	if err := pairing.UpsertServer(dir, pairing.Server{
		Addr: addr, Pin: serverauth.FormatPin(pin), ServerID: "srv-test",
		DeviceID: "d1", DeviceName: "alice-laptop", Kind: "desktop",
		Caps: []string{"read"}, PairedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUFU_STATE_DIR", dir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := RoundTrip(ctx, FromAddr("tls://"+addr), proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("RoundTrip with pairing files: %v", err)
	}
	if !resp.OK || len(resp.Hosts) != 1 {
		t.Fatalf("resp = %+v", resp)
	}
}
