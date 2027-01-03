// Package webgate serves the browser front end and bridges its WebSocket to
// the mux protocol.
//
// The browser is a mux client like the desktop window and the CLI: it speaks
// the same protocol (internal/wire — hello first, then NDJSON frames) and the
// WebSocket carries those frames unchanged. The gate interprets no frame: it
// forwards bytes in both directions between the WebSocket and an upstream mux
// connection (today the local daemon endpoint, through ipc.DialTransport; a
// different Dialer can point it at a tls:// endpoint later).
//
// # What is on the wire
//
// The WebSocket is a byte stream. Client-to-server messages (text or binary,
// fragmented or not) are appended to the upstream connection in the order they
// arrive; bytes read from upstream are sent to the client as binary messages,
// chunked wherever the read happened to end. A client therefore buffers until
// '\n' and decodes one NDJSON frame per line, exactly as a socket client does.
// Text frames are accepted from the client but never sent: an upstream chunk
// boundary can fall inside a multi-byte UTF-8 rune, which a text frame may not.
//
// # Authentication
//
// Every mux upgrade must carry a bearer token in the Authorization header, or
// in the access_token (or token) query parameter — a browser WebSocket cannot
// set headers, so the query parameter is the path a browser actually takes.
// TokenVerifier turns the token into the device identity and its capabilities;
// a nil verifier refuses every upgrade (fail closed). The identity is not lost
// once the token is checked: the upstream dial receives it, on its context
// (DeviceFromContext) and, for a Dialer that implements DeviceDialer, as an
// explicit argument. The static bundle is served without a token: it is the
// shell that then connects to the mux endpoint with one.
//
// # Not here (yet)
//
// An HTTP POST one-shot request endpoint is deliberately absent: a one-shot
// POST can carry a single request and its answer, and nothing of what the mux
// path exists for — streams (session output, transfers), subscription events
// (approvals, alerts), server-initiated frames. A second request path would
// also be a second place for auth, capability and audit rules to drift. The
// WebSocket is the one browser transport.
package webgate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// DefaultMuxPath is the WebSocket endpoint used when Handler.MuxPath is empty.
const DefaultMuxPath = "/mux"

// dialTimeout bounds one upstream dial for one WebSocket.
const dialTimeout = 5 * time.Second

// ErrUnauthorized is the conventional error for a refused token. Any error
// from TokenVerifier.VerifyToken refuses the upgrade with 401; wrapping this
// sentinel is a convention for the verifier's own logs, not what webgate
// branches on.
var ErrUnauthorized = errors.New("webgate: unauthorized")

// TokenVerifier authenticates the bearer token of one WebSocket upgrade and
// returns the device identity and capabilities the connection acts for.
//
// VerifyToken returns (identity, nil) for a valid token and a non-nil error
// for a refused one. webgate refuses the upgrade with 401 and a fixed body on
// any error, and also when the returned identity has an empty ID (a verifier
// that says "allowed" without saying who is a bug, and this end fails closed).
// The error text goes to Handler.Logf only, never to the client.
//
// Wiring this to the device ledger (internal/serverauth, the pairing state on
// disk) is a later step; this package fixes the interface, the refusal path
// and the place the identity is kept (per connection, for the log line).
type TokenVerifier interface {
	VerifyToken(ctx context.Context, token string) (wire.DeviceIdentity, error)
}

// Dialer opens the upstream mux connection that WebSocket bytes are forwarded
// to. The connection it returns is the raw transport: no hello has been
// exchanged on it, and the WebSocket client sends the first frame itself.
//
// It is an interface so a test can inject a fake upstream and the wiring can
// later dial a tls:// endpoint with a paired device's certificate.
type Dialer interface {
	Dial(ctx context.Context) (net.Conn, error)
}

// DialerFunc adapts a function to Dialer.
type DialerFunc func(ctx context.Context) (net.Conn, error)

// Dial implements Dialer.
func (f DialerFunc) Dial(ctx context.Context) (net.Conn, error) { return f(ctx) }

// DeviceDialer is a Dialer that also wants the verified device identity as an
// argument. When Handler.Dial implements it, the gate calls DialDevice with
// the identity TokenVerifier returned for this connection; otherwise it calls
// Dial. Either way the context carries the same identity, readable with
// DeviceFromContext, so a dialer does not have to implement this interface to
// know who it dials for.
//
// This is how a browser connection stops being "local": a DeviceDialer can
// open an upstream that authenticates as that device (a paired device's TLS
// certificate, a daemon-side channel that takes the identity) instead of the
// local endpoint, which is always the machine's own localDevice(). LocalDialer
// deliberately implements only Dial.
type DeviceDialer interface {
	Dialer
	DialDevice(ctx context.Context, dev wire.DeviceIdentity) (net.Conn, error)
}

