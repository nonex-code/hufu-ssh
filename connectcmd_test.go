package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

func TestRunServerDeviceRevoke(t *testing.T) {
	dir := t.TempDir()
	seedLedger(t, dir)
	out, err := runServerDeviceRevoke(dir, "d-7f3a")
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.ID != "d-7f3a" || out.Already {
		t.Fatalf("out = %+v", out)
	}
	list, err := runServerDeviceList(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Devices) != 1 || !list.Devices[0].Revoked {
		t.Fatalf("after revoke: %+v", list)
	}
	again, err := runServerDeviceRevoke(dir, "d-7f3a")
	if err != nil {
		t.Fatal(err)
	}
	if !again.OK || !again.Already {
		t.Fatalf("second revoke = %+v, want already", again)
	}
	if _, err := runServerDeviceRevoke(dir, "d-nope"); err == nil {
		t.Fatal("an unknown device id was accepted")
	}
	if _, err := runServerDeviceRevoke(dir, ""); err == nil {
		t.Fatal("an empty device id was accepted")
	}
}

func TestRunServerDeviceRevokeRefusesAnUntrustedLedger(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot express 0600")
	}
	dir := t.TempDir()
	seedLedger(t, dir)
	if err := os.Chmod(servconf.ServerPath(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runServerDeviceRevoke(dir, "d-7f3a"); err == nil {
		t.Fatal("revoke rewrote a ledger whose permissions were untrusted")
	}
	list, err := runServerDeviceList(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Devices) != 0 {
		t.Fatalf("an untrusted ledger listed %d devices", len(list.Devices))
	}
	if list.Warning == "" {
		t.Fatal("an untrusted ledger gave no warning")
	}
}

func TestRunServerDeviceRevokeWithoutAnyServerFile(t *testing.T) {
	if _, err := runServerDeviceRevoke(t.TempDir(), "d-1"); err == nil {
		t.Fatal("revoke succeeded with no server.json")
	}
}

// fakePairServer is a stand-in for the server's accept loop: it completes the
// TLS handshake with ServerTLSConfigPairing, reads one request line and writes
// one reply line. It never writes server.json — that is the real accept loop's
// job (internal/daemon).
func fakePairServer(t *testing.T, reply string) (addr string, pin [serverauth.PairPinBytes]byte, stop func()) {
	t.Helper()
	_, key, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := serverauth.NewIdentity(key, "hufu-ssh-server", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	none := func(ed25519.PublicKey) (serverauth.Device, bool) { return serverauth.Device{}, false }
	cfg, err := serverauth.ServerTLSConfigPairing(id, none)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				rd := bufio.NewReader(c)
				_, _ = rd.ReadBytes('\n')
				_, _ = c.Write([]byte(reply + "\n"))
			}(c)
		}
	}()
	return ln.Addr().String(), id.Pin(), func() { _ = ln.Close() }
}

const pairOK = `{"ok":true,"device_id":"d-7f3a","device_name":"alice-laptop","kind":"cli","caps":["read","exec"],"server_id":"srv-abc"}`

