package daemon

// Web tokens: the bearer credential a browser holds. A token names one device
// of the server's device ledger (server.json) and grants exactly that device's
// kind and capabilities — never the local socket's. The token itself is
// printed once, at issue time, and only its SHA-256 is stored
// (<dataDir>/web-tokens.json, 0600); every WebSocket upgrade re-derives the
// device from that hash + the ledger, so `device revoke` takes effect at the
// next upgrade.
//
// Nothing here logs, audits or echoes a token. The callers log the device id
// and the refusal reason only, never the request URL (the browser may pass the
// token as ?access_token=).

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/version"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// webTokensFileName is the file beside server.json that holds token hashes.
const webTokensFileName = "web-tokens.json"

// webTokenBytes is the entropy of one bearer token.
const webTokenBytes = 32

// webTokenPrefix makes a token recognizable (so a secret scanner or a human
// can tell it apart from a password).
const webTokenPrefix = "hufu-web-"

// webTokenEntry is one device's token hash. The plaintext token is never
// stored anywhere.
type webTokenEntry struct {
	TokenSHA256 string `json:"token_sha256"`
	Created     string `json:"created"`
	Note        string `json:"note,omitempty"`
}

// webTokenFile is the whole store: device id -> token hash.
type webTokenFile struct {
	Version int                      `json:"version"`
	Tokens  map[string]webTokenEntry `json:"tokens"`

	// ignored is true when the file existed but its permissions could not be
	// trusted, so the store was read as empty (fail closed). warning says why,
	// or (on Windows, where the mode cannot be checked) that it could not be
	// verified (same rule as server.json).
	ignored bool
	warning string
}

// webTokensPath is <dataDir>/web-tokens.json.
func webTokensPath(dir string) string { return filepath.Join(dir, webTokensFileName) }

// webTokenHash is the stored form of a token: hex SHA-256.
func webTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newWebToken mints one token and its hash.
func newWebToken() (token, sum string, err error) {
	b := make([]byte, webTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("web token: %w", err)
	}
	token = webTokenPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return token, webTokenHash(token), nil
}

// webTokensPermOK applies the same trust rule server.json gets: on POSIX the
// mode must be exactly 0600; Windows cannot express that rule, so the file is
// trusted there with a warning (the ACL check is the same open item as
// server.json's).
func webTokensPermOK(mode os.FileMode, goos string) (ok bool, warning string) {
	if goos == "windows" {
		return true, "web-tokens.json permissions cannot be verified on windows (no acl check)"
	}
	if mode.Perm() == 0o600 {
		return true, ""
	}
	return false, fmt.Sprintf("web-tokens.json mode is %04o, want 0600: the file is ignored", mode.Perm())
}

// loadWebTokens reads the token store. A missing file is an empty store. A
// file whose permissions cannot be trusted is ignored (empty store, ignored=true +
// the reason), the way an untrusted server.json loses its device ledger.
func loadWebTokens(dir string) (out webTokenFile, err error) {
	out = webTokenFile{Version: 1, Tokens: map[string]webTokenEntry{}}
	if dir == "" {
		return out, nil
	}
	p := webTokensPath(dir)
	fi, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	ok, warning := webTokensPermOK(fi.Mode(), runtime.GOOS)
	if !ok {
		out.ignored, out.warning = true, warning
		return out, nil
	}
	out.warning = warning
	data, err := os.ReadFile(p)
	if err != nil {
		return out, err
	}
	var f webTokenFile
	if err := json.Unmarshal(data, &f); err != nil {
		return out, fmt.Errorf("parse %s: %w", webTokensFileName, err)
	}
	if f.Tokens == nil {
		f.Tokens = map[string]webTokenEntry{}
	}
	f.warning = warning
	return f, nil
}

