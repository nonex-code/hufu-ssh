package daemon

// The browser entry of `serve --web`: the embedded web front end and the
// WebSocket /mux endpoint that bridges into this daemon as the device a bearer
// token names.
//
// # How the device gets from the token to the mux connection
//
// wire's webgate verifies a TokenVerifier's answer and then dials the upstream
// without handing the identity to the dialer. So the daemon does the token
// lookup itself, once per HTTP request, and builds a one-request webgate.Handler
// around the device it resolved: the verifier closure answers with that device
// (and refuses any other token string) and the dialer closure opens an
// in-process pipe into ServeWebMux for it. Nothing about the identity travels
// through the browser's bytes, and two concurrent upgrades cannot swap devices
// because each request has its own handler.
//
// # What is never logged
//
// The refusal line carries the reason ("unknown web token", "revoked"), never
// the token and never the request URL: a browser WebSocket cannot set headers,
// so the token can arrive as ?access_token= and must not reach a log.

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/webgate"
	"github.com/nonex-code/hufu-ssh/internal/webui"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// webHTTP serves the static bundle and the mux WebSocket endpoint.
type webHTTP struct {
	srv    *Server
	logf   func(format string, args ...any)
	static *webgate.Handler
}

// NewWebHandler builds the HTTP handler of the browser entry: webui.FS() at
// every path, and the mux WebSocket endpoint at webgate.DefaultMuxPath. logf
// receives one line per refusal and per mux session (device id and kind only);
// nil discards them.
func (s *Server) NewWebHandler(logf func(format string, args ...any)) http.Handler {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &webHTTP{
		srv:  s,
		logf: logf,
		// The static half: a nil Token refuses any upgrade, and the mux path
		// never reaches it because ServeHTTP routes that path itself.
		static: &webgate.Handler{Static: webui.FS(), MuxPath: webgate.DefaultMuxPath, Logf: logf},
	}
}

// ServeHTTP routes the mux endpoint to the per-request bridge and everything
// else to the static bundle.
func (h *webHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != webgate.DefaultMuxPath {
		h.static.ServeHTTP(w, r)
		return
	}
	token := webBearerToken(r)
	if token == "" {
		h.logf("webgate: mux upgrade refused: no bearer token")
		refuseWeb(w)
		return
	}
	dev, err := h.srv.WebDeviceFromToken(token)
	if err != nil {
		// err is one of our own fixed strings ("unknown web token", "the device
		// this token names is not in the ledger (revoked?)", …): no token, no URL.
		h.logf("webgate: mux upgrade refused: %v", err)
		refuseWeb(w)
		return
	}
	g := &webgate.Handler{
		Token: webTokenVerifier{token: token, dev: dev},
		Dial: webgate.DialerFunc(func(ctx context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			go h.srv.ServeWebMux(server, dev)
			return client, nil
		}),
		MuxPath: webgate.DefaultMuxPath,
		Logf:    h.logf,
	}
	g.ServeHTTP(w, r)
}

// webTokenVerifier answers the one token this request carried with the device
// it resolved to; any other string is refused.
type webTokenVerifier struct {
	token string
	dev   wire.DeviceIdentity
}

// VerifyToken implements webgate.TokenVerifier.
func (v webTokenVerifier) VerifyToken(_ context.Context, token string) (wire.DeviceIdentity, error) {
	if subtle.ConstantTimeCompare([]byte(token), []byte(v.token)) != 1 {
		return wire.DeviceIdentity{}, webgate.ErrUnauthorized
	}
	return v.dev, nil
}

// webBearerToken reads the bearer token of one upgrade with the same
// precedence webgate uses: Authorization: Bearer first, then access_token /
// token in the query (the only place a browser WebSocket can put it).
func webBearerToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("access_token")); v != "" {
		return v
	}
	return strings.TrimSpace(q.Get("token"))
}

// refuseWeb is the 401 every refusal answers with (the same body webgate uses).
func refuseWeb(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
