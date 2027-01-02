package ipc

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// NetworkTLS is the network transport: TCP with TLS 1.3, the server pinned by
// its SPKI fingerprint and the client identified by its device certificate.
// A network connection must begin with a hello frame (see wire.LegacyAllowed).
const NetworkTLS = "tls"

// Client state files, under ~/.hufu-ssh (override with HUFU_STATE_DIR):
//
//	device.key    the device's Ed25519 private key, mode 0600
//	servers.json  {"servers":[{"addr":"10.0.0.5:7443","pinned_fp":"SHA256:...",
//	               "device_id":"dev-7f3a","device_name":"alice-laptop"}]}
//
// `hufu-ssh connect <pair-url>` writes both; the tls dialer here only reads
// them. device.key holds the 64-byte Ed25519 private key as standard base64 on
// one line (hex and PEM PKCS#8 are accepted too, so a key written by hand is
// not a hard error).
const (
	DeviceKeyFile   = "device.key"
	ServersFileName = "servers.json"
	stateDirEnv     = "HUFU_STATE_DIR"
)

// ServerEntry is one paired server in servers.json.
type ServerEntry struct {
	Addr       string `json:"addr"`
	PinnedFP   string `json:"pinned_fp"`
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
}

// ServersFile is the parsed servers.json.
type ServersFile struct {
	Servers []ServerEntry `json:"servers"`
}

// StateDir is where the client keeps device.key and servers.json.
func StateDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(stateDirEnv)); v != "" {
		return v, nil
	}
	return appdir.Dir()
}

// LoadServers reads servers.json. A missing file is an empty list, not an
// error: a client that never paired anything simply has nothing pinned.
func LoadServers(dir string) (ServersFile, error) {
	var f ServersFile
	data, err := os.ReadFile(filepath.Join(dir, ServersFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("%s: %w", ServersFileName, err)
	}
	return f, nil
}

// SaveServers writes servers.json atomically with mode 0600.
func SaveServers(dir string, f ServersFile) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ServersFileName+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, ServersFileName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadDeviceKey reads device.key.
func LoadDeviceKey(dir string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, DeviceKeyFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := parseDeviceKey(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

func parseDeviceKey(data []byte) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "-----BEGIN") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, errors.New("not a PEM block")
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ed, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("not an ed25519 key")
		}
		return ed, nil
	}
	for _, dec := range []func(string) ([]byte, error){
		func(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) },
		hex.DecodeString,
	} {
		if raw, err := dec(trimmed); err == nil {
			switch len(raw) {
			case ed25519.PrivateKeySize:
				return ed25519.PrivateKey(raw), nil
			case ed25519.SeedSize:
				return ed25519.NewKeyFromSeed(raw), nil
			}
		}
	}
	switch len(data) {
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(data), nil
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(data), nil
	}
	return nil, errors.New("unrecognised device key format")
}

// tlsClientConfigOverride is set by tests, and by a caller that already holds
// the identity and pin in memory (a pairing command).
var tlsClientConfigOverride func(addr string) (*tls.Config, error)

// SetTLSClientConfig installs an in-process tls.Config provider for tls
// endpoints and returns the previous one; nil restores the state files.
func SetTLSClientConfig(fn func(addr string) (*tls.Config, error)) func(addr string) (*tls.Config, error) {
	prev := tlsClientConfigOverride
	tlsClientConfigOverride = fn
	return prev
}

// clientTLSConfig builds the dialing tls.Config for addr from the client's own
// state: the device key and the server's pinned fingerprint.
func clientTLSConfig(addr string) (*tls.Config, error) {
	if tlsClientConfigOverride != nil {
		return tlsClientConfigOverride(addr)
	}
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	servers, err := LoadServers(dir)
	if err != nil {
		return nil, err
	}
	var entry *ServerEntry
	for i := range servers.Servers {
		if servers.Servers[i].Addr == addr {
			entry = &servers.Servers[i]
			break
		}
	}
	if entry == nil || strings.TrimSpace(entry.PinnedFP) == "" {
		return nil, fmt.Errorf("no pinned fingerprint for %s: pair this device first (hufu-ssh connect <pair-url>)", addr)
	}
	pin, err := serverauth.ParsePin(entry.PinnedFP)
	if err != nil {
		return nil, fmt.Errorf("pinned fingerprint for %s: %w", addr, err)
	}
	key, err := LoadDeviceKey(dir)
	if err != nil {
		return nil, fmt.Errorf("device key: %w", err)
	}
	name := entry.DeviceName
	if name == "" {
		name = "hufu-ssh client"
	}
	return serverauth.ClientTLSConfig(key, name, pin, time.Now())
}