func pairURL(t *testing.T, addr string, pin [serverauth.PairPinBytes]byte) string {
	t.Helper()
	secret, err := serverauth.NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	u, err := serverauth.EncodePairURL(addr, pin, secret)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRunConnectSuccess(t *testing.T) {
	addr, pin, stop := fakePairServer(t, pairOK)
	defer stop()
	dir := t.TempDir()
	now := time.Now()
	out, err := runConnect(dir, pairURL(t, addr, pin), "alice-laptop", now)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !out.OK || out.Server.Addr != addr || out.Device.ID != "d-7f3a" || out.Device.Name != "alice-laptop" {
		t.Fatalf("out = %+v", out)
	}
	if out.Server.Pin != serverauth.FormatPin(pin) {
		t.Fatalf("pin = %q, want %q", out.Server.Pin, serverauth.FormatPin(pin))
	}
	if out.Server.ID != "srv-abc" {
		t.Fatalf("server id = %q", out.Server.ID)
	}
	keyPath := filepath.Join(dir, deviceKeyName)
	key, err := serverauth.LoadServerKey(keyPath)
	if err != nil {
		t.Fatalf("device.key: %v", err)
	}
	if len(key) != ed25519.PrivateKeySize {
		t.Fatalf("device.key holds %d bytes", len(key))
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("device.key mode = %04o", st.Mode().Perm())
		}
	}
	sb, err := os.ReadFile(pairing.ServersPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	sf := pairing.Servers{}
	if err := json.Unmarshal(sb, &sf); err != nil {
		t.Fatal(err)
	}
	if len(sf.Servers) != 1 || sf.Servers[0].Addr != addr || sf.Servers[0].Pin != serverauth.FormatPin(pin) {
		t.Fatalf("servers.json = %+v", sf)
	}
	if sf.Servers[0].DeviceID != "d-7f3a" || sf.Servers[0].ServerID != "srv-abc" {
		t.Fatalf("servers.json device = %+v", sf.Servers[0])
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(pairing.ServersPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("servers.json mode = %04o", st.Mode().Perm())
		}
	}
}

func TestRunConnectRejectsAWrongPin(t *testing.T) {
	addr, pin, stop := fakePairServer(t, pairOK)
	defer stop()
	wrong := pin
	wrong[0] ^= 0xff
	dir := t.TempDir()
	_, err := runConnect(dir, pairURL(t, addr, wrong), "alice", time.Now())
	if err == nil {
		t.Fatal("connect accepted a server whose pin did not match the URL")
	}
	if got := pairErrCode(err, ""); got != proto.ErrHostKey {
		t.Fatalf("code = %q, want %q (host_key_mismatch)", got, proto.ErrHostKey)
	}
	if _, err := os.Stat(filepath.Join(dir, deviceKeyName)); !os.IsNotExist(err) {
		t.Fatal("a failed pairing left a device key behind")
	}
}

func TestRunConnectReportsAServerRefusal(t *testing.T) {
	addr, pin, stop := fakePairServer(t, `{"ok":false,"error":{"code":"auth_failed","message":"pairing secret is not valid or has expired"}}`)
	defer stop()
	dir := t.TempDir()
	_, err := runConnect(dir, pairURL(t, addr, pin), "alice", time.Now())
	if err == nil {
		t.Fatal("connect succeeded although the server refused")
	}
	if got := pairErrCode(err, ""); got != proto.ErrAuth {
		t.Fatalf("code = %q, want %q", got, proto.ErrAuth)
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Fatalf("message = %q, want the server's reason", err.Error())
	}
	if _, err := os.Stat(filepath.Join(dir, deviceKeyName)); !os.IsNotExist(err) {
		t.Fatal("a refused pairing left a device key behind")
	}
	if _, err := os.Stat(pairing.ServersPath(dir)); !os.IsNotExist(err) {
		t.Fatal("a refused pairing wrote servers.json")
	}
}

func TestRunConnectReportsAnUnreachableServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	_, key, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := serverauth.NewIdentity(key, "srv", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runConnect(t.TempDir(), pairURL(t, addr, id.Pin()), "alice", time.Now())
	if err == nil {
		t.Fatal("connect succeeded against a closed port")
	}
	if got := pairErrCode(err, ""); got != proto.ErrConnect {
		t.Fatalf("code = %q, want %q", got, proto.ErrConnect)
	}
}

func TestRunConnectRejectsAMalformedURL(t *testing.T) {
	for _, bad := range []string{"", "not-a-url", "https://x:1#abc", "hufu-pair://host:1"} {
		_, err := runConnect(t.TempDir(), bad, "alice", time.Now())
		if err == nil {
			t.Errorf("connect accepted %q", bad)
			continue
		}
		if got := pairErrCode(err, ""); got != proto.ErrUsage {
			t.Errorf("%q: code = %q, want usage", bad, got)
		}
	}
}

func TestCmdServerPairDeviceOnlyClaimsPairAndDevice(t *testing.T) {
	if _, handled := cmdServerPairDevice(nil); handled {
		t.Fatal("no arguments should not be handled here")
	}
	if _, handled := cmdServerPairDevice([]string{"embedded"}); handled {
		t.Fatal("server embedded must stay with daemoncmd.go")
	}
	if rc := cmdServerPair([]string{"--nope"}); rc != proto.ExitUsage {
		t.Fatalf("bad flag exit = %d, want %d", rc, proto.ExitUsage)
	}
	if rc := cmdServerDevice([]string{"bogus"}); rc != proto.ExitUsage {
		t.Fatalf("bogus device subcommand exit = %d, want %d", rc, proto.ExitUsage)
	}
}