// deviceContextKey is the context key the verified identity travels under.
// It is an unexported struct type so no other package can collide with it.
type deviceContextKey struct{}

// DeviceFromContext returns the device identity the connection's bearer token
// verified. It is present on the context passed to Dial / DialDevice (and any
// context derived from it, such as the timeout one), so a dialer — and what
// the dialer passes on — can act for that device. The bool is false on any
// other context, including the request context of a refused upgrade.
func DeviceFromContext(ctx context.Context) (wire.DeviceIdentity, bool) {
	dev, ok := ctx.Value(deviceContextKey{}).(wire.DeviceIdentity)
	return dev, ok
}

// withDevice returns a context carrying dev for the upstream dial.
func withDevice(ctx context.Context, dev wire.DeviceIdentity) context.Context {
	return context.WithValue(ctx, deviceContextKey{}, dev)
}

// EndpointDialer dials one ipc endpoint per WebSocket through
// ipc.DialTransport: the bounded wait for a momentarily absent endpoint and
// the ErrNoDaemon classification apply unchanged.
type EndpointDialer struct {
	Endpoint ipc.Endpoint
}

// Dial implements Dialer.
func (d EndpointDialer) Dial(ctx context.Context) (net.Conn, error) {
	return ipc.DialTransport(ctx, d.Endpoint)
}

// LocalDialer dials the default local endpoint (ipc.Default: the unix socket
// or the Windows named pipe the daemon listens on). It is what Handler.Dial
// falls back to when it is nil.
type LocalDialer struct{}

// Dial implements Dialer.
func (LocalDialer) Dial(ctx context.Context) (net.Conn, error) {
	ep, err := ipc.Default()
	if err != nil {
		return nil, err
	}
	return ipc.DialTransport(ctx, ep)
}

// Handler serves the wasm front end from Static and bridges the WebSocket at
// MuxPath to an upstream mux connection.
//
// Every exported field may be left zero; the zero Handler is a valid HTTP
// handler that serves nothing and refuses every mux upgrade.
type Handler struct {
	// Static is the web front end bundle (the wasm build and its shell, later
	// internal/webui.FS()). Files are served at their own path; "/" and any
	// path without a file extension ("/hosts", "/sessions/3") serve
	// index.html, so a client-side route survives a reload. A nil Static
	// answers 404 for every static request.
	//
	// When the bundle's fs.FS also implements Encoding(name string) string
	// (internal/webui.FS does), a non-empty answer for a served file is sent
	// as Content-Encoding: the stored bytes are already encoded.
	Static fs.FS

	// Token verifies the bearer token of every mux upgrade. A nil Token
	// refuses every upgrade (fail closed).
	Token TokenVerifier

	// Dial opens the upstream mux connection for each WebSocket. Nil dials
	// the default local endpoint (LocalDialer{}).
	Dial Dialer

	// MuxPath is the path of the WebSocket endpoint; empty means
	// DefaultMuxPath ("/mux").
	MuxPath string

	// Logf, when set, receives one line per refusal, open and close of a mux
	// session. Nothing is logged unless it is set.
	Logf func(format string, args ...any)
}

// ServeHTTP routes the mux endpoint to the WebSocket bridge and everything
// else to the static bundle.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == h.muxPath() {
		h.serveMux(w, r)
		return
	}
	h.serveStatic(w, r)
}

func (h *Handler) muxPath() string {
	if h.MuxPath == "" {
		return DefaultMuxPath
	}
	return h.MuxPath
}

func (h *Handler) logf(format string, args ...any) {
	if h.Logf != nil {
		h.Logf(format, args...)
	}
}