func tlsDial(ctx context.Context, addr string) (net.Conn, error) {
	cfg, err := clientTLSConfig(addr)
	if err != nil {
		return nil, err
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{}, Config: cfg}
	return d.DialContext(ctx, "tcp", addr)
}

// ErrLegacyServer says the peer answered the hello frame as an unknown op: an
// older server (proto 1) that only speaks the one-shot path.
var ErrLegacyServer = errors.New("server speaks proto 1 only (no hello)")

// MuxSession is one mux-path connection to a server: hello has been exchanged
// and requests carry ids. It is the client half of internal/wire, enough for
// the one-shot commands the CLI issues.
type MuxSession struct {
	conn net.Conn
	rd   *wire.Reader
	Info wire.ServerInfo
	next int
}

// DialMux connects to ep and performs the hello exchange.
func DialMux(ctx context.Context, ep Endpoint) (*MuxSession, error) {
	conn, err := dialRetry(ctx, ep)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoDaemon, err)
	}
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	s := &MuxSession{conn: conn, rd: wire.NewReader(conn)}
	if err := s.hello(); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return s, nil
}

func (s *MuxSession) hello() error {
	hello := &wire.Hello{Op: wire.OpHello, Proto: wire.Proto, ProtoCaps: wire.ProtoCaps}
	if err := wire.Encode(s.conn, &wire.Frame{Kind: wire.KindHello, Hello: hello}); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}
	frame, err := s.rd.Next()
	if err != nil {
		return fmt.Errorf("read hello answer: %w", err)
	}
	if frame.Kind != wire.KindHelloAck || frame.HelloAck == nil {
		// A proto 1 server answers an object it does not know with a plain
		// proto.Response error (unknown op "hello"): report that as the
		// legacy server it is.
		var legacy proto.Response
		if uerr := json.Unmarshal(frame.Raw, &legacy); uerr == nil && legacy.Error != nil &&
			strings.Contains(legacy.Error.Message, "unknown op \"hello\"") {
			return ErrLegacyServer
		}
		return fmt.Errorf("unexpected frame %q answering hello", frame.Kind)
	}
	ack := frame.HelloAck
	if !ack.OK {
		if ack.Error != nil && strings.Contains(ack.Error.Message, `unknown op "hello"`) {
			return ErrLegacyServer
		}
		if ack.Error != nil {
			return fmt.Errorf("%s: %s", ack.Error.Code, ack.Error.Message)
		}
		return errors.New("server refused hello")
	}
	if ack.ServerInfo == nil {
		return errors.New("server accepted hello without server info")
	}
	if _, perr := wire.Negotiate(ack.ServerInfo.Proto, ack.ServerInfo.MinProto, wire.Proto); perr != nil {
		return fmt.Errorf("%s: %s", perr.Code, perr.Message)
	}
	s.Info = *ack.ServerInfo
	return nil
}

// Do sends one request and waits for its answer. Stream and event frames are
// skipped: this session is the one-shot CLI's, one request at a time.
func (s *MuxSession) Do(ctx context.Context, req proto.Request) (proto.Response, error) {
	s.next++
	id := fmt.Sprintf("c%d", s.next)
	if d, ok := ctx.Deadline(); ok {
		_ = s.conn.SetDeadline(d)
	} else {
		_ = s.conn.SetDeadline(time.Now().Add(10 * time.Minute))
	}
	if err := wire.Encode(s.conn, &wire.Frame{Kind: wire.KindRequest, Request: &wire.Request{ID: id, Request: req}}); err != nil {
		return proto.Response{}, fmt.Errorf("send request: %w", err)
	}
	for {
		frame, err := s.rd.Next()
		if err != nil {
			return proto.Response{}, fmt.Errorf("read answer: %w", err)
		}
		switch frame.Kind {
		case wire.KindResponse:
			if frame.Response == nil || frame.Response.ID != id {
				continue
			}
			return frame.Response.Resp, nil
		case wire.KindHelloAck:
			// server_info is answered with the hello structure (the envelope
			// has no id for it); keep the session's copy in sync.
			if frame.HelloAck != nil && frame.HelloAck.OK && frame.HelloAck.ServerInfo != nil {
				s.Info = *frame.HelloAck.ServerInfo
				return proto.Response{OK: true, Action: "server_info"}, nil
			}
		}
	}
}

// Close ends the session.
func (s *MuxSession) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

// roundTripTLS serves one RoundTrip over a network endpoint: a network
// connection is always mux (hello first), never the legacy one-shot path.
func roundTripTLS(ctx context.Context, ep Endpoint, req proto.Request) (proto.Response, error) {
	s, err := DialMux(ctx, ep)
	if err != nil {
		return proto.Response{}, err
	}
	defer s.Close()
	return s.Do(ctx, req)
}
