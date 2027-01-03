// Package ipc is the platform-neutral transport between the hufu-ssh client and
// the hufu-ssh daemon. On Unix it is a 0600 UNIX socket, on Windows a named pipe
// with an explicit security descriptor.
package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Endpoint identifies the local daemon.
type Endpoint struct {
	Network string `json:"network"` // "unix" or "pipe"
	Addr    string `json:"addr"`
}

func (e Endpoint) String() string { return e.Network + ":" + e.Addr }

// Default returns the endpoint the client and daemon agree on without any
// configuration file (an endpoint path is not a secret).
func Default() (Endpoint, error) {
	if v := os.Getenv("HUFU_ENDPOINT"); v != "" {
		return FromAddr(v), nil
	}
	ep, err := defaultEndpoint()
	if err != nil {
		return Endpoint{}, err
	}
	ep.Network = networkFor(ep.Addr)
	return ep, nil
}

// FromAddr builds an endpoint from an explicit address, inferring the network.
// "tls://host:port" is the network transport; anything else is a local IPC
// path or pipe name (the pre-C/S forms, unchanged).
func FromAddr(addr string) Endpoint {
	if rest, ok := strings.CutPrefix(addr, NetworkTLS+"://"); ok {
		return Endpoint{Network: NetworkTLS, Addr: rest}
	}
	return Endpoint{Network: networkFor(addr), Addr: addr}
}

// Listen opens the daemon side of the endpoint. Only a local IPC endpoint can
// be listened on: a tls:// endpoint names a server to dial, never a socket
// path. Without this guard the platform listener would treat "host:port" as a
// file name and create a stray socket called e.g. "127.0.0.1:7448" in the
// working directory.
func (e Endpoint) Listen() (net.Listener, error) {
	if e.Network == NetworkTLS {
		return nil, fmt.Errorf("endpoint %s: a tls endpoint is dialed, not listened on", e)
	}
	ln, err := listen(e)
	if err != nil {
		return nil, err
	}
	return ln, nil
}

// Dial connects to the daemon side of the endpoint.
func (e Endpoint) Dial(ctx context.Context) (net.Conn, error) {
	if e.Network == NetworkTLS {
		return tlsDial(ctx, e.Addr)
	}
	return dial(ctx, e)
}

// ErrNoDaemon is returned when nothing is listening on the endpoint.
var ErrNoDaemon = errors.New("hufu-ssh daemon is not running")

// ErrEndpointInUse is returned by Listen when another server is already
// serving this endpoint (an exclusive lock is held, or the socket still
// answers). The second server refuses to start instead of stealing it.
var ErrEndpointInUse = errors.New("another hufu-ssh agent is already listening on this endpoint")

// ErrNoLocalEndpoint says this platform has no local IPC endpoint at all. A
// browser build (GOOS=js) has neither a unix socket nor a named pipe: there is
// no daemon on the other side of a socket to talk to, and a browser reaches a
// server over the web gateway instead (internal/webgate). Default, Listen and
// Dial return it there rather than touching a syscall the runtime does not
// have (os.Getuid panics in a browser).
var ErrNoLocalEndpoint = errors.New("ipc: this platform has no local endpoint (a browser uses the web gateway)")

// An endpoint can be absent for a moment while an agent is being handed over:
// the desktop window takes over from an on-demand agent by asking it to stop
// (the old pipe is closed) and then binding the same name, and a restarted
// agent leaves the same gap. A request that lands in that gap must not report
// "daemon is not running" — it waits briefly for the endpoint to come back.
// Every wait is bounded: after dialWait the caller gets the original error.
const (
	// dialWait caps the whole wait for a momentarily absent endpoint.
	dialWait = 350 * time.Millisecond
	// dialTryWindow caps a single attempt, so a wedged or permanently busy
	// endpoint fails instead of spinning forever.
	dialTryWindow = 150 * time.Millisecond
	// dialBackoff is the pause between attempts.
	dialBackoff = 25 * time.Millisecond
)

