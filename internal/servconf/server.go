package servconf

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
)

// Server is server.json: what the server knows about itself and about the
// devices it has paired, kept outside the vault because it must be readable
// while the vault is still locked.
//
// It carries no secrets: the device entries hold public keys and capability
// names only, and the private half of a device key never leaves the client.
type Server struct {
	// Schema is the layout version; see SchemaVersion and CheckSchema.
	Schema int `json:"schema"`
	// ServerID is generated once, on first start, and never changes: clients
	// key their local per-server state by it.
	ServerID string `json:"server_id"`
	// CreatedAt is when this server identity was created (UTC).
	CreatedAt time.Time `json:"created_at"`
	// ServerVersion is the binary version that last wrote the file. It is
	// informational; it never decides a compatibility question (the protocol
	// integer does).
	ServerVersion string `json:"server_version,omitempty"`
	// AllowRemoteUnlock lets a paired device with the admin capability send
	// the unlock passphrase over TLS. It is read while the vault is locked,
	// which is why it lives here and not in the vault. Changing it is a
	// server-machine-only action and takes effect on the next start.
	AllowRemoteUnlock bool `json:"allow_remote_unlock"`
	// Devices is the pairing ledger. Revoked entries stay in the list so the
	// audit trail can still name them.
	Devices []Device `json:"devices,omitempty"`
}

// Device is one paired client in the server's ledger.
//
// Kind and Caps are opaque strings to this package: the vocabulary lives in
// internal/serverauth and nowhere else. Kind is one of its five device kinds
// (desktop, cli, mcp, ai, agent -- serverauth.AllKinds); a transport pseudo
// kind such as "local" is never a ledger entry. Caps are its seven capability
// names (read, exec, session, forward, approve, audit, admin), together with the
// rule that an mcp/ai device is refused the human-only ones whatever its
// ledger entry says.
//
// servconf stores both and never validates either, so there is exactly one
// definition of what a kind or a capability means. The cross-package test that
// pins the two lists together belongs where both packages exist (once they
// land on main), not here: this package imports nothing but the standard
// library.
type Device struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	PubKey  string    `json:"pubkey"`
	Caps    []string  `json:"caps,omitempty"`
	Created time.Time `json:"created"`
	Revoked bool      `json:"revoked,omitempty"`
}

// Schema errors, both of which mean "refuse to start".
var (
	// ErrSchemaTooNew means the file was written by a newer server. An older
	// binary must not rewrite it: that would silently drop whatever the newer
	// layout added.
	ErrSchemaTooNew = errors.New("servconf: server.json schema is newer than this binary supports")
	// ErrSchemaUnknown means the file carries no usable schema number, so
	// there is no basis for reading it.
	ErrSchemaUnknown = errors.New("servconf: server.json has no usable schema")
)

// ServerLoad is what LoadServer found on disk.
type ServerLoad struct {
	// Server is the parsed file, with its security fields already zeroed
	// when PermOK is false. It is nil when Exists is false.
	Server *Server
	// Exists reports whether server.json was present at all. A missing file
	// is the normal first start, not an error.
	Exists bool
	// PermOK reports whether the security fields (allow_remote_unlock and
	// devices[]) may be trusted; see trustPerms.
	PermOK bool
	// Warning is non-empty when the file was readable but the caller must be
	// told: either the mode was wrong and the security fields were ignored, or
	// the platform cannot verify the mode at all. The caller logs it; on POSIX
	// the caller must also refuse to bind a remote address while it is set.
	Warning string
}

// RemoteUnlockAllowed reports whether a remote unlock may be attempted: the
// file must have been trusted and the switch must be on. Anything unclear is
// a no.
func (l ServerLoad) RemoteUnlockAllowed() bool {
	return l.PermOK && l.Server != nil && l.Server.AllowRemoteUnlock
}

// TrustedDevices returns the pairing ledger, or nothing at all when the file's
// permissions could not be trusted.
func (l ServerLoad) TrustedDevices() []Device {
	if !l.PermOK || l.Server == nil {
		return nil
	}
	return append([]Device(nil), l.Server.Devices...)
}

// trustPerms decides whether the security fields of server.json may be
// trusted, given the mode found on disk and the OS the server runs on.
//
// On POSIX the rule is exact: only 0600 is trusted. Any group or other bit
// means another local user could have edited the device ledger or the
// remote-unlock switch, so both are ignored.
//
// Windows cannot express that rule in os.FileMode: Go reports 0666 for any
// writable file and 0444 for a read-only one, so a 0600 file cannot be told
// apart from a 0666 one. The file is therefore trusted there and the caller
// is told the guarantee was not verified. Checking the ACL belongs with the
// rest of the Windows credential work, not here.
//
// Until that check exists, a server that puts a network listener on Windows
// must not act on allow_remote_unlock=true: the warning this function returns
// is the flag the caller has to honour (and to print at start-up and in
// server doctor), so that remote unlock is never opened on a file whose
// permissions nobody verified.
//
// It is a pure function of (mode, goos) so tests can drive both branches on
// any platform.
func trustPerms(mode os.FileMode, goos string) (ok bool, warning string) {
	if goos == "windows" {
		return true, "server.json permissions cannot be verified on windows (no acl check)"
	}
	if perm0600(mode) {
		return true, ""
	}
	return false, fmt.Sprintf("server.json must be mode %#o but is %#o: allow_remote_unlock and devices[] are ignored",
		FileMode, mode.Perm())
}

