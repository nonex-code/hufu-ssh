package agent

import (
	"path/filepath"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/vault"
)

// The embedded form moves the catalogue revision on every write that changed
// something: an edit through UpdateConfig (what the window's editors call) and
// a first-use pin end in the same write path. An edit that changed nothing is
// neither a write nor a revision (W8-H1/H2).
func TestCatalogueRevisionFollowsWrites(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "vault")
	initial := `{"hosts": {"tofu": {"addr": "192.0.2.10:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}}}}`
	if err := vault.Save(vaultPath, []byte(initial), "correct-horse"); err != nil {
		t.Fatal(err)
	}
	a, err := Open(Options{
		VaultPath: vaultPath,
		AuditPath: filepath.Join(dir, "audit.log"),
		Prompt:    func(string) (string, error) { return "correct-horse", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Lock()
	if rev := a.Config().ConfigRev; rev != 0 {
		t.Fatalf("initial rev = %d, want 0", rev)
	}

	// An edit that changes the catalogue (the window's editors do exactly
	// this through UpdateConfig) moves the revision by one.
	if err := a.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["tofu"].Notes = "edited in the window"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rev := a.Config().ConfigRev; rev != 1 {
		t.Fatalf("rev after an edit = %d, want 1", rev)
	}

	// An edit that changed nothing is not a write and not a revision.
	if err := a.UpdateConfig(func(cfg *config.Config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if rev := a.Config().ConfigRev; rev != 1 {
		t.Fatalf("rev after a no-op edit = %d, want 1", rev)
	}

	// A first-use pin goes through the same write path and moves it too.
	const pin = "SHA256:Ux8n0n3Vq2kS9m1xYj5oZpQ0l5c4s1Ff2g7h8j9k0lm"
	if err := a.pinHostKey("tofu", pin); err != nil {
		t.Fatal(err)
	}
	if rev := a.Config().ConfigRev; rev != 2 {
		t.Fatalf("rev after a pin = %d, want 2", rev)
	}
	// A pin that decided nothing (already pinned, host gone) moves nothing.
	if err := a.pinHostKey("tofu", "SHA256:other"); err != nil {
		t.Fatal(err)
	}
	if err := a.pinHostKey("gone", pin); err != nil {
		t.Fatal(err)
	}
	if rev := a.Config().ConfigRev; rev != 2 {
		t.Fatalf("rev after no-op pins = %d, want 2", rev)
	}

	// The vault on disk carries the same revision a restart would load.
	plain, err := vault.Load(vaultPath, "correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Parse(plain, dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ConfigRev != 2 {
		t.Fatalf("reloaded rev = %d, want 2", reloaded.ConfigRev)
	}
	if got := reloaded.Hosts["tofu"].HostKey; got != pin {
		t.Fatalf("reloaded host key = %q, want %q", got, pin)
	}
}
