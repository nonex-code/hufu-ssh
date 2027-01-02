// Package pairing owns the two on-disk contracts of the pairing flow, so that
// the CLI, the server's accept loop and the client's TLS dial read and write
// one definition instead of three:
//
//   - <data-dir>/pair-pending.json (0600, server side): the invitations
//     "hufu-ssh server pair" issued. Only the SHA-256 of each secret is kept.
//   - <data-dir>/servers.json (0600, client side): the servers this device has
//     paired with and the pin it pinned on pairing. The tls:// dial reads Addr
//     and Pin from here.
//
// Nothing here talks to a network or holds a credential beyond the device key
// path the caller already knows: it is pure file and hash logic.
package pairing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// File names inside the data directory.
const (
	FileNamePending = "pair-pending.json"
	FileNameServers = "servers.json"
	// DeviceKeyName is this device own private key file (client side).
	DeviceKeyName = "device.key"

	// Schema is the layout version both files are written with.
	Schema = 1

	dirMode  = 0o700
	fileMode = 0o600
)

// Pending is one outstanding invitation to pair. Only the SHA-256 of the
// secret is stored: the pairing URL printed by "server pair" is the one place
// the secret exists in the clear.
type Pending struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Caps      []string  `json:"caps"`
	SecretSHA string    `json:"secret_sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PendingFile is pair-pending.json: the queue the server's pair handler
// redeems against.
type PendingFile struct {
	Schema  int       `json:"schema"`
	Pending []Pending `json:"pending"`
}

// Server is one entry of servers.json: a server this device has paired with.
type Server struct {
	Addr       string    `json:"addr"`
	Pin        string    `json:"pinned_fp"`
	ServerID   string    `json:"server_id,omitempty"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name,omitempty"`
	Kind       string    `json:"kind,omitempty"`
	Caps       []string  `json:"caps,omitempty"`
	PairedAt   time.Time `json:"paired_at"`
}

// Servers is servers.json.
type Servers struct {
	Schema  int      `json:"schema"`
	Servers []Server `json:"servers"`
}

// PendingPath is where the pending invitations live inside dir.
func PendingPath(dir string) string { return filepath.Join(dir, FileNamePending) }

// ServersPath is where this device's paired servers live inside dir.
func ServersPath(dir string) string { return filepath.Join(dir, FileNameServers) }

// DeviceKeyPath is where this device own private key lives inside dir.
func DeviceKeyPath(dir string) string { return filepath.Join(dir, DeviceKeyName) }

// HashSecret hashes a pairing secret in its canonical form: the base32 fragment
// of the pairing URL, trimmed and upper-cased. "server pair" and the server's
// pair handler hash the very string the client sent, so there is one definition
// of which secret matches which invitation.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(secret))))
	return hex.EncodeToString(sum[:])
}

// LoadPending reads pair-pending.json and drops the invitations that have
// expired. A missing file is an empty queue, not an error.
func LoadPending(dir string, now time.Time) (PendingFile, error) {
	pf := PendingFile{Schema: Schema}
	b, err := os.ReadFile(PendingPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pf, nil
		}
		return pf, err
	}
	var onDisk PendingFile
	if err := json.Unmarshal(b, &onDisk); err != nil {
		return pf, fmt.Errorf("%s: %w", FileNamePending, err)
	}
	for _, p := range onDisk.Pending {
		if now.Before(p.ExpiresAt) {
			pf.Pending = append(pf.Pending, p)
		}
	}
	return pf, nil
}

// SavePending writes pair-pending.json with 0600 through a temporary file in
// the same directory and a rename, so a crash never leaves half a queue.
func SavePending(dir string, pf PendingFile) error {
	pf.Schema = Schema
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(PendingPath(dir), append(b, '\n'), fileMode)
}

// UpsertPending adds one invitation, replacing any earlier one for the same
// device name (a re-run rotates the secret instead of piling invitations up).
func UpsertPending(dir string, p Pending, now time.Time) error {
	pf, err := LoadPending(dir, now)
	if err != nil {
		return err
	}
	kept := pf.Pending[:0]
	for _, old := range pf.Pending {
		if old.Name != p.Name {
			kept = append(kept, old)
		}
	}
	pf.Pending = append(kept, p)
	return SavePending(dir, pf)
}

// Redeem consumes an invitation: it reports the pending record whose secret
// hash matches, and removes it from the file so the secret works once. It is
// what the server's pair handler calls; a wrong or expired secret leaves the
// file untouched. The returned record is authoritative for name, kind and
// caps — never the values the client sent in the request.
func Redeem(dir, secret string, now time.Time) (Pending, bool, error) {
	// Read, match, rewrite is not one atomic step on disk, so two concurrent
	// redeems of the same secret could both see it. The server owns the data
	// directory and answers pair requests in one process, so an in-process
	// lock is enough to make a secret work exactly once; a second server on
	// the same directory is already refused by the single-instance lock.
	redeemMu.Lock()
	defer redeemMu.Unlock()
	pf, err := LoadPending(dir, now)
	if err != nil {
		return Pending{}, false, err
	}
	want := HashSecret(secret)
	idx := -1
	for i, p := range pf.Pending {
		if p.SecretSHA != "" && p.SecretSHA == want {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Pending{}, false, nil
	}
	hit := pf.Pending[idx]
	pf.Pending = append(pf.Pending[:idx], pf.Pending[idx+1:]...)
	if err := SavePending(dir, pf); err != nil {
		return Pending{}, false, err
	}
	return hit, true, nil
}

// redeemMu serialises Redeem inside the process (see the comment there).
var redeemMu sync.Mutex

// LoadServers reads servers.json. A missing file is an empty list.
func LoadServers(dir string) (Servers, error) {
	out := Servers{Schema: Schema}
	b, err := os.ReadFile(ServersPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return Servers{Schema: Schema}, fmt.Errorf("%s: %w", FileNameServers, err)
	}
	return out, nil
}

// UpsertServer records one paired server, replacing the entry with the same
// address so re-pairing a server does not leave a stale pin behind.
func UpsertServer(dir string, e Server) error {
	sf, err := LoadServers(dir)
	if err != nil {
		return err
	}
	replaced := false
	for i := range sf.Servers {
		if sf.Servers[i].Addr == e.Addr {
			sf.Servers[i] = e
			replaced = true
			break
		}
	}
	if !replaced {
		sf.Servers = append(sf.Servers, e)
	}
	sf.Schema = Schema
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(ServersPath(dir), append(b, '\n'), fileMode)
}

// FindServer returns the entry for addr, which is what the tls:// dial wants
// (the address to dial and the pin to check).
func FindServer(dir, addr string) (Server, bool, error) {
	sf, err := LoadServers(dir)
	if err != nil {
		return Server{}, false, err
	}
	for _, s := range sf.Servers {
		if s.Addr == addr {
			return s, true, nil
		}
	}
	return Server{}, false, nil
}

// writeFileAtomic writes b to path with mode, through a temporary file in the
// same directory and a rename: a reader never sees half a file.
func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hufu-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
