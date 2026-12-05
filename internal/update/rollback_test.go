package update

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// F7.1.2: a failed replacement restores the previous executable instead of
// leaving the user with no binary.
func TestInstallRollsBackOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	entry := "hufu-ssh"
	if runtime.GOOS == "windows" {
		entry = "hufu-ssh.exe"
	}
	target := filepath.Join(dir, entry)
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "update.zip")
	writeTestZip(t, archive, entry, []byte("new binary"), true)

	calls := 0
	rename := func(old, next string) error {
		calls++
		if calls == 2 { // the new binary cannot take the old one's place
			return errors.New("simulated rename failure")
		}
		return os.Rename(old, next)
	}
	err := installToWith(archive, target, rename)
	if err == nil {
		t.Fatal("install should have failed")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old binary" {
		t.Fatalf("rollback left %q", got)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("backup was not consumed by the rollback: %v", err)
	}
}

func TestRollbackRestoresPreviousBinary(t *testing.T) {
	dir := t.TempDir()
	entry := "hufu-ssh"
	if runtime.GOOS == "windows" {
		entry = "hufu-ssh.exe"
	}
	target := filepath.Join(dir, entry)
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "update.zip")
	writeTestZip(t, archive, entry, []byte("new binary"), true)
	if err := installTo(archive, target); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new binary" {
		t.Fatalf("install left %q", got)
	}
	if _, err := os.Stat(target + ".old"); err != nil {
		t.Fatalf("install did not keep a rollback copy: %v", err)
	}

	if err := rollbackTo(target, os.Rename); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Fatalf("rollback left %q", got)
	}
	if _, err := os.Stat(target + ".failed"); !os.IsNotExist(err) {
		t.Fatalf("failed binary was not cleaned up: %v", err)
	}
}

func TestRollbackWithoutBackupFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "hufu-ssh")
	if err := os.WriteFile(target, []byte("only"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := rollbackTo(target, os.Rename); err == nil {
		t.Fatal("rollback without a backup should fail")
	}
}
