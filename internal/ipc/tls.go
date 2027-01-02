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
		// Both wrapped: callers tell "nothing listening" from "the server pin
		// did not match" (serverauth.ErrPinMismatch).
		return nil, fmt.Errorf("%w: %w", ErrNoDaemon, err)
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
