// Package servconf owns the two plaintext JSON files a hufu-ssh server keeps
// outside the vault, because both must be readable while the vault is still
// locked:
//
//   - server.json — the server's identity, its device ledger and the
//     security switches (schema, server_id, allow_remote_unlock, devices[]).
//     Losing or corrupting this file is a start-up failure: the server would
//     forget which devices are paired and forget its own unlock policy.
//   - server-state.json — disposable runtime state (last_seen, last_addr, the
//     unlock failure counters). It is written often, is never part of a
//     backup, and losing it only means "never seen before, not locked".
//
// The two files deliberately do NOT share a load or save helper: a
// server.json failure must make the caller refuse to start, a
// server-state.json failure is logged and ignored. A shared ignore-error
// helper would make it far too easy to apply the wrong rule to the wrong
// file, so each file has its own two functions.
//
// Nothing here does crypto: the server key pair belongs to
// internal/serverauth, and the capability and device-kind vocabularies belong
// there too. servconf treats Device.Caps and Device.Kind as opaque strings so
// there is exactly one place that decides what a capability or a kind means.
package servconf

import (
	"os"
	"path/filepath"
)

const (
	// SchemaVersion is the layout version of server.json this binary reads
	// and writes. A file with a higher schema is refused rather than guessed
	// at (see CheckSchema).
	SchemaVersion = 1

	// ServerFileName holds the identity, the device ledger and the security
	// switches. It lives in the server's data directory.
	ServerFileName = "server.json"
	// StateFileName holds the disposable runtime state.
	StateFileName = "server-state.json"
	// KeyFileName is the server's TLS key material. Only its name and its
	// permission rule live here; the key itself belongs to
	// internal/serverauth.
	KeyFileName = "server.key"

	// FileMode is the mode every file in this package is written with: owner
	// read/write, nothing for group or other.
	FileMode = 0o600
	// DirMode is the mode a data directory is created with.
	DirMode = 0o700
)

// ServerPath is the path of server.json inside dir.
func ServerPath(dir string) string { return filepath.Join(dir, ServerFileName) }

// StatePath is the path of server-state.json inside dir.
func StatePath(dir string) string { return filepath.Join(dir, StateFileName) }

// perm0600 reports whether mode is exactly owner read/write and nothing else.
//
// It is the only helper the two files share, on purpose: a predicate carries
// no error handling, so sharing it cannot blur the two files' different
// failure rules.
func perm0600(mode os.FileMode) bool { return mode.Perm() == FileMode }
