package appdir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathsLiveInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	vault, err := VaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, Name, "vault"); vault != want {
		t.Fatalf("vault = %q, want %q", vault, want)
	}

	audit, err := AuditLogPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, Name, "audit.log"); audit != want {
		t.Fatalf("audit = %q, want %q", audit, want)
	}

	// Dir does not create anything: the vault writer owns that.
	if _, err := os.Stat(filepath.Join(home, Name)); !os.IsNotExist(err) {
		t.Fatal("Dir must not create the directory")
	}
}

func TestMigrateMovesLegacyDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	old := filepath.Join(home, legacyName)
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(old, "vault")
	if err := os.WriteFile(vault, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("legacy dir still present: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(home, Name, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "sealed" {
		t.Fatalf("vault contents = %q", got)
	}
}

func TestMigrateIsNoOp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Nothing to migrate.
	if err := Migrate(); err != nil {
		t.Fatalf("Migrate on empty home: %v", err)
	}

	// Both directories exist: leave the new one alone instead of merging.
	old := filepath.Join(home, legacyName)
	next := filepath.Join(home, Name)
	for _, dir := range []string{old, next} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(next, "vault"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "vault"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(next, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("vault was overwritten: %q", got)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("legacy dir should be left alone: %v", err)
	}
}