// dialRetry connects, giving an endpoint that is momentarily gone a bounded
// chance to come back. Only the connection is retried, never the request: no
// byte has been sent, so a request can never run twice.
func dialRetry(ctx context.Context, ep Endpoint) (net.Conn, error) {
	until := time.Now().Add(dialWait)
	var first error
	for {
		tryUntil := time.Now().Add(dialTryWindow)
		if tryUntil.After(until) {
			tryUntil = until
		}
		actx, cancel := context.WithDeadline(ctx, tryUntil)
		conn, err := ep.Dial(actx)
		cancel()
		if err == nil {
			return conn, nil
		}
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrNoLocalEndpoint) {
			// The server answered and refused us (retrying the same handshake
			// cannot change its mind), or this platform has no local endpoint
			// to wait for: waiting would only delay the same answer.
			return nil, err
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || !time.Now().Before(until) {
			return nil, first
		}
		select {
		case <-ctx.Done():
			return nil, first
		case <-time.After(dialBackoff):
		}
	}
}

// DialTransport opens a raw transport connection to ep without exchanging a
// hello: the caller speaks the mux protocol on it itself. It is what
// internal/webgate forwards a browser's mux frames over, and it is the one
// dial path DialMux and RoundTrip build on. A failure wraps ErrNoDaemon unless
// the transport already classified it (ErrAuthFailed for a refused TLS
// handshake), so "nothing accepted the connection" is errors.Is-able on every
// platform and every transport.
func DialTransport(ctx context.Context, ep Endpoint) (net.Conn, error) {
	conn, err := dialRetry(ctx, ep)
	if err != nil {
		return nil, dialError(err)
	}
	return conn, nil
}

// dialError keeps a transport's own classification and wraps anything else as
// ErrNoDaemon: a local unix socket or named pipe dial failure is a plain
// platform error otherwise, and a caller checking for "no daemon" (to start
// one) would miss it.
func dialError(err error) error {
	if errors.Is(err, ErrNoDaemon) || errors.Is(err, ErrAuthFailed) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrNoDaemon, err)
}

// RoundTrip performs one stateless request/response exchange over a fresh
// connection. Simple beats clever here: no session state to desynchronise.
func RoundTrip(ctx context.Context, ep Endpoint, req proto.Request) (proto.Response, error) {
	// A network endpoint is always the mux path: hello first, then the
	// request with an id. The local endpoints keep the one-shot exchange.
	if ep.Network == NetworkTLS {
		return roundTripTLS(ctx, ep, req)
	}
	conn, err := dialRetry(ctx, ep)
	if err != nil {
		return proto.Response{}, fmt.Errorf("%w: %v", ErrNoDaemon, err)
	}
	defer conn.Close()

	budget := 30 * time.Second
	if req.Timeout > 0 {
		budget += time.Duration(req.Timeout) * time.Second
	} else {
		budget += 10 * time.Minute
	}
	deadline := time.Now().Add(budget)
	_ = conn.SetDeadline(deadline)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		_ = conn.SetDeadline(d)
	}

	body, err := json.Marshal(req)
	if err != nil {
		return proto.Response{}, fmt.Errorf("encode request: %w", err)
	}
	for len(body) > 0 {
		n, werr := conn.Write(body)
		if werr != nil {
			return proto.Response{}, fmt.Errorf("send request: %w", werr)
		}
		if n <= 0 {
			return proto.Response{}, fmt.Errorf("send request: short write")
		}
		body = body[n:]
	}
	var resp proto.Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return proto.Response{}, fmt.Errorf("read response: %w", err)
	}
	return resp, nil
}

func networkFor(addr string) string {
	if addr == "" {
		return defaultNetwork
	}
	if len(addr) > 9 && addr[:9] == `\\.\pipe\` {
		return "pipe"
	}
	if string(addr[0]) == "/" {
		return "unix"
	}
	return defaultNetwork
}
