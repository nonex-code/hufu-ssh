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
		// No pin or no device key: this client is not paired. Nothing was sent,
		// and nothing is listening that we could autostart — report it as an
		// auth problem rather than "the daemon is down".
		return nil, fmt.Errorf("%w: %w", ErrAuthFailed, err)
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		// Nothing accepted the connection: that is the one "not there" case.
		return nil, fmt.Errorf("%w: %v", ErrNoDaemon, err)
	}
	tc := tls.Client(raw, cfg)
	if herr := tc.HandshakeContext(ctx); herr != nil {
		raw.Close()
		// The server answered and the handshake failed: its pin did not match
		// (serverauth.ErrPinMismatch) or it rejected our certificate. Both
		// sentinels stay reachable through errors.Is.
		return nil, fmt.Errorf("%w: %w", ErrAuthFailed, herr)
	}
	return tc, nil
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

// ErrAuthFailed means the server was reached and refused us: the server's pin
// did not match, the certificate was rejected, or the ledger does not know
// this device (revoked, or never paired). It is never "the daemon is down":
// callers map it onto the auth exit code, and it must never trigger the local
// autostart.
var ErrAuthFailed = errors.New("server refused this device")

// ErrVersionMismatch says the server refused this client's protocol version
// (wire.Negotiate answered proto.ErrUnsupported: the client is too old for
// that server). The message still starts with "unsupported:" so a caller that
// matched the prefix keeps working.
var ErrVersionMismatch = errors.New("server refused this protocol version")

// DialMux connects to ep and performs the hello exchange. It works on every
// endpoint: the local IPC socket (unix socket or Windows named pipe) and the
// tls:// network transport. The hello declares no client program; DialMuxAs is
// the same dial with a client name and version.
func DialMux(ctx context.Context, ep Endpoint) (*MuxSession, error) {
	return DialMuxAs(ctx, ep, wire.ClientInfo{})
}

// DialMuxAs is DialMux with the client program named in the hello frame:
// client.Name and client.Version travel in hello's "client" (wire.ClientInfo).
// A server that attributes a local connection by what the client declared
// needs this: the daemon reads first.Hello.Client.Name (opcap.SourceForLocal),
// where "hufu-gui" is what records the connection as the GUI rather than a
// CLI. A caller with nothing to declare passes an empty ClientInfo, which is
// what DialMux does.
func DialMuxAs(ctx context.Context, ep Endpoint, client wire.ClientInfo) (*MuxSession, error) {
	conn, err := DialTransport(ctx, ep)
	if err != nil {
		// The transport already says which kind of failure this is: ErrNoDaemon
		// when nothing accepted the connection (a local dial failure is wrapped
		// as one by DialTransport), ErrAuthFailed when the server refused the
		// device or its pin did not match. Passing it through unchanged keeps
		// the two apart (and keeps "daemon is down" away from a pin mismatch,
		// which must not trigger the local autostart).
		return nil, err
	}
	return DialMuxConn(ctx, conn, client)
}

// DialMuxConn is DialMuxAs on a connection the caller already opened: it
// performs the hello exchange (declaring client) and starts the reader that
// dispatches the frames from there on. It is how a transport that is not an
// ipc endpoint joins the mux protocol — the browser's WebSocket (GOOS=js)
// speaks it over the web gateway (internal/webgate), which is a plain net.Conn.
//
// The connection is owned by the session from here on: a refused hello (or any
// error during the handshake) closes it before the error is returned, the same
// way DialMuxAs does.
func DialMuxConn(ctx context.Context, conn net.Conn, client wire.ClientInfo) (*MuxSession, error) {
	if conn == nil {
		return nil, errors.New("DialMuxConn needs a connection")
	}
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	s := newMuxSession(conn, wire.NewReader(conn))
	s.client = client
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
	hello := &wire.Hello{Op: wire.OpHello, Proto: wire.Proto, ProtoCaps: wire.ProtoCaps, Client: s.client}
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
			msg := fmt.Sprintf("%s: %s", ack.Error.Code, ack.Error.Message)
			switch ack.Error.Code {
			case proto.ErrAuth, proto.ErrLocked, proto.ErrHostKey, proto.ErrUnlockRequired, proto.ErrBlocked:
				// The server is up and does not accept this device.
				return fmt.Errorf("%w: %s", ErrAuthFailed, msg)
			case proto.ErrUnsupported:
				return fmt.Errorf("%s (%w)", msg, ErrVersionMismatch)
			}
			return errors.New(msg)
		}
		return fmt.Errorf("%w: server refused hello", ErrAuthFailed)
	}
	if ack.ServerInfo == nil {
		return errors.New("server accepted hello without server info")
	}
	if _, perr := wire.Negotiate(ack.ServerInfo.Proto, ack.ServerInfo.MinProto, wire.Proto); perr != nil {
		// Kept starting with "unsupported:" for callers matching that prefix;
		// errors.Is(err, ErrVersionMismatch) is the structured way.
		return fmt.Errorf("%s: %s (%w)", perr.Code, perr.Message, ErrVersionMismatch)
	}
	s.Info = *ack.ServerInfo
	return nil
}

// Decide answers one pending approval over this session. id is the approval id
// (from an approval_request event or an approval_list reply). The reply is OK,
// or carries the server's error — approval_already_decided when somebody else
// answered first.
func (s *MuxSession) Decide(ctx context.Context, id string, allow bool) (proto.Response, error) {
	if strings.TrimSpace(id) == "" {
		return proto.Response{}, errors.New("decide needs the approval id")
	}
	return s.Do(ctx, proto.Request{Op: proto.OpDecide, Approval: id, Allow: &allow})
}

// Unlock sends the master passphrase to open a locked vault over this session.
// Only a paired admin device on a server with server.allow_remote_unlock may
// use it; the reply is OK, or the server's error (blocked when the switch is
// off or the device is not human, auth_failed for a wrong passphrase).
func (s *MuxSession) Unlock(ctx context.Context, passphrase string) (proto.Response, error) {
	if passphrase == "" {
		return proto.Response{}, errors.New("unlock needs the master passphrase")
	}
	return s.Do(ctx, proto.Request{Op: "unlock", Passphrase: passphrase})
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
