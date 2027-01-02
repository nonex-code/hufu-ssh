package serverauth

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// PairURLScheme is the scheme of a pairing URL.
const PairURLScheme = "hufu-pair"

// PairSecretTTL is how long a one-time pairing secret lives (design round
// #121: TTL 10 minutes, single use).
const PairSecretTTL = 10 * time.Minute

// Sizes of the pairing payload: the server's pin followed by the secret. A
// fragment of any other length is refused, so a truncated pin can never be
// accepted as a pin.
const (
	PairPinBytes    = 32
	PairSecretBytes = 16
	pairPayloadLen  = PairPinBytes + PairSecretBytes
)

var pairBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// Pair is the payload of a pairing URL: the endpoint to dial, the pin to
// check before anything is sent, and the one-time secret.
type Pair struct {
	Host   string
	Port   string
	Pin    [PairPinBytes]byte
	Secret []byte
}

// Addr is the host:port the client dials.
func (p Pair) Addr() string { return net.JoinHostPort(p.Host, p.Port) }

// Fingerprint renders the pin the way the server prints it.
func (p Pair) Fingerprint() string { return FormatPin(p.Pin) }

// EncodePairURL renders hufu-pair://host:port#<base32(pin||secret)>.
func EncodePairURL(addr string, pin [PairPinBytes]byte, secret []byte) (string, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "", fmt.Errorf("pair address %q: %v", addr, err)
	}
	if host == "" || port == "" {
		return "", fmt.Errorf("pair address %q needs a host and a port", addr)
	}
	if len(secret) != PairSecretBytes {
		return "", fmt.Errorf("pair secret must be %d bytes, got %d", PairSecretBytes, len(secret))
	}
	payload := make([]byte, 0, pairPayloadLen)
	payload = append(payload, pin[:]...)
	payload = append(payload, secret...)
	return PairURLScheme + "://" + net.JoinHostPort(host, port) + "#" + pairBase32.EncodeToString(payload), nil
}

// DecodePairURL parses a pairing URL. The fragment must decode to exactly
// PairPinBytes+PairSecretBytes bytes; lower-case base32 is accepted because
// people retype these strings.
func DecodePairURL(raw string) (Pair, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Pair{}, fmt.Errorf("pairing URL: %v", err)
	}
	if u.Scheme != PairURLScheme {
		return Pair{}, fmt.Errorf("pairing URL must start with %s://", PairURLScheme)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return Pair{}, fmt.Errorf("pairing URL has no host:port: %v", err)
	}
	if host == "" || port == "" {
		return Pair{}, errors.New("pairing URL needs a host and a port")
	}
	if u.Fragment == "" {
		return Pair{}, errors.New("pairing URL carries no pairing secret")
	}
	payload, err := pairBase32.DecodeString(strings.ToUpper(u.Fragment))
	if err != nil {
		return Pair{}, fmt.Errorf("pairing URL fragment is not base32: %v", err)
	}
	if len(payload) != pairPayloadLen {
		return Pair{}, fmt.Errorf("pairing URL fragment holds %d bytes, want %d", len(payload), pairPayloadLen)
	}
	p := Pair{Host: host, Port: port, Secret: append([]byte(nil), payload[PairPinBytes:]...)}
	copy(p.Pin[:], payload[:PairPinBytes])
	if len(p.Secret) != PairSecretBytes {
		return Pair{}, fmt.Errorf("pairing secret holds %d bytes, want %d", len(p.Secret), PairSecretBytes)
	}
	return p, nil
}

// NewPairSecret returns 16 random bytes for one pairing.
func NewPairSecret() ([]byte, error) {
	b := make([]byte, PairSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// SecretStore keeps the outstanding one-time pairing secrets in memory. A
// secret is single use and expires after the TTL: a replay of a used or
// expired secret is refused, not quietly accepted.
type SecretStore struct {
	mu      sync.Mutex
	ttl     time.Duration
	now     func() time.Time
	secrets map[string]time.Time // secret -> expiry
}

// NewSecretStore returns a store whose secrets live for ttl (PairSecretTTL
// when ttl is zero or negative).
func NewSecretStore(ttl time.Duration) *SecretStore {
	return NewSecretStoreAt(ttl, time.Now)
}

// NewSecretStoreAt is NewSecretStore with the clock handed in, so tests can
// move time instead of sleeping.
func NewSecretStoreAt(ttl time.Duration, now func() time.Time) *SecretStore {
	if ttl <= 0 {
		ttl = PairSecretTTL
	}
	if now == nil {
		now = time.Now
	}
	return &SecretStore{ttl: ttl, now: now, secrets: map[string]time.Time{}}
}

// Issue mints one secret and returns it as base32 (the form a pairing URL
// carries). The caller hands it to the person doing the pairing.
func (s *SecretStore) Issue() (string, error) {
	raw, err := NewPairSecret()
	if err != nil {
		return "", err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	if s.secrets == nil {
		s.secrets = map[string]time.Time{}
	}
	s.secrets[pairBase32.EncodeToString(raw)] = now.Add(s.ttl)
	return pairBase32.EncodeToString(raw), nil
}

// Redeem consumes a secret. It reports true only for a secret this store
// issued, that has not expired and has not been redeemed before; anything
// else leaves the store untouched and returns false.
func (s *SecretStore) Redeem(secret string) bool {
	key := strings.ToUpper(strings.TrimSpace(secret))
	if key == "" {
		return false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	exp, ok := s.secrets[key]
	if !ok {
		return false
	}
	delete(s.secrets, key)
	return now.Before(exp)
}

// Pending reports how many unexpired secrets are outstanding (doctor and
// tests; never a secret itself).
func (s *SecretStore) Pending() int {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	return len(s.secrets)
}

// pruneLocked drops the secrets that have already expired.
func (s *SecretStore) pruneLocked(now time.Time) {
	for k, exp := range s.secrets {
		if !now.Before(exp) {
			delete(s.secrets, k)
		}
	}
}
