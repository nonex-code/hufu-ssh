package ipc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// NetworkTLS is the network transport: TCP with TLS 1.3, the server pinned by
// its SPKI fingerprint and the client identified by its device certificate.
// A network connection must begin with a hello frame (see wire.LegacyAllowed).
const NetworkTLS = "tls"

// stateDirEnv overrides the client state directory (tests, and a device that
// keeps its key somewhere other than ~/.hufu-ssh).
const stateDirEnv = "HUFU_STATE_DIR"

// StateDir is where the client keeps its pairing state: servers.json (the
// pinned servers, see internal/pairing) and device.key (its own Ed25519 key,
// read with serverauth.LoadServerKey). `hufu-ssh connect <pair-url>` writes
// both; the dialer here only reads them.
func StateDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(stateDirEnv)); v != "" {
		return v, nil
	}
	return appdir.Dir()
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
// pairing state: the entry of servers.json (internal/pairing: the pinned
// fingerprint and the device name) and device.key (serverauth's format).
func clientTLSConfig(addr string) (*tls.Config, error) {
	if tlsClientConfigOverride != nil {
		return tlsClientConfigOverride(addr)
	}
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	entry, ok, err := pairing.FindServer(dir, addr)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(entry.Pin) == "" {
		return nil, fmt.Errorf("no pinned fingerprint for %s: pair this device first (hufu-ssh connect <pair-url>)", addr)
	}
	pin, err := serverauth.ParsePin(entry.Pin)
	if err != nil {
		return nil, fmt.Errorf("pinned fingerprint for %s: %w", addr, err)
	}
	key, err := serverauth.LoadServerKey(pairing.DeviceKeyPath(dir))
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
//
// Defensive only: a tls:// listener built by this build serves proto 2 by
// construction (its first frame must be hello or pair), so nothing on the
// network can answer this today. It exists so that a proto 1 peer met on the
// same transport by some future mixed deployment can still be told apart from
// a refusal; wire.LegacyAllowed keeps proto 1 off the network meanwhile.
var ErrLegacyServer = errors.New("server speaks proto 1 only (no hello)")

// DialMux connects to ep and performs the hello exchange.
func DialMux(ctx context.Context, ep Endpoint) (*MuxSession, error) {
	conn, err := dialRetry(ctx, ep)
	if err != nil {
		// Both wrapped: callers tell "nothing listening" from "the server pin
		// did not match" (serverauth.ErrPinMismatch).
		return nil, fmt.Errorf("%w: %w", ErrNoDaemon, err)
	}
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	s := newMuxSession(conn, wire.NewReader(conn))
	if err := s.hello(); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	// One reader goroutine owns the connection from here on: responses,
	// stream chunks and subscription events are dispatched by the frame's id
	// or sub (see mux.go).
	go s.readLoop()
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

// Close ends the session: the connection goes, the reader stops, and every
// waiting request or subscription is woken with ErrSessionClosed.
func (s *MuxSession) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		err = s.conn.Close()
	})
	return err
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
