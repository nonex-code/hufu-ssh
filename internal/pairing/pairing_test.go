package pairing

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHashSecretIsCanonical(t *testing.T) {
	if HashSecret("abc") != HashSecret("  ABC  ") {
		t.Fatal("HashSecret is not case/space insensitive")
	}
	if HashSecret("abc") == HashSecret("abd") {
		t.Fatal("two secrets hashed the same")
	}
	if len(HashSecret("abc")) != 64 {
		t.Fatalf("hash is %d hex chars, want 64", len(HashSecret("abc")))
	}
}

func TestUpsertPendingReplacesByNameAndExpires(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	p1 := Pending{Name: "alice", Kind: "cli", Caps: []string{"read"}, SecretSHA: HashSecret("s1"), ExpiresAt: now.Add(10 * time.Minute)}
	if err := UpsertPending(dir, p1, now); err != nil {
		t.Fatal(err)
	}
	p2 := Pending{Name: "alice", Kind: "cli", Caps: []string{"read", "exec"}, SecretSHA: HashSecret("s2"), ExpiresAt: now.Add(10 * time.Minute)}
	if err := UpsertPending(dir, p2, now); err != nil {
		t.Fatal(err)
	}
	pf, err := LoadPending(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Pending) != 1 || pf.Pending[0].SecretSHA != HashSecret("s2") {
		t.Fatalf("pending = %+v, want one entry with the second secret", pf.Pending)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(PendingPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("pair-pending.json mode = %04o", st.Mode().Perm())
		}
	}
	b, err := os.ReadFile(PendingPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"s2"`) {
		t.Fatal("pair-pending.json carries the secret in the clear")
	}
	pf, err = LoadPending(dir, now.Add(11*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Pending) != 0 {
		t.Fatalf("pending = %d after expiry, want 0", len(pf.Pending))
	}
}

func TestRedeemIsSingleUse(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	want := Pending{Name: "alice-laptop", Kind: "cli", Caps: []string{"read", "exec"}, SecretSHA: HashSecret("secret-1"), ExpiresAt: now.Add(10 * time.Minute)}
	if err := UpsertPending(dir, want, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Redeem(dir, "wrong", now); err != nil || ok {
		t.Fatalf("wrong secret: ok=%v err=%v", ok, err)
	}
	pf, _ := LoadPending(dir, now)
	if len(pf.Pending) != 1 {
		t.Fatal("a failed redeem consumed the invitation")
	}
	got, ok, err := Redeem(dir, " SECRET-1 ", now)
	if err != nil || !ok {
		t.Fatalf("redeem: ok=%v err=%v", ok, err)
	}
	if got.Name != want.Name || got.Kind != want.Kind || len(got.Caps) != 2 {
		t.Fatalf("redeemed record = %+v, want %+v", got, want)
	}
	if _, ok, err := Redeem(dir, "secret-1", now); err != nil || ok {
		t.Fatalf("second redeem: ok=%v err=%v", ok, err)
	}
	pf, _ = LoadPending(dir, now)
	if len(pf.Pending) != 0 {
		t.Fatalf("pending = %d after redeem, want 0", len(pf.Pending))
	}
}

func TestRedeemRefusesAnExpiredInvitation(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	if err := UpsertPending(dir, Pending{Name: "old", Kind: "cli", SecretSHA: HashSecret("s"), ExpiresAt: now.Add(time.Minute)}, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Redeem(dir, "s", now.Add(2*time.Minute)); err != nil || ok {
		t.Fatalf("expired redeem: ok=%v err=%v", ok, err)
	}
}

func TestServersRoundTripAndUpsert(t *testing.T) {
	dir := t.TempDir()
	sf, err := LoadServers(dir)
	if err != nil || len(sf.Servers) != 0 {
		t.Fatalf("empty dir: %+v err=%v", sf, err)
	}
	e := Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1", DeviceName: "laptop", Kind: "cli", Caps: []string{"read"}, PairedAt: time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)}
	if err := UpsertServer(dir, e); err != nil {
		t.Fatal(err)
	}
	e2 := e
	e2.Pin = "SHA256:bbb"
	if err := UpsertServer(dir, e2); err != nil {
		t.Fatal(err)
	}
	e3 := e
	e3.Addr = "10.0.0.6:7443"
	if err := UpsertServer(dir, e3); err != nil {
		t.Fatal(err)
	}
	sf, err = LoadServers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(sf.Servers))
	}
	got, ok, err := FindServer(dir, "10.0.0.5:7443")
	if err != nil || !ok {
		t.Fatalf("FindServer: ok=%v err=%v", ok, err)
	}
	if got.Pin != "SHA256:bbb" {
		t.Fatalf("pin = %q, want the replacement", got.Pin)
	}
	if _, ok, _ := FindServer(dir, "10.9.9.9:1"); ok {
		t.Fatal("FindServer found an unknown address")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(ServersPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("servers.json mode = %04o", st.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".hufu-") {
			t.Fatalf("left a temp file behind: %s", en.Name())
		}
	}
}

func TestRedeemIsSerialised(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	if err := UpsertPending(dir, Pending{Name: "racer", Kind: "cli", SecretSHA: HashSecret("once"), ExpiresAt: now.Add(time.Minute)}, now); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	wins := make(chan struct{}, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, err := Redeem(dir, "once", now); err == nil && ok {
				wins <- struct{}{}
			}
		}()
	}
	wg.Wait()
	close(wins)
	if got := len(wins); got != 1 {
		t.Fatalf("%d of %d concurrent redeems succeeded, want exactly 1", got, n)
	}
}

func TestServersJSONUsesPinnedFP(t *testing.T) {
	dir := t.TempDir()
	e := Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1", PairedAt: time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)}
	if err := UpsertServer(dir, e); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ServersPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "pinned_fp") {
		t.Fatalf("servers.json has no pinned_fp key: %s", raw)
	}
	var back Servers
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("servers.json does not parse: %v", err)
	}
	if len(back.Servers) != 1 || back.Servers[0].Pin != "SHA256:aaa" {
		t.Fatalf("round trip lost the pin: %+v", back)
	}
}

// TestRemoveServerDropsOneEntry: 解除配对 takes one server out of servers.json
// and leaves the others (and the 0600 file mode) alone; removing an address
// that is not on file changes nothing.
func TestRemoveServerDropsOneEntry(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	a := Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1", PairedAt: now}
	b := Server{Addr: "10.0.0.9:7443", Pin: "SHA256:bbb", DeviceID: "d-2", PairedAt: now}
	for _, e := range []Server{a, b} {
		if err := UpsertServer(dir, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveServer(dir, a.Addr); err != nil {
		t.Fatal(err)
	}
	sf, err := LoadServers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Servers) != 1 || sf.Servers[0].Addr != b.Addr {
		t.Fatalf("after RemoveServer: %+v", sf.Servers)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(ServersPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("servers.json mode after RemoveServer = %04o", st.Mode().Perm())
		}
	}
	// An address that is not on file is not an error and changes nothing.
	if err := RemoveServer(dir, "10.0.0.99:7443"); err != nil {
		t.Fatalf("removing an absent address: %v", err)
	}
	if sf, err = LoadServers(dir); err != nil || len(sf.Servers) != 1 {
		t.Fatalf("removing an absent address touched the file: %+v, %v", sf.Servers, err)
	}
	if err := RemoveServer(dir, b.Addr); err != nil {
		t.Fatal(err)
	}
	if sf, err = LoadServers(dir); err != nil || len(sf.Servers) != 0 {
		t.Fatalf("after removing the last server: %+v, %v", sf.Servers, err)
	}
}

// TestPairFragmentReadsTheSecret: the fragment is what is after '#'.
func TestPairFragmentReadsTheSecret(t *testing.T) {
	if got := PairFragment("hufu-pair://10.0.0.5:7443#ABC234"); got != "ABC234" {
		t.Fatalf("PairFragment = %q", got)
	}
	if got := PairFragment("hufu-pair://10.0.0.5:7443"); got != "" {
		t.Fatalf("a URL with no fragment gave %q", got)
	}
}
