package serverauth

import (
	"crypto/ed25519"
	"crypto/tls"
	"net"
	"testing"
	"time"
)

// deviceTable is a stand-in for server.json devices[]: the map key is the raw
// Ed25519 public key of the device certificate.
type deviceTable map[string]Device

func (d deviceTable) lookup(pub ed25519.PublicKey) (Device, bool) {
	dev, ok := d[string(pub)]
	return dev, ok
}

// handshakeResult is one TLS handshake, both ends and both errors.
type handshakeResult struct {
	cli    *tls.Conn
	srv    *tls.Conn
	cliErr error
	srvErr error
}

func (h handshakeResult) close() {
	if h.cli != nil {
		_ = h.cli.Close()
	}
	if h.srv != nil {
		_ = h.srv.Close()
	}
}

// doHandshake runs one handshake over a loopback TCP pair. A real socket is
// used instead of net.Pipe: the pipe is unbuffered, and TLS 1.3 writes on both
// sides deadlock on it.
func doHandshake(t *testing.T, serverCfg, clientCfg *tls.Config) handshakeResult {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srvCh := make(chan handshakeResult, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			srvCh <- handshakeResult{srvErr: err}
			return
		}
		c := tls.Server(raw, serverCfg)
		srvCh <- handshakeResult{srv: c, srvErr: c.Handshake()}
	}()
	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cli := tls.Client(raw, clientCfg)
	cerr := cli.Handshake()
	var res handshakeResult
	select {
	case res = <-srvCh:
	case <-time.After(5 * time.Second):
		_ = cli.Close()
		t.Fatal("the server handshake did not finish")
	}
	res.cli = cli
	res.cliErr = cerr
	return res
}

func serverFixture(t *testing.T) (*Identity, ed25519.PrivateKey, Device) {
	t.Helper()
	_, skey, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewIdentity(skey, "hufu-ssh-server", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, dkey, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	dev := Device{ID: "d-7f3a", Name: "alice-laptop", Kind: KindDesktop, Caps: []string{"read", "exec", "session"}}
	return id, dkey, dev
}

func TestHandshakeSucceedsAndDeviceOfSeesTheDevice(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): dev}
	serverCfg, err := ServerTLSConfig(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	clientCfg, err := ClientTLSConfig(dkey, dev.Name, id.Pin(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if serverCfg.MinVersion != tls.VersionTLS13 || clientCfg.MinVersion != tls.VersionTLS13 {
		t.Fatal("TLS 1.3 is not the minimum on both sides")
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	if res.cliErr != nil {
		t.Fatalf("client handshake: %v", res.cliErr)
	}
	if res.srvErr != nil {
		t.Fatalf("server handshake: %v", res.srvErr)
	}
	st := res.srv.ConnectionState()
	got, ok := DeviceOf(&st, table.lookup)
	if !ok {
		t.Fatal("DeviceOf did not find the device of a good handshake")
	}
	if got.ID != dev.ID || got.Kind != dev.Kind || !HasCap(got.Caps, CapSession) {
		t.Fatalf("DeviceOf = %+v, want %+v", got, dev)
	}
}

func TestHandshakeRejectsUnpairedDevice(t *testing.T) {
	id, dkey, _ := serverFixture(t)
	empty := deviceTable{}
	serverCfg, err := ServerTLSConfig(id, empty.lookup)
	if err != nil {
		t.Fatal(err)
	}
	clientCfg, err := ClientTLSConfig(dkey, "stranger", id.Pin(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	if res.srvErr == nil {
		t.Fatal("an unpaired device completed the server handshake")
	}
}

func TestHandshakeRejectsIllegalCaps(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	dev.Kind = KindAI
	dev.Caps = []string{"read", "exec", "approve"} // an AI must never approve
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): dev}
	serverCfg, err := ServerTLSConfig(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	clientCfg, err := ClientTLSConfig(dkey, dev.Name, id.Pin(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	if res.srvErr == nil {
		t.Fatal("a device holding a human-only cap completed the server handshake")
	}
}

func TestHandshakeRejectsWrongPin(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): dev}
	serverCfg, err := ServerTLSConfig(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	wrongPin := id.Pin()
	wrongPin[0] ^= 0xff
	clientCfg, err := ClientTLSConfig(dkey, dev.Name, wrongPin, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	if res.cliErr == nil {
		t.Fatal("a client accepted a server whose pin did not match")
	}
}

func TestDeviceOfRefusesWhatItCannotVerify(t *testing.T) {
	if _, ok := DeviceOf(nil, deviceTable{}.lookup); ok {
		t.Fatal("DeviceOf(nil) returned a device")
	}
	st := &tls.ConnectionState{}
	if _, ok := DeviceOf(st, deviceTable{}.lookup); ok {
		t.Fatal("DeviceOf with no peer certificates returned a device")
	}
	if _, err := ServerTLSConfig(nil, deviceTable{}.lookup); err == nil {
		t.Fatal("ServerTLSConfig accepted a nil identity")
	}
	id, _, _ := serverFixture(t)
	if _, err := ServerTLSConfig(id, nil); err == nil {
		t.Fatal("ServerTLSConfig accepted a nil device lookup")
	}
	if _, err := ClientTLSConfig(ed25519.PrivateKey(nil), "x", id.Pin(), time.Now()); err == nil {
		t.Fatal("ClientTLSConfig accepted an empty device key")
	}
}
