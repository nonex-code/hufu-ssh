package serverauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// ServerKeyMode is the only mode a key file may have. The file's name and
// directory are internal/servconf's business (KeyPath); this package works on
// the path its caller hands in, and verifies the mode is exactly this value
// (0400 is refused too: a key the owner cannot rewrite is a key a rotation
// cannot replace).
const ServerKeyMode os.FileMode = 0o600

// CertLifetime is how long the self-signed certificate stands in for the
// server's identity. The identity is the key (the SPKI pin), so the
// certificate is only an envelope for the public key: re-issuing it does not
// change the pin.
const CertLifetime = 365 * 24 * time.Hour

// GenerateServerKey returns a fresh Ed25519 key pair.
func GenerateServerKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// SaveServerKey writes the private key to path as a PKCS#8 PEM file with mode
// 0600, through a temporary file in the same directory and a rename, so a
// crash or a full disk never leaves half a key behind. The file is never
// written world-readable, not even for a moment.
func SaveServerKey(path string, key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize {
		return errors.New("not an ed25519 private key")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".server-key-*.tmp")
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
	if err := tmp.Chmod(ServerKeyMode); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(block); err != nil {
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

// KeyLoad is how the key file's permissions checked out.
//
// On a POSIX system the mode is verified and a file another account can read
// is refused outright (LoadServerKey returns an error): a key the operator
// cannot trust is not a key. Windows cannot express 0600 in os.FileMode (a
// writable file reports 0666, a read-only one 0444), so the key is trusted
// there and the caller is handed a Warning instead — the same rule
// internal/servconf applies to server.json. The Windows ACL check is still to
// do; until it lands the warning must reach the server's log.
type KeyLoad struct {
	PermChecked bool   // the mode was verified (POSIX)
	Warning     string // non-empty when the mode could not be verified (Windows)
}

// LoadServerKeyChecked reads the Ed25519 private key from path and reports how
// its permissions checked out. The private key never leaves the server.
func LoadServerKeyChecked(path string) (ed25519.PrivateKey, KeyLoad, error) {
	var info KeyLoad
	st, err := os.Stat(path)
	if err != nil {
		return nil, info, err
	}
	if st.IsDir() {
		return nil, info, fmt.Errorf("%s is a directory, not a key file", path)
	}
	if runtime.GOOS == "windows" {
		info.Warning = fmt.Sprintf("%s: permissions cannot be verified on windows (no acl check); mode reported as %04o", path, st.Mode().Perm())
	} else {
		if perm := st.Mode().Perm(); perm != ServerKeyMode {
			return nil, info, fmt.Errorf("%s has mode %04o; a server key must be %04o", path, perm, ServerKeyMode)
		}
		info.PermChecked = true
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, info, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, info, fmt.Errorf("%s: no PRIVATE KEY PEM block", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, info, fmt.Errorf("%s: %w", path, err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, info, fmt.Errorf("%s: not an ed25519 private key (%T)", path, parsed)
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, info, fmt.Errorf("%s: ed25519 key has %d bytes, want %d", path, len(key), ed25519.PrivateKeySize)
	}
	return key, info, nil
}

// LoadServerKey reads the Ed25519 private key from path, dropping the
// permission Warning. Use LoadServerKeyChecked when the warning has somewhere
// to go (the server's startup log).
func LoadServerKey(path string) (ed25519.PrivateKey, error) {
	key, _, err := LoadServerKeyChecked(path)
	return key, err
}

// LoadOrGenerateServerKey reads the key at path, or generates and saves one
// when the file does not exist. It returns the KeyLoad as well, because this
// is the server's startup path: a permission Warning has to reach the server's
// log, and a caller that only calls LoadServerKey would drop it. The private
// key never leaves the server.
func LoadOrGenerateServerKey(path string) (ed25519.PrivateKey, KeyLoad, bool, error) {
	var info KeyLoad
	if _, err := os.Stat(path); err == nil {
		key, load, lerr := LoadServerKeyChecked(path)
		return key, load, false, lerr
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, info, false, err
	}
	_, key, err := GenerateServerKey()
	if err != nil {
		return nil, info, false, err
	}
	if err := SaveServerKey(path, key); err != nil {
		return nil, info, false, err
	}
	if runtime.GOOS == "windows" {
		info.Warning = fmt.Sprintf("%s: permissions cannot be verified on windows (no acl check)", path)
	} else {
		info.PermChecked = true
	}
	return key, info, true, nil
}

// Identity is the server's own identity as the transport layer uses it: the
// key, the self-signed certificate that carries its public half, and the pin
// clients store on first pairing.
type Identity struct {
	Key  ed25519.PrivateKey
	Cert *x509.Certificate
	DER  []byte
}

// NewIdentity builds the self-signed identity for key with CN=name at now.
func NewIdentity(key ed25519.PrivateKey, name string, now time.Time) (*Identity, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("not an ed25519 private key")
	}
	cert, der, err := SelfSignedCert(key, name, now)
	if err != nil {
		return nil, err
	}
	return &Identity{Key: key, Cert: cert, DER: der}, nil
}

// SelfSignedCert builds a self-signed certificate for key and returns it with
// its DER bytes. The certificate is not a CA: it is the envelope a handshake
// needs, and the pin (the SPKI hash) is what a peer trusts.
func SelfSignedCert(key ed25519.PrivateKey, name string, now time.Time) (*x509.Certificate, []byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, nil, errors.New("not an ed25519 private key")
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(CertLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	return cert, der, nil
}

// Pin returns the raw SHA-256 of the certificate's SubjectPublicKeyInfo.
func (id *Identity) Pin() [32]byte {
	if id == nil || id.Cert == nil {
		return [32]byte{}
	}
	return SPKIBytes(id.Cert)
}

// Fingerprint returns the human-facing pin, "SHA256:<base64>".
func (id *Identity) Fingerprint() string {
	if id == nil || id.Cert == nil {
		return ""
	}
	return SPKIFingerprint(id.Cert)
}

// SPKIBytes returns the raw SHA-256 of the certificate's
// SubjectPublicKeyInfo — the 32 bytes a pairing URL carries and a client
// stores.
func SPKIBytes(cert *x509.Certificate) [32]byte {
	return sha256.Sum256(cert.RawSubjectPublicKeyInfo)
}

// FormatPin renders a raw pin as "SHA256:<base64>".
func FormatPin(pin [32]byte) string {
	return "SHA256:" + base64.StdEncoding.EncodeToString(pin[:])
}

// ParsePin reads a pin written by FormatPin and returns its raw bytes. It
// refuses anything else: a pin that was mistyped must never silently become a
// different pin.
func ParsePin(s string) ([32]byte, error) {
	var out [32]byte
	if len(s) < len("SHA256:") || s[:len("SHA256:")] != "SHA256:" {
		return out, fmt.Errorf("pin %q must start with SHA256:", s)
	}
	raw, err := base64.StdEncoding.DecodeString(s[len("SHA256:"):])
	if err != nil {
		return out, fmt.Errorf("pin %q: %v", s, err)
	}
	if len(raw) != len(out) {
		return out, fmt.Errorf("pin %q holds %d bytes, want %d", s, len(raw), len(out))
	}
	copy(out[:], raw)
	return out, nil
}

// SPKIFingerprint returns "SHA256:<base64(sha256(spki))>". It depends only on
// the public key, so a re-issued certificate (new serial, new dates) keeps the
// same fingerprint.
func SPKIFingerprint(cert *x509.Certificate) string {
	pin := SPKIBytes(cert)
	return FormatPin(pin)
}

// FingerprintOfDER parses a DER certificate and returns its SPKI fingerprint.
// It is what a peer's certificate becomes on the wire: bytes in, pin out.
func FingerprintOfDER(der []byte) (string, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", err
	}
	return SPKIFingerprint(cert), nil
}

// FingerprintOfKey returns the pin of an Ed25519 public key with no
// certificate around it. Useful for tests and for checking that a saved key
// still matches a stored pin.
func FingerprintOfKey(pub ed25519.PublicKey) (string, error) {
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	return FormatPin(sha256.Sum256(spki)), nil
}
