//go:build !js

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

// F7.1.2: a new build that cannot even print its version must not replace the
// working one. StartupCheck restores the backup and consumes it.
func TestRollbackOnStartupFailure(t *testing.T) {
	dir := t.TempDir()
	entry := "hufu-ssh"
	if runtime.GOOS == "windows" {
		entry = "hufu-ssh.exe"
	}
	target := filepath.Join(dir, entry)
	if err := os.WriteFile(target, []byte("new binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target+".old", []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := startupCheckAt(target, func(string) error {
		return errors.New("version probe failed")
	}, os.Rename)
	if !errors.Is(err, ErrRolledBack) {
		t.Fatalf("startup check error = %v, want ErrRolledBack", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Fatalf("executable = %q, want the previous build", got)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("backup was not consumed: %v", err)
	}
	if _, err := os.Stat(target + ".failed"); !os.IsNotExist(err) {
		t.Fatalf("failed build was not cleaned up: %v", err)
	}
}

// A healthy new build keeps the backup until CleanupOld runs, so there is
// still something to roll back to if the window dies later.
func TestStartupCheckKeepsHealthyUpdate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "hufu-ssh")
	if err := os.WriteFile(target, []byte("new binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target+".old", []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := startupCheckAt(target, func(string) error { return nil }, os.Rename); err != nil {
		t.Fatalf("healthy update rolled back: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new binary" {
		t.Fatalf("executable = %q", got)
	}
	if _, err := os.Stat(target + ".old"); err != nil {
		t.Fatalf("backup was dropped before the next successful start: %v", err)
	}
}

// No pending update means no probe and no file traffic.
func TestStartupCheckWithoutBackupIsNoop(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hufu-ssh")
	if err := os.WriteFile(target, []byte("only"), 0o755); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := startupCheckAt(target, func(string) error { called = true; return nil }, os.Rename); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("probe ran without a backup")
	}
}
