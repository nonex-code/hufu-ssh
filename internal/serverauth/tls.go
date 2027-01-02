package serverauth

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"time"
)

// Device is one paired client device as the transport layer sees it: the
// identity comes from the client certificate (its Ed25519 public key), never
// from the request body.
type Device struct {
	ID   string
	Name string
	Kind string
	Caps []string
}

// DeviceLookup resolves the Ed25519 public key of a client certificate to a
// paired device. It reads the server's device table (server.json devices[],
// held by internal/servconf); a device that was never paired, or was revoked,
// returns ok=false and the handshake fails.
type DeviceLookup func(pub ed25519.PublicKey) (Device, bool)

// TLSCertificate wraps the identity for crypto/tls.
func (id *Identity) TLSCertificate() (tls.Certificate, error) {
	if id == nil || id.Cert == nil || len(id.Key) != ed25519.PrivateKeySize || len(id.DER) == 0 {
		return tls.Certificate{}, errors.New("serverauth: incomplete identity")
	}
	return tls.Certificate{Certificate: [][]byte{id.DER}, PrivateKey: id.Key, Leaf: id.Cert}, nil
}

// ServerTLSConfig is the tls.Config of the server listener: TLS 1.3 only, a
// client certificate is required, and the certificate is checked against the
// device table rather than a CA. The certificate's dates are not consulted —
// the identity is the key (the pin), the way an SSH host key has no expiry; a
// revoked device is removed from the lookup, not expired.
//
// The device a connection belongs to is read with DeviceOf on the completed
// handshake; the handshake itself rejects anything the table does not know.
func ServerTLSConfig(id *Identity, devices DeviceLookup) (*tls.Config, error) {
	if id == nil || id.Cert == nil {
		return nil, errors.New("serverauth: nil server identity")
	}
	if devices == nil {
		return nil, errors.New("serverauth: nil device lookup")
	}
	cert, err := id.TLSCertificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyClientCert(rawCerts, devices)
		},
	}, nil
}

// ClientTLSConfig is the connecting side: it presents the device certificate
// and accepts the server only when the server's SPKI equals pin. A CA would
// not answer "is this the server I paired with?" — the pin does, so chain
// verification is replaced by the pin check below (InsecureSkipVerify).
func ClientTLSConfig(devKey ed25519.PrivateKey, deviceName string, pin [PairPinBytes]byte, now time.Time) (*tls.Config, error) {
	id, err := NewIdentity(devKey, deviceName, now)
	if err != nil {
		return nil, err
	}
	cert, err := id.TLSCertificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		// The pin check in VerifyPeerCertificate is the verification; see the
		// doc comment above.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("server presented no certificate")
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("server certificate: %v", err)
			}
			got := SPKIBytes(cert)
			if got != pin {
				return fmt.Errorf("server fingerprint %s does not match the pinned %s", FormatPin(got), FormatPin(pin))
			}
			return nil
		},
	}, nil
}

// DeviceOf returns the authenticated device of a completed handshake. It runs
// the same lookup the handshake did, so a caller never invents an identity out
// of the request body.
func DeviceOf(st *tls.ConnectionState, devices DeviceLookup) (Device, bool) {
	if st == nil || len(st.PeerCertificates) == 0 || devices == nil {
		return Device{}, false
	}
	pub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return Device{}, false
	}
	dev, ok := devices(pub)
	if !ok || dev.ID == "" {
		return Device{}, false
	}
	if err := ValidateCaps(dev.Kind, dev.Caps); err != nil {
		return Device{}, false
	}
	return dev, true
}

// verifyClientCert is the handshake check: a self-signed Ed25519 certificate
// whose key the device table knows and whose capabilities are legal.
func verifyClientCert(rawCerts [][]byte, devices DeviceLookup) error {
	if len(rawCerts) == 0 {
		return errors.New("client presented no certificate")
	}
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return fmt.Errorf("client certificate: %v", err)
	}
	// Not a chain: the device certificate signs itself, and nothing else.
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return fmt.Errorf("client certificate is not self-signed: %v", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return errors.New("client certificate does not carry an ed25519 key")
	}
	dev, ok := devices(pub)
	if !ok || dev.ID == "" {
		return errors.New("unpaired device")
	}
	if err := ValidateCaps(dev.Kind, dev.Caps); err != nil {
		return fmt.Errorf("device %s: %v", dev.ID, err)
	}
	return nil
}