// serveMux authenticates one WebSocket upgrade, opens the upstream mux
// connection and forwards between the two until either end closes.
func (h *Handler) serveMux(w http.ResponseWriter, r *http.Request) {
	if !isWebSocketUpgrade(r) {
		http.Error(w, "this endpoint is a WebSocket endpoint: send an Upgrade: websocket request", http.StatusBadRequest)
		return
	}
	if h.Token == nil {
		h.logf("webgate: mux upgrade refused: no token verifier configured")
		h.refuse(w)
		return
	}
	token := tokenFromRequest(r)
	if token == "" {
		h.refuse(w)
		return
	}
	dev, err := h.Token.VerifyToken(r.Context(), token)
	if err != nil || dev.ID == "" {
		if err == nil {
			err = errors.New("verifier returned an empty device id")
		}
		h.logf("webgate: mux upgrade refused: %v", err)
		h.refuse(w)
		return
	}

	// Dial before upgrading: an unreachable upstream is an HTTP 502, not a
	// 101 followed by a close the browser has to interpret. The dial context
	// carries the verified device (DeviceFromContext), and a Dialer that
	// implements DeviceDialer also gets it as an explicit argument.
	dialer := h.Dial
	if dialer == nil {
		dialer = LocalDialer{}
	}
	ctx, cancel := context.WithTimeout(withDevice(context.Background(), dev), dialTimeout)
	var up net.Conn
	if dd, ok := dialer.(DeviceDialer); ok {
		up, err = dd.DialDevice(ctx, dev)
	} else {
		up, err = dialer.Dial(ctx)
	}
	cancel()
	if err != nil {
		h.logf("webgate: mux upstream dial failed for device %s: %v", dev.ID, err)
		http.Error(w, "upstream mux server is not reachable", http.StatusBadGateway)
		return
	}

	ws, err := upgradeWebSocket(w, r)
	if err != nil {
		_ = up.Close()
		h.logf("webgate: mux upgrade refused: %v", err)
		return
	}
	h.logf("webgate: mux session open for device %s (%s)", dev.ID, dev.Kind)
	forward(ws, up)
	h.logf("webgate: mux session closed for device %s", dev.ID)
}

func (h *Handler) refuse(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// tokenFromRequest reads the bearer token of an upgrade. A browser WebSocket
// cannot set headers, so the access_token query parameter is accepted too
// (token is the same thing under a shorter name); the header wins when both
// are present. A token in a URL can end up in access logs, which is why the
// header is preferred wherever a client can set it.
func tokenFromRequest(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("access_token")); v != "" {
		return v
	}
	return strings.TrimSpace(q.Get("token"))
}

// serveStatic serves the wasm bundle.
func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.Static == nil {
		http.Error(w, "the web front end is not built into this binary", http.StatusNotFound)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	f, ok := openStatic(h.Static, name)
	if !ok && path.Ext(name) == "" {
		// A client-side route (no file extension) reloads into the shell.
		name = "index.html"
		f, ok = openStatic(h.Static, name)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "cannot read the web front end", http.StatusInternalServerError)
		return
	}
	if ct := staticContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if enc := staticEncoding(h.Static, name); enc != "" {
		// The bytes on disk are already encoded (internal/webui.FS keeps the
		// wasm bundle and wasm_exec.js gzipped); the header tells the browser
		// to decode them. ServeContent skips Content-Length whenever a
		// Content-Encoding is set (it assumes a wrapping writer may change the
		// byte count), so the length of the stored bytes is set here: HEAD
		// reports it, and the client knows how many encoded bytes to read. A
		// range request still overwrites it with the range's own length.
		w.Header().Set("Content-Encoding", enc)
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	mod := info.ModTime()
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, mod, rs)
		return
	}
	// A fs.File that cannot seek (an in-memory or compressed one) is read
	// once: the bundle is small and this keeps ServeContent's Range support.
	data, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, "cannot read the web front end", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, mod, bytes.NewReader(data))
}

// staticEncoding asks the bundle how a file is encoded, when it knows: an
// fs.FS may implement
//
//	Encoding(name string) string
//
// returning the Content-Encoding to send for name (internal/webui.FS does
// this for the gzipped wasm bundle), or "" for a file stored as is. The
// optional interface keeps webgate free of any dependency on the bundle
// package. name is the file actually served, without a leading slash.
func staticEncoding(fsys fs.FS, name string) string {
	e, ok := fsys.(interface{ Encoding(string) string })
	if !ok {
		return ""
	}
	return e.Encoding(name)
}

// openStatic opens name in fsys; a directory opens its index.html.
func openStatic(fsys fs.FS, name string) (fs.File, bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, false
	}
	info, err := f.Stat()
	if err == nil && info.IsDir() {
		_ = f.Close()
		f, err = fsys.Open(path.Join(name, "index.html"))
		if err != nil {
			return nil, false
		}
	}
	return f, true
}

// staticContentType pins the types a wasm bundle needs instead of trusting
// whatever the host's mime registry says about .wasm.
func staticContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".wasm":
		return "application/wasm"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	}
	return ""
}
