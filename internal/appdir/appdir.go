// Package appdir keeps hufu-ssh's per-user files together in ~/.hufu-ssh, the way
// OpenSSH keeps its own in ~/.ssh: the vault, the window state and the audit
// log. On Windows that is C:\Users\<name>\.hufu-ssh.
package appdir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Name is the directory under the user's home.
const Name = ".hufu-ssh"

// legacyName is the directory used before the rename to hufu-ssh. Migrate
// moves it once so an upgraded install keeps its vault and audit log.
const legacyName = ".ai-ssh"

// Dir returns ~/.hufu-ssh without creating it.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, Name), nil
}

// Migrate moves a pre-rename ~/.ai-ssh to ~/.hufu-ssh. It is best effort:
// when the new directory already exists, or the move fails, both are left as
// they are, so startup never blocks on it. It returns nil when there was
// nothing to do.
func Migrate() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("appdir: locate home: %w", err)
	}
	old := filepath.Join(home, legacyName)
	next := filepath.Join(home, Name)
	if _, err := os.Stat(old); err != nil {
		return nil
	}
	if _, err := os.Stat(next); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := os.Rename(old, next); err != nil {
		// Both live in the same home directory, so a plain rename is enough;
		// anything else (a locked file, a cross-device home) leaves the old
		// directory readable instead of ending up half migrated.
		return fmt.Errorf("appdir: move %s to %s: %w", old, next, err)
	}
	return nil
}

// VaultPath is the default vault: ~/.hufu-ssh/vault.
func VaultPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "vault"), nil
}

// AuditLogPath is the default audit log: ~/.hufu-ssh/audit.log.
func AuditLogPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "audit.log"), nil
}