// saveWebTokens writes the store atomically, 0600.
func saveWebTokens(dir string, f webTokenFile) error {
	if dir == "" {
		return errors.New("web tokens: no data directory")
	}
	if f.Version == 0 {
		f.Version = 1
	}
	if f.Tokens == nil {
		f.Tokens = map[string]webTokenEntry{}
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeStateFileAtomic(webTokensPath(dir), append(data, '\n'))
}

// WebTokenIssue is what IssueWebToken answers: the device the token belongs to
// and the token itself — shown this once, never stored in plaintext.
type WebTokenIssue struct {
	DeviceID   string   `json:"device_id"`
	DeviceName string   `json:"device_name"`
	Kind       string   `json:"kind"`
	Caps       []string `json:"caps"`
	Token      string   `json:"token"`
	// ExistingDevice is true when the ledger already held the device (the
	// token was rotated for it); false when the device entry was added now.
	ExistingDevice bool   `json:"existing_device"`
	DataDir        string `json:"data_dir"`
}

// IssueWebToken adds (or finds by name) one device in the server's ledger and
// writes a fresh bearer token hash for it. It is what `hufu-ssh server
// web-token` calls: the token is returned once and never stored.
//
// The device is validated with the same rules a paired device is held to
// (serverauth.ValidateCaps): a machine kind (ai / mcp) can never be given a
// human-only capability, and an unknown kind or capability is refused.
func IssueWebToken(dir, name, kind string, caps []string) (WebTokenIssue, error) {
	name = strings.TrimSpace(name)
	kind = strings.ToLower(strings.TrimSpace(kind))
	if dir == "" {
		return WebTokenIssue{}, errors.New("a data directory is required (--data-dir, or the vault's directory)")
	}
	if name == "" {
		return WebTokenIssue{}, errors.New("a device name is required (--device NAME)")
	}
	if !serverauth.KnownKind(kind) {
		return WebTokenIssue{}, fmt.Errorf("unknown device kind %q (want one of %s)", kind, strings.Join(serverauth.AllKinds, ", "))
	}
	caps = serverauth.NormalizeCaps(caps)
	if err := serverauth.ValidateCaps(kind, caps); err != nil {
		return WebTokenIssue{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return WebTokenIssue{}, err
	}
	load, err := servconf.LoadServer(dir)
	if err != nil {
		return WebTokenIssue{}, err
	}
	if load.Exists && !load.PermOK {
		msg := "server.json permissions are not trusted"
		if load.Warning != "" {
			msg += ": " + load.Warning
		}
		return WebTokenIssue{}, errors.New(msg + "; refusing to rewrite the ledger")
	}
	srv := load.Server
	if srv == nil {
		srv, err = servconf.NewServer(version.Value)
		if err != nil {
			return WebTokenIssue{}, err
		}
	}

	existing := false
	idx := -1
	for i := range srv.Devices {
		if srv.Devices[i].Name == name {
			idx = i
			break
		}
	}
	var id string
	switch {
	case idx >= 0 && srv.Devices[idx].Revoked:
		return WebTokenIssue{}, fmt.Errorf("device %q (%s) is revoked: pick another name, or a new entry", name, srv.Devices[idx].ID)
	case idx >= 0 && srv.Devices[idx].Kind != kind:
		return WebTokenIssue{}, fmt.Errorf("device %q is already paired as kind %q: pick another name", name, srv.Devices[idx].Kind)
	case idx >= 0:
		existing = true
		id = srv.Devices[idx].ID
		srv.Devices[idx].Caps = caps
	default:
		id = "dev-" + newID()[:12]
		srv.Devices = append(srv.Devices, servconf.Device{
			ID: id, Name: name, Kind: kind, Caps: caps, Created: time.Now().UTC(),
		})
	}

	tokens, err := loadWebTokens(dir)
	if err != nil {
		return WebTokenIssue{}, err
	}
	if tokens.ignored {
		// An untrusted token file is never rewritten: the writer would seal a
		// file whose contents another account may have chosen.
		return WebTokenIssue{}, errors.New(tokens.warning + "; refusing to rewrite the token store")
	}
	token, sum, err := newWebToken()
	if err != nil {
		return WebTokenIssue{}, err
	}
	if err := servconf.SaveServer(dir, srv); err != nil {
		return WebTokenIssue{}, err
	}
	tokens.Tokens[id] = webTokenEntry{TokenSHA256: sum, Created: time.Now().UTC().Format(time.RFC3339), Note: name}
	if err := saveWebTokens(dir, tokens); err != nil {
		return WebTokenIssue{}, err
	}
	return WebTokenIssue{
		DeviceID: id, DeviceName: name, Kind: kind, Caps: caps,
		Token: token, ExistingDevice: existing, DataDir: dir,
	}, nil
}

// WebDeviceFromToken resolves one bearer token to the device it grants: the
// token hash must be in web-tokens.json and the device it names must still be
// in the ledger and not revoked. Kind and capabilities come from the ledger —
// the only thing a token selects is which device entry it is.
//
// The error text is safe to log: it never contains the token.
func (s *Server) WebDeviceFromToken(token string) (wire.DeviceIdentity, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return wire.DeviceIdentity{}, errors.New("no bearer token")
	}
	dir := s.deviceLedgerDir()
	if dir == "" {
		return wire.DeviceIdentity{}, errors.New("no data directory to read the token store from")
	}
	tokens, err := loadWebTokens(dir)
	if err != nil {
		return wire.DeviceIdentity{}, err
	}
	if tokens.ignored {
		return wire.DeviceIdentity{}, errors.New("web tokens are not trusted: " + tokens.warning)
	}
	sum := []byte(webTokenHash(token))
	matched := ""
	for id, e := range tokens.Tokens {
		// Every entry is compared; the loop does not stop at the match, so the
		// time taken does not say which device matched.
		if subtle.ConstantTimeCompare([]byte(e.TokenSHA256), sum) == 1 {
			matched = id
		}
	}
	if matched == "" {
		return wire.DeviceIdentity{}, errors.New("unknown web token")
	}
	dev, ok := s.webDeviceByID(matched)
	if !ok {
		return wire.DeviceIdentity{}, errors.New("the device this token names is not in the ledger (revoked?)")
	}
	// Defense in depth: the ledger entry must still be a valid device.
	if err := serverauth.ValidateCaps(dev.Kind, dev.Caps); err != nil {
		return wire.DeviceIdentity{}, fmt.Errorf("ledger device %s is invalid: %v", dev.ID, err)
	}
	return wire.DeviceIdentity{ID: dev.ID, Name: dev.Name, Kind: dev.Kind, Caps: append([]string(nil), dev.Caps...)}, nil
}

// webDeviceByID looks a device up by id in the device ledger (server.json),
// skipping revoked entries. It is the one place a browser device is resolved,
// so a token (or a gateway) can never name a device the ledger does not hold.
func (s *Server) webDeviceByID(id string) (serverauth.Device, bool) {
	if s.net != nil && s.net.Ledger != nil {
		return s.net.Ledger.ByID(id)
	}
	dir := s.deviceLedgerDir()
	if dir == "" {
		return serverauth.Device{}, false
	}
	load, err := servconf.LoadServer(dir)
	if err != nil {
		return serverauth.Device{}, false
	}
	for _, d := range load.TrustedDevices() {
		if d.ID == id && !d.Revoked {
			return serverauth.Device{ID: d.ID, Name: d.Name, Kind: d.Kind, Caps: append([]string(nil), d.Caps...)}, true
		}
	}
	return serverauth.Device{}, false
}

// webTokenDevices reports which device ids have a token on file (for
// device_list: a browser device can be revoked like any other).
func (s *Server) webTokenDevices() map[string]bool {
	out := map[string]bool{}
	tokens, err := loadWebTokens(s.deviceLedgerDir())
	if err != nil {
		return out
	}
	for id := range tokens.Tokens {
		out[id] = true
	}
	return out
}

// revokeWebToken drops the token of one device from the store (best effort: a
// device that is revoked in the ledger is refused at the next upgrade even if
// its hash is still on file).
func (s *Server) revokeWebToken(id string) {
	dir := s.deviceLedgerDir()
	if dir == "" {
		return
	}
	tokens, err := loadWebTokens(dir)
	if err != nil || tokens.ignored {
		return
	}
	if _, ok := tokens.Tokens[id]; !ok {
		return
	}
	delete(tokens.Tokens, id)
	_ = saveWebTokens(dir, tokens)
}
