package serverauth

import (
	"crypto/ed25519"
	"testing"
	"time"
)

func TestPairingHandshakeAcceptsAClientWithNoCertificate(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): dev}
	serverCfg, err := ServerTLSConfigPairing(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, PairClientTLSConfig(id.Pin()))
	defer res.close()
	if res.cliErr != nil {
		t.Fatalf("client handshake: %v", res.cliErr)
	}
	if res.srvErr != nil {
		t.Fatalf("server handshake: %v", res.srvErr)
	}
	st := res.srv.ConnectionState()
	if _, ok := DeviceOf(&st, table.lookup); ok {
		t.Fatal("DeviceOf identified a connection that presented no certificate")
	}
}

func TestPairingClientChecksThePin(t *testing.T) {
	id, _, _ := serverFixture(t)
	table := deviceTable{}
	serverCfg, err := ServerTLSConfigPairing(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	wrong := id.Pin()
	wrong[0] ^= 0xff
	res := doHandshake(t, serverCfg, PairClientTLSConfig(wrong))
	defer res.close()
	if res.cliErr == nil {
		t.Fatal("a pairing client accepted a server whose pin did not match")
	}
}

func TestPairingListenerStillIdentifiesKnownDevices(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): dev}
	serverCfg, err := ServerTLSConfigPairing(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	clientCfg, err := ClientTLSConfig(dkey, dev.Name, id.Pin(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	if res.cliErr != nil || res.srvErr != nil {
		t.Fatalf("handshake failed: cli=%v srv=%v", res.cliErr, res.srvErr)
	}
	st := res.srv.ConnectionState()
	got, ok := DeviceOf(&st, table.lookup)
	if !ok {
		t.Fatal("a known device was not identified on the pairing listener")
	}
	if got.ID != dev.ID {
		t.Fatalf("DeviceOf = %q, want %q", got.ID, dev.ID)
	}
}

func TestPairingListenerLeavesIllegalDevicesUnidentified(t *testing.T) {
	id, dkey, dev := serverFixture(t)
	bad := dev
	bad.Kind = KindAI
	bad.Caps = []string{"read", "audit"} // an ai must never read the audit trail
	table := deviceTable{string(dkey.Public().(ed25519.PublicKey)): bad}
	serverCfg, err := ServerTLSConfigPairing(id, table.lookup)
	if err != nil {
		t.Fatal(err)
	}
	clientCfg, err := ClientTLSConfig(dkey, bad.Name, id.Pin(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res := doHandshake(t, serverCfg, clientCfg)
	defer res.close()
	// The pairing listener does not fail the handshake; it leaves the
	// connection unidentified so the accept loop allows only hello and pair.
	if res.cliErr != nil || res.srvErr != nil {
		t.Fatalf("handshake was refused at the TLS layer: cli=%v srv=%v", res.cliErr, res.srvErr)
	}
	st := res.srv.ConnectionState()
	if _, ok := DeviceOf(&st, table.lookup); ok {
		t.Fatal("a device with a human-only cap was identified")
	}
}

func TestServerTLSConfigPairingRejectsNilInputs(t *testing.T) {
	if _, err := ServerTLSConfigPairing(nil, deviceTable{}.lookup); err == nil {
		t.Fatal("nil identity accepted")
	}
	id, _, _ := serverFixture(t)
	if _, err := ServerTLSConfigPairing(id, nil); err == nil {
		t.Fatal("nil device lookup accepted")
	}
	cfg := PairClientTLSConfig(id.Pin())
	if cfg.MinVersion != 0 && cfg.MinVersion < 0x0304 {
		t.Fatalf("pairing client MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
}
