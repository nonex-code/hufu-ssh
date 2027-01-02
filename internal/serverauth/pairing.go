package serverauth

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
)

// ErrPinMismatch reports that the server presented a certificate whose SPKI
// differs from the pinned fingerprint. Callers match it with errors.Is to tell
// "this is not the server I paired with" from any other handshake failure.
var ErrPinMismatch = errors.New("serverauth: server pin mismatch")

// pinVerifier is the client-side check both client configurations share: the
// server is accepted only when the SPKI of the certificate it presented equals
// the pinned fingerprint. It is the verification (chain checks are replaced by
// the pin; see ClientTLSConfig).
func pinVerifier(pin [PairPinBytes]byte) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("server presented no certificate")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return fmt.Errorf("server certificate: %v", err)
		}
		got := SPKIBytes(cert)
		if got != pin {
			return fmt.Errorf("%w: got %s, want %s", ErrPinMismatch, FormatPin(got), FormatPin(pin))
		}
		return nil
	}
}

// PairClientTLSConfig is the connecting side of a pairing connection: the
// device has no certificate yet (it is asking to be let in), so this config
// presents none and accepts the server only when its SPKI equals pin.
func PairClientTLSConfig(pin [PairPinBytes]byte) *tls.Config {
	return &tls.Config{
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: pinVerifier(pin),
	}
}

// ServerTLSConfigPairing is the listener configuration for a server that also
// accepts pairing connections. Unlike ServerTLSConfig it never rejects at the
// handshake: a client may have no certificate at all (the pairing case), or
// one the ledger does not know (a revoked device, a stranger). Such a
// connection is simply not a device — DeviceOf returns ok=false — and the
// accept loop must then allow it only the two operations an unpaired
// connection may use: hello and pair. A known device with legal capabilities
// is identified exactly as with ServerTLSConfig, through DeviceOf on the
// completed handshake.
//
// Use ServerTLSConfig instead when pairing is not wanted on the listener.
func ServerTLSConfigPairing(id *Identity, devices DeviceLookup) (*tls.Config, error) {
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
		// Requested, never required: the identity is settled after the
		// handshake by DeviceOf, and an unidentified connection is not
		// refused here but limited by the accept loop to hello and pair.
		ClientAuth: tls.RequestClientCert,
		VerifyPeerCertificate: func([][]byte, [][]*x509.Certificate) error {
			return nil
		},
	}, nil
}
