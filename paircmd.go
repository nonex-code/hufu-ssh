package main

// The pairing and device CLI: "hufu-ssh server pair", "hufu-ssh server device
// list|revoke" and "hufu-ssh connect <pair-url>". They are the operator's side
// of the pairing protocol (design round #121): the server owner invites a
// device with a one-time secret and a pin, the device redeems it over TLS and
// walks away with its own key and the server's pin.
//
// Nothing here runs a server: the accept loop belongs to internal/daemon (the
// pair request is answered there). These commands only write and read the
// files the two sides share: server.key / server.json / pair-pending.json on
// the server, device.key / servers.json on the client.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// File names inside the data directory.
const (
	pairPendingName = "pair-pending.json"
	clientServers   = "servers.json"
	deviceKeyName   = "device.key"
)

// pairPending is one outstanding invitation to pair. Only the SHA-256 of the
// secret is stored: the pairing URL printed by "server pair" is the one place
// the secret exists in the clear.
type pairPending struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Caps      []string  `json:"caps"`
	SecretSHA string    `json:"secret_sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

// pairPendingFile is pair-pending.json (0600): the queue the server's pair
// handler redeems against.
type pairPendingFile struct {
	Schema  int           `json:"schema"`
	Pending []pairPending `json:"pending"`
}

// pairPendingPath is where the pending invitations live inside dir.
func pairPendingPath(dir string) string { return filepath.Join(dir, pairPendingName) }

// hashPairSecret hashes a pairing secret in its canonical form (the base32
// fragment of the pairing URL, trimmed and upper-cased). Both "server pair"
// and the server's pair handler hash the string the client sent, so there is
// one definition of which secret matches which invitation.
func hashPairSecret(secret string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(secret))))
	return hex.EncodeToString(sum[:])
}

// loadPending reads pair-pending.json and drops the invitations that have
// expired. A missing file is an empty queue, not an error.
func loadPending(dir string, now time.Time) (pairPendingFile, error) {
	pf := pairPendingFile{Schema: 1}
	b, err := os.ReadFile(pairPendingPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pf, nil
		}
		return pf, err
	}
	var onDisk pairPendingFile
	if err := json.Unmarshal(b, &onDisk); err != nil {
		return pf, fmt.Errorf("%s: %w", pairPendingName, err)
	}
	for _, p := range onDisk.Pending {
		if now.Before(p.ExpiresAt) {
			pf.Pending = append(pf.Pending, p)
		}
	}
	return pf, nil
}

// savePending writes pair-pending.json with 0600 through a temporary file in
// the same directory and a rename, so a crash never leaves half a queue.
func savePending(dir string, pf pairPendingFile) error {
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(pairPendingPath(dir), append(b, '\n'), 0o600)
}

// writeFileAtomic writes b to path with mode, through a temporary file in the
// same directory and a rename: a reader never sees half a file.
func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, servconf.DirMode); err != nil {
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

// pairDeviceOut is the device block of "server pair". It is also the shape the
// pair request carries, minus the capabilities: those are decided on the
// server (see pairPending).
type pairDeviceOut struct {
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Caps []string `json:"caps"`
}

// pairOut is the JSON answer of "hufu-ssh server pair".
type pairOut struct {
	OK        bool          `json:"ok"`
	PairURL   string        `json:"pair_url"`
	Pin       string        `json:"pin"`
	Device    pairDeviceOut `json:"device"`
	ExpiresAt time.Time     `json:"expires_at"`
	Warning   string        `json:"warning,omitempty"`
}

// runServerPair issues one invitation: it reads (or creates) server.key, takes
// the server's SPKI pin, mints a one-time secret, records the invitation's
// hash and returns the pairing URL. name, kind and caps are decided here — on
// the server machine, by the operator — never by the device that redeems the
// secret.
func runServerPair(dir, name, kind string, capsIn []string, addr string, now time.Time) (pairOut, error) {
	name = strings.TrimSpace(name)
	kind = strings.TrimSpace(kind)
	if name == "" {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: "--device is required (a name the audit trail can show)"}
	}
	if !serverauth.KnownKind(kind) {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: fmt.Sprintf("unknown --kind %q (want desktop, cli, mcp, ai or agent)", kind)}
	}
	caps := serverauth.NormalizeCaps(capsIn)
	if err := serverauth.ValidateCaps(kind, caps); err != nil {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: err.Error()}
	}
	if err := servconf.CheckKeyPerm(dir); err != nil {
		return pairOut{}, err
	}
	key, load, _, err := serverauth.LoadOrGenerateServerKey(servconf.KeyPath(dir))
	if err != nil {
		return pairOut{}, err
	}
	serverID := "hufu-ssh-server"
	if sl, lerr := servconf.LoadServer(dir); lerr == nil && sl.Server != nil && sl.Server.ServerID != "" {
		serverID = sl.Server.ServerID
	}
	id, err := serverauth.NewIdentity(key, serverID, now)
	if err != nil {
		return pairOut{}, err
	}
	pin := id.Pin()
	secret, err := serverauth.NewPairSecret()
	if err != nil {
		return pairOut{}, err
	}
	pairURL, err := serverauth.EncodePairURL(addr, pin, secret)
	if err != nil {
		return pairOut{}, err
	}
	fragment := pairURL[strings.Index(pairURL, "#")+1:]
	expires := now.Add(serverauth.PairSecretTTL)

	pf, err := loadPending(dir, now)
	if err != nil {
		return pairOut{}, err
	}
	// One invitation per device name: issuing a second one replaces the first,
	// so a re-run simply rotates the secret instead of piling up invitations.
	kept := pf.Pending[:0]
	for _, p := range pf.Pending {
		if p.Name != name {
			kept = append(kept, p)
		}
	}
	pf.Pending = append(kept, pairPending{
		Name: name, Kind: kind, Caps: caps,
		SecretSHA: hashPairSecret(fragment), ExpiresAt: expires,
	})
	if err := savePending(dir, pf); err != nil {
		return pairOut{}, err
	}

	return pairOut{
		OK:        true,
		PairURL:   pairURL,
		Pin:       id.Fingerprint(),
		Device:    pairDeviceOut{Name: name, Kind: kind, Caps: caps},
		ExpiresAt: expires.UTC(),
		Warning:   load.Warning,
	}, nil
}
