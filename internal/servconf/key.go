package servconf

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// KeyPath is where the server's own TLS key material lives inside the data
// directory. servconf owns only this path and the permission rule; the key
// pair, its certificate and the signing code belong to internal/serverauth.
func KeyPath(dir string) string { return filepath.Join(dir, KeyFileName) }

// ErrKeyPerm is returned by CheckKeyPerm when an existing server.key is
// readable by anyone but its owner.
var ErrKeyPerm = errors.New("servconf: server.key must be mode 0600")

// CheckKeyPerm enforces the 0600 rule on an existing key file.
//
// A missing file is not an error: a server that has never generated a key has
// nothing to protect yet. On Windows the mode cannot express the rule (see
// trustPerms), so the check is skipped there rather than pretending to pass.
func CheckKeyPerm(dir string) error {
	p := KeyPath(dir)
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("servconf: stat %s: %w", p, err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if !perm0600(info.Mode()) {
		return fmt.Errorf("%w: %s is %#o", ErrKeyPerm, KeyFileName, info.Mode().Perm())
	}
	return nil
}
