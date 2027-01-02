package main

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

func TestRunServerPairIssuesAUsableInvitation(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	out, err := runServerPair(dir, "alice-laptop", serverauth.KindCLI, []string{"read", "exec", "exec"}, "10.0.0.5:7443", now)
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.PairURL == "" || out.Pin == "" {
		t.Fatalf("out = %+v", out)
	}
	if got := out.Device.Caps; len(got) != 2 || got[0] != "read" || got[1] != "exec" {
		t.Fatalf("caps = %v, want [read exec] (normalised, de-duplicated)", got)
	}
	if !out.ExpiresAt.Equal(now.Add(serverauth.PairSecretTTL)) {
		t.Fatalf("expires = %v, want %v", out.ExpiresAt, now.Add(serverauth.PairSecretTTL))
	}
	p, err := serverauth.DecodePairURL(out.PairURL)
	if err != nil {
		t.Fatalf("the URL it printed does not parse: %v", err)
	}
	if p.Addr() != "10.0.0.5:7443" {
		t.Fatalf("addr = %q", p.Addr())
	}
	if p.Fingerprint() != out.Pin {
		t.Fatalf("pin = %q, URL pin = %q", out.Pin, p.Fingerprint())
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(servconf.KeyPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("server.key mode = %04o", st.Mode().Perm())
		}
	}
	// The pending queue holds only the hash of the secret, never the secret.
	pb, err := os.ReadFile(pairing.PendingPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	frag := pairFragment(out.PairURL)
	if strings.Contains(string(pb), frag) {
		t.Fatal("pair-pending.json carries the secret in the clear")
	}
	pf := pairing.PendingFile{}
	if err := json.Unmarshal(pb, &pf); err != nil {
		t.Fatal(err)
	}
	if len(pf.Pending) != 1 {
		t.Fatalf("pending = %d entries, want 1", len(pf.Pending))
	}
	if pf.Pending[0].SecretSHA != pairing.HashSecret(frag) {
		t.Fatal("the stored hash does not match the URL's secret")
	}
	if pf.Pending[0].Name != "alice-laptop" || pf.Pending[0].Kind != serverauth.KindCLI {
		t.Fatalf("pending entry = %+v", pf.Pending[0])
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(pairing.PendingPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("pair-pending.json mode = %04o", st.Mode().Perm())
		}
	}
}

func TestRunServerPairRefusesIllegalCapsAndKinds(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if _, err := runServerPair(dir, "copilot", serverauth.KindAI, []string{"read", "approve"}, "10.0.0.5:7443", now); err == nil {
		t.Fatal("an ai device was issued the approve capability")
	} else if pairErrCode(err, "") != proto.ErrUsage {
		t.Fatalf("code = %q, want usage", pairErrCode(err, ""))
	}
	if _, err := runServerPair(dir, "x", "robot", []string{"read"}, "10.0.0.5:7443", now); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
	if _, err := runServerPair(dir, "", serverauth.KindCLI, []string{"read"}, "10.0.0.5:7443", now); err == nil {
		t.Fatal("an empty device name was accepted")
	}
	if _, err := runServerPair(dir, "a", serverauth.KindCLI, []string{"read"}, "no-port", now); err == nil {
		t.Fatal("an address without a port was accepted")
	}
}

func TestRunServerPairReplacesThePreviousInvitationForTheSameName(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	first, err := runServerPair(dir, "alice-laptop", serverauth.KindCLI, []string{"read"}, "10.0.0.5:7443", now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runServerPair(dir, "alice-laptop", serverauth.KindCLI, []string{"read", "exec"}, "10.0.0.5:7443", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	pf, err := pairing.LoadPending(dir, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Pending) != 1 {
		t.Fatalf("pending = %d entries after re-issuing, want 1", len(pf.Pending))
	}
	if pf.Pending[0].SecretSHA == pairing.HashSecret(pairFragment(first.PairURL)) {
		t.Fatal("the first secret is still valid after re-issuing")
	}
	if pf.Pending[0].SecretSHA != pairing.HashSecret(pairFragment(second.PairURL)) {
		t.Fatal("the second secret is not the one on file")
	}
}

func TestExpiredInvitationsAreDropped(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if _, err := runServerPair(dir, "old", serverauth.KindCLI, []string{"read"}, "10.0.0.5:7443", now); err != nil {
		t.Fatal(err)
	}
	pf, err := pairing.LoadPending(dir, now.Add(serverauth.PairSecretTTL+time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Pending) != 0 {
		t.Fatalf("pending = %d after the TTL, want 0", len(pf.Pending))
	}
}

func seedLedger(t *testing.T, dir string) {
	t.Helper()
	srv, err := servconf.NewServer("0.4.0-test")
	if err != nil {
		t.Fatal(err)
	}
	srv.Devices = []servconf.Device{{
		ID: "d-7f3a", Name: "alice-laptop", Kind: serverauth.KindCLI,
		PubKey: "ed25519:AAAA", Caps: []string{"read", "exec"},
		Created: time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC),
	}}
	if err := servconf.SaveServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	seen := time.Date(2027, 1, 3, 9, 30, 0, 0, time.UTC)
	st := servconf.State{Devices: map[string]servconf.DeviceState{
		"d-7f3a": {LastSeen: &seen, LastAddr: "10.9.9.9:55555"},
	}}
	if err := servconf.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
}

func TestRunServerDeviceList(t *testing.T) {
	dir := t.TempDir()
	seedLedger(t, dir)
	out, err := runServerDeviceList(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Devices) != 1 {
		t.Fatalf("devices = %d, want 1 (%+v)", len(out.Devices), out)
	}
	d := out.Devices[0]
	if d.ID != "d-7f3a" || d.Kind != serverauth.KindCLI || d.Revoked {
		t.Fatalf("entry = %+v", d)
	}
	if d.LastSeen == nil || !d.LastSeen.Equal(time.Date(2027, 1, 3, 9, 30, 0, 0, time.UTC)) {
		t.Fatalf("last_seen = %v", d.LastSeen)
	}
	// The address the device connected from must never be printed.
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "10.9.9.9") {
		t.Fatalf("device list leaked last_addr: %s", b)
	}
}
