package serverauth

import (
	"strings"
	"testing"
	"time"
)

func testPin(t *testing.T) [PairPinBytes]byte {
	t.Helper()
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewIdentity(key, "server", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return id.Pin()
}

func TestPairURLRoundTrip(t *testing.T) {
	pin := testPin(t)
	secret, err := NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"10.0.0.5:7443", "[2001:db8::1]:7443", "server.lan:7443"} {
		raw, err := EncodePairURL(addr, pin, secret)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		if !strings.HasPrefix(raw, PairURLScheme+"://") {
			t.Fatalf("%s: URL %q has no %s scheme", addr, raw, PairURLScheme)
		}
		p, err := DecodePairURL(raw)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		if p.Addr() != addr {
			t.Errorf("addr = %q, want %q", p.Addr(), addr)
		}
		if p.Pin != pin {
			t.Error("pin did not survive the round trip")
		}
		if string(p.Secret) != string(secret) {
			t.Error("secret did not survive the round trip")
		}
		if p.Fingerprint() != FormatPin(pin) {
			t.Errorf("Fingerprint = %q, want %q", p.Fingerprint(), FormatPin(pin))
		}
	}
}

func TestDecodePairURLAcceptsRetypedLowerCase(t *testing.T) {
	pin := testPin(t)
	secret, err := NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodePairURL("10.0.0.5:7443", pin, secret)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(raw)
	p, err := DecodePairURL(lower)
	if err != nil {
		t.Fatalf("lower-case URL refused: %v", err)
	}
	if p.Pin != pin {
		t.Fatal("lower-case URL decoded to a different pin")
	}
}

func TestDecodePairURLRefusesMalformed(t *testing.T) {
	pin := testPin(t)
	secret, err := NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	good, err := EncodePairURL("10.0.0.5:7443", pin, secret)
	if err != nil {
		t.Fatal(err)
	}
	frag := good[strings.Index(good, "#")+1:]
	cases := map[string]string{
		"wrong scheme":       strings.Replace(good, PairURLScheme, "https", 1),
		"no fragment":        good[:strings.Index(good, "#")],
		"empty fragment":     good[:strings.Index(good, "#")+1],
		"not base32":         good[:strings.Index(good, "#")+1] + "!!!",
		"truncated pin":      good[:strings.Index(good, "#")+1] + frag[:len(frag)/2],
		"no port":            PairURLScheme + "://10.0.0.5#" + frag,
		"empty":              "",
		"one byte too short": good[:strings.Index(good, "#")+1] + frag[:len(frag)-2],
	}
	for name, raw := range cases {
		if p, err := DecodePairURL(raw); err == nil {
			t.Errorf("%s: accepted (%+v)", name, p)
		}
	}
}

func TestEncodePairURLRefusesBadInput(t *testing.T) {
	pin := testPin(t)
	if _, err := EncodePairURL("no-port-here", pin, make([]byte, PairSecretBytes)); err == nil {
		t.Error("an address without a port was accepted")
	}
	if _, err := EncodePairURL("h:1", pin, []byte("short")); err == nil {
		t.Error("a short secret was accepted")
	}
	if _, err := EncodePairURL("h:1", pin, nil); err == nil {
		t.Error("a nil secret was accepted")
	}
}

func TestSecretStoreSingleUse(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	store := NewSecretStoreAt(PairSecretTTL, func() time.Time { return now })
	secret, err := store.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if store.Pending() != 1 {
		t.Fatalf("Pending = %d, want 1", store.Pending())
	}
	// Lower-case and padding whitespace are how people retype it.
	if !store.Redeem(strings.ToLower(" " + secret + " ")) {
		t.Fatal("a fresh secret was refused")
	}
	if store.Redeem(secret) {
		t.Fatal("a used secret was accepted a second time")
	}
	if store.Pending() != 0 {
		t.Fatalf("Pending = %d after redeeming, want 0", store.Pending())
	}
	if store.Redeem("") || store.Redeem("NEVER-ISSUED") {
		t.Fatal("an unknown secret was accepted")
	}
}

func TestSecretStoreExpires(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	store := NewSecretStoreAt(PairSecretTTL, func() time.Time { return now })
	secret, err := store.Issue()
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(PairSecretTTL - time.Second)
	if store.Pending() != 1 {
		t.Fatalf("Pending = %d inside the TTL, want 1", store.Pending())
	}
	now = now.Add(2 * time.Second)
	if store.Pending() != 0 {
		t.Fatalf("Pending = %d after the TTL, want 0", store.Pending())
	}
	if store.Redeem(secret) {
		t.Fatal("an expired secret was accepted")
	}
}

func TestSecretStoreDefaultTTL(t *testing.T) {
	s := NewSecretStore(0)
	if s.ttl != PairSecretTTL {
		t.Fatalf("ttl = %v, want %v", s.ttl, PairSecretTTL)
	}
	if PairSecretTTL != 10*time.Minute {
		t.Fatalf("PairSecretTTL = %v, want 10m (design round #121)", PairSecretTTL)
	}
}

func TestNewPairSecretLength(t *testing.T) {
	secret, err := NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != PairSecretBytes {
		t.Fatalf("secret is %d bytes, want %d", len(secret), PairSecretBytes)
	}
	// Two secrets must not be the same.
	other, err := NewPairSecret()
	if err != nil {
		t.Fatal(err)
	}
	if string(secret) == string(other) {
		t.Fatal("two pairing secrets came out identical")
	}
}