// LoadServer reads server.json from dir.
//
// A missing file returns a zero ServerLoad with no error: that is the first
// start. Any other failure (an unreadable or unparsable file) is returned so
// the caller refuses to start: guessing here would mean running with a device
// ledger nobody can vouch for.
//
// A file this binary cannot read -- a schema newer than SchemaVersion, or no
// schema at all -- is an error too, and it is refused here rather than left to
// a second call: a caller that forgot CheckSchema would otherwise start on a
// layout it does not understand.
//
// A file whose mode is not 0600 (on POSIX) is still returned, but with
// AllowRemoteUnlock forced false and Devices emptied, PermOK false and a
// Warning: the caller may keep running on identity alone, but must not act on
// the security fields.
func LoadServer(dir string) (ServerLoad, error) { return loadServerFor(dir, runtime.GOOS) }

// loadServerFor is LoadServer with the platform passed in, so the POSIX and
// Windows rules are both testable on either platform.
func loadServerFor(dir, goos string) (ServerLoad, error) {
	path := ServerPath(dir)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ServerLoad{}, nil
		}
		return ServerLoad{}, fmt.Errorf("servconf: stat %s: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ServerLoad{}, fmt.Errorf("servconf: read %s: %w", path, err)
	}
	var s Server
	if err := json.Unmarshal(data, &s); err != nil {
		return ServerLoad{}, fmt.Errorf("servconf: parse %s: %w", path, err)
	}
	// Refuse a layout this binary does not understand, here and not only in
	// CheckSchema: that second call is easy to forget, and forgetting it would
	// mean starting up on a newer schema.
	if err := CheckSchema(&s); err != nil {
		return ServerLoad{}, fmt.Errorf("servconf: %s: %w", path, err)
	}
	ok, warning := trustPerms(info.Mode(), goos)
	out := ServerLoad{Server: &s, Exists: true, PermOK: ok, Warning: warning}
	if !ok {
		// The security fields are not trusted: take the safe reading of both.
		out.Server.AllowRemoteUnlock = false
		out.Server.Devices = nil
	}
	return out, nil
}

// SaveServer writes server.json atomically with mode 0600.
//
// This is the one save in this package whose error the caller must act on: a
// server that cannot persist its device ledger or its unlock switch must
// refuse to start rather than run on a policy it cannot keep. It is
// deliberately not shared with SaveState, which has the opposite rule.
func SaveServer(dir string, s *Server) error {
	if s == nil {
		return errors.New("servconf: nil server")
	}
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("servconf: create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("servconf: marshal server.json: %w", err)
	}
	data = append(data, '\n')

	path := ServerPath(dir)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, FileMode)
	if err != nil {
		return fmt.Errorf("servconf: write %s: %w", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("servconf: write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("servconf: sync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: close %s: %w", tmp, err)
	}
	// The mode passed to OpenFile is filtered by the umask, so set it again
	// explicitly: the file must be 0600 whatever the umask says.
	if err := os.Chmod(tmp, FileMode); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: replace %s: %w", path, err)
	}
	return nil
}

// CheckSchema reports whether this binary can use the loaded file.
//
// A newer schema is a refusal, not a guess: an older binary that rewrote the
// file would drop whatever the newer layout added. A missing or zero schema is
// refused for the same reason: there is no basis for reading it.
func CheckSchema(s *Server) error {
	if s == nil {
		return ErrSchemaUnknown
	}
	switch {
	case s.Schema <= 0:
		return fmt.Errorf("%w: schema %d", ErrSchemaUnknown, s.Schema)
	case s.Schema > SchemaVersion:
		return fmt.Errorf("%w: file is schema %d, this binary supports %d", ErrSchemaTooNew, s.Schema, SchemaVersion)
	}
	return nil
}

// NewServerID returns a fresh server id: "srv-" and 16 hex characters, which
// is random enough to be unique and short enough to print in a pairing URL.
func NewServerID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("servconf: server id: %w", err)
	}
	return "srv-" + hex.EncodeToString(b[:]), nil
}

// NewServer builds the file a first start writes: schema 1, a fresh server id,
// remote unlock off and an empty device ledger.
func NewServer(version string) (*Server, error) {
	id, err := NewServerID()
	if err != nil {
		return nil, err
	}
	return &Server{
		Schema:        SchemaVersion,
		ServerID:      id,
		CreatedAt:     time.Now().UTC(),
		ServerVersion: version,
	}, nil
}
