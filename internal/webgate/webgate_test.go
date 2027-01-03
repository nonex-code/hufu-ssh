package webgate

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// listenLocal opens a listener on a fresh local IPC endpoint — a unix socket
// in a temp dir, a Windows named pipe — so the bridge tests dial through the
// real local transport.
func listenLocal(t *testing.T) (ipc.Endpoint, net.Listener) {
	t.Helper()
	var ep ipc.Endpoint
	if runtime.GOOS == "windows" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		ep = ipc.FromAddr(fmt.Sprintf(`\\.\pipe\hufu-ssh-webgatetest-%d-%s`, os.Getpid(), hex.EncodeToString(b[:])))
	} else {
		ep = ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
	}
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen on %s: %v", ep, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ep, ln
}

// staticVerifier is a TokenVerifier over a fixed map, recording the tokens it
// was shown.
type staticVerifier struct {
	mu     sync.Mutex
	tokens map[string]wire.DeviceIdentity
	seen   []string
}

func (v *staticVerifier) VerifyToken(ctx context.Context, token string) (wire.DeviceIdentity, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seen = append(v.seen, token)
	dev, ok := v.tokens[token]
	if !ok {
		return wire.DeviceIdentity{}, ErrUnauthorized
	}
	return dev, nil
}

func (v *staticVerifier) sawTokens() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.seen...)
}

// pipeDialer is a Dialer over net.Pipe pairs: a handshake test can pass auth
// and the dial without a real daemon.
func pipeDialer() Dialer {
	return DialerFunc(func(ctx context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			_, _ = io.Copy(io.Discard, b)
			_ = b.Close()
		}()
		return a, nil
	})
}

// testClient is a minimal RFC 6455 client for the end-to-end tests: the
// standard library has no WebSocket client, so the handshake and the frames
// are written out by hand.
type testClient struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
}

// dialWS opens a WebSocket to srv at pathAndQuery with the given extra headers
// and returns the client plus the handshake response. When the handshake
// succeeds it checks Sec-WebSocket-Accept against the key it sent. It fails
// the test on error; dialWSErr is the goroutine-safe form.
func dialWS(t *testing.T, srv *httptest.Server, pathAndQuery string, hdr http.Header) (*testClient, *http.Response) {
	t.Helper()
	c, resp, err := dialWSErr(t, srv.URL, pathAndQuery, hdr)
	if err != nil {
		t.Fatal(err)
	}
	return c, resp
}

// dialWSErr is dialWS for a goroutine: it returns every failure as an error.
func dialWSErr(t *testing.T, srvURL, pathAndQuery string, hdr http.Header) (*testClient, *http.Response, error) {
	u, err := url.Parse(srvURL)
	if err != nil {
		return nil, nil, fmt.Errorf("parse server url: %w", err)
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		return nil, nil, fmt.Errorf("dial httptest server: %w", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("key: %w", err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	var req strings.Builder
	req.WriteString("GET " + pathAndQuery + " HTTP/1.1\r\n")
	req.WriteString("Host: " + u.Host + "\r\n")
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: keep-alive, Upgrade\r\n")
	req.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vs := range hdr {
		for _, v := range vs {
			req.WriteString(k + ": " + v + "\r\n")
		}
	}
	req.WriteString("\r\n")
	if _, err := conn.Write([]byte(req.String())); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("write handshake: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("read handshake response: %w", err)
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		if got, want := resp.Header.Get("Sec-WebSocket-Accept"), wsAccept(key); got != want {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("Sec-WebSocket-Accept = %q, want %q", got, want)
		}
		if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("Upgrade header = %q, want websocket", resp.Header.Get("Upgrade"))
		}
	}
	return &testClient{t: t, conn: conn, br: br}, resp, nil
}

// sendFrame writes one masked client frame (RFC 6455 5.3). It returns an
// error instead of failing the test, so it is safe in a goroutine.
func (c *testClient) sendFrame(fin bool, opcode byte, payload []byte) error {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	_, err := c.conn.Write(clientFrame(fin, opcode, payload, mask))
	return err
}

// writeFrame sends one masked client frame from the test goroutine.
func (c *testClient) writeFrame(fin bool, opcode byte, payload []byte) {
	c.t.Helper()
	if err := c.sendFrame(fin, opcode, payload); err != nil {
		c.t.Fatalf("write ws frame: %v", err)
	}
}

func (c *testClient) sendText(s string) { c.writeFrame(true, wsOpText, []byte(s)) }

func (c *testClient) sendClose(code uint16) {
	p := make([]byte, 2)
	binary.BigEndian.PutUint16(p, code)
	c.writeFrame(true, wsOpClose, p)
}

// readFrame reads one server frame, which must be unmasked.
func (c *testClient) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	opcode = hdr[0] & 0x0f
	if hdr[1]&0x80 != 0 {
		return false, 0, nil, errors.New("server frame must not be masked")
	}
	n := uint64(hdr[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	return fin, opcode, payload, nil
}

// readLine returns one '\n'-terminated line from the WebSocket byte stream:
// the gate sends upstream bytes as binary messages chunked at arbitrary read
// boundaries, so a line may arrive in several messages (and several lines in
// one).
func (c *testClient) readLine(buf *bytes.Buffer) string {
	c.t.Helper()
	line, err := c.readLineBuf(buf)
	if err != nil {
		c.t.Fatal(err)
	}
	return line
}

// readLineBuf is readLine returning an error instead of failing the test, so
// it is safe to call from a goroutine.
func (c *testClient) readLineBuf(buf *bytes.Buffer) (string, error) {
	for {
		if i := bytes.IndexByte(buf.Bytes(), '\n'); i >= 0 {
			line := string(buf.Next(i + 1))
			return strings.TrimRight(line, "\r\n"), nil
		}
		_, op, payload, err := c.readFrame()
		if err != nil {
			return "", fmt.Errorf("read ws frame while waiting for a line (buffered %q): %w", buf.String(), err)
		}
		switch op {
		case wsOpBinary, wsOpText:
			buf.Write(payload)
		case wsOpPong:
			// Keep reading.
		default:
			return "", fmt.Errorf("unexpected frame opcode %#x while waiting for a line", op)
		}
	}
}

// readClose reads frames until a close frame arrives and returns its code.
func (c *testClient) readClose() uint16 {
	c.t.Helper()
	for {
		_, op, payload, err := c.readFrame()
		if err != nil {
			c.t.Fatalf("read ws frame while waiting for a close: %v", err)
		}
		if op != wsOpClose {
			continue
		}
		if len(payload) < 2 {
			return 0
		}
		return binary.BigEndian.Uint16(payload[:2])
	}
}

func decodeLine(t *testing.T, line string) *wire.Frame {
	t.Helper()
	f, err := wire.DecodeLine([]byte(line))
	if err != nil {
		t.Fatalf("decode mux frame %q: %v", line, err)
	}
	return f
}

// The mux endpoint refuses everyone without a valid token: no token, a token
// the verifier rejects, an identity with no id, and a nil verifier. A valid
// token gets past auth and reaches the upstream dial.
func TestMuxEndpointRefusesBadTokens(t *testing.T) {
	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{
		"good-token": {ID: "dev-1", Name: "browser", Kind: wire.DeviceDesktop, Caps: []string{"read"}},
		"no-id":      {Kind: wire.DeviceDesktop},
	}}
	var dials atomic.Int32
	dial := DialerFunc(func(ctx context.Context) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("upstream unavailable in this test")
	})
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: dial})
	defer srv.Close()

	// A plain GET on the mux path is told to upgrade, not given a 401.
	resp, err := http.Get(srv.URL + "/mux")
	if err != nil {
		t.Fatalf("plain GET /mux: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain GET /mux = %d, want 400", resp.StatusCode)
	}

	for _, tc := range []struct {
		name string
		hdr  http.Header
		path string
	}{
		{"no token", nil, "/mux"},
		{"unknown token", http.Header{"Authorization": {"Bearer nope"}}, "/mux"},
		{"empty identity from the verifier", http.Header{"Authorization": {"Bearer no-id"}}, "/mux"},
	} {
		_, r := dialWS(t, srv, tc.path, tc.hdr)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", tc.name, r.StatusCode)
		}
	}
	if dials.Load() != 0 {
		t.Fatalf("upstream dialed %d times for refused upgrades, want 0", dials.Load())
	}
	if got := verifier.sawTokens(); fmt.Sprint(got) != "[nope no-id]" {
		t.Fatalf("verifier saw tokens %v, want [nope no-id]", got)
	}

	// A valid token gets past auth and fails at the dial: 502, not 401.
	_, r := dialWS(t, srv, "/mux", http.Header{"Authorization": {"Bearer good-token"}})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusBadGateway {
		t.Fatalf("good token, failing upstream: status = %d, want 502", r.StatusCode)
	}
	// The browser's form: the token in the query parameter.
	_, r = dialWS(t, srv, "/mux?access_token=good-token", nil)
	_ = r.Body.Close()
	if r.StatusCode != http.StatusBadGateway {
		t.Fatalf("query token, failing upstream: status = %d, want 502", r.StatusCode)
	}
	if dials.Load() != 2 {
		t.Fatalf("upstream dialed %d times for two valid upgrades, want 2", dials.Load())
	}

	// A nil verifier refuses every upgrade (fail closed).
	srv2 := httptest.NewServer(&Handler{Dial: pipeDialer()})
	defer srv2.Close()
	_, r = dialWS(t, srv2, "/mux", http.Header{"Authorization": {"Bearer good-token"}})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("nil verifier: status = %d, want 401", r.StatusCode)
	}
}

// The opening handshake rejects a wrong version and a bad key with the HTTP
// status the RFC names.
func TestUpgradeRejectsBadHandshake(t *testing.T) {
	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{
		"tok": {ID: "dev-3", Kind: wire.DeviceDesktop},
	}}
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: pipeDialer()})
	defer srv.Close()

	do := func(version, key string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/mux", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		if version != "" {
			req.Header.Set("Sec-WebSocket-Version", version)
		}
		if key != "" {
			req.Header.Set("Sec-WebSocket-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}
	validKey := base64.StdEncoding.EncodeToString(make([]byte, 16))

	if resp := do("8", validKey); resp.StatusCode != http.StatusUpgradeRequired ||
		resp.Header.Get("Sec-WebSocket-Version") != "13" {
		t.Fatalf("wrong version: status %d, Sec-WebSocket-Version %q; want 426 and 13",
			resp.StatusCode, resp.Header.Get("Sec-WebSocket-Version"))
	}
	if resp := do("13", "c2hvcnQ="); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad key: status = %d, want 400", resp.StatusCode)
	}
	if resp := do("13", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing key: status = %d, want 400", resp.StatusCode)
	}
}

// upstreamConn is the fake mux server's end of the connection, shared between
// its reader loop and the test (which pushes frames the client never asked
// for, such as subscription events).
type upstreamConn struct {
	mu   sync.Mutex
	conn net.Conn
}

func (u *upstreamConn) set(c net.Conn) {
	u.mu.Lock()
	u.conn = c
	u.mu.Unlock()
}

func (u *upstreamConn) write(f *wire.Frame) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn != nil {
		_ = wire.Encode(u.conn, f)
	}
}

// The whole path: WebSocket -> webgate -> local IPC endpoint (unix socket or
// named pipe) -> a fake mux server. The bytes come out as mux frames,
// unchanged and in order, in both directions.
func TestBridgeMuxFramesEndToEnd(t *testing.T) {
	ep, ln := listenLocal(t)

	reqs := make(chan *wire.Request, 8)
	upstreamDone := make(chan struct{})
	up := &upstreamConn{}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		up.set(conn)
		rd := wire.NewReader(conn)
		for {
			f, err := rd.Next()
			if err != nil {
				close(upstreamDone)
				return
			}
			switch f.Kind {
			case wire.KindHello:
				info := &wire.ServerInfo{Proto: wire.Proto, MinProto: wire.MinProto}
				up.write(&wire.Frame{Kind: wire.KindHelloAck,
					HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: info}})
			case wire.KindRequest:
				reqs <- f.Request
				up.write(&wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{
					ID:   f.Request.ID,
					Resp: proto.Response{OK: true, Action: f.Request.Op},
				}})
			}
		}
	}()

	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{
		"good-token": {ID: "dev-1", Name: "browser", Kind: wire.DeviceDesktop, Caps: []string{"read"}},
	}}
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: EndpointDialer{Endpoint: ep}})
	defer srv.Close()

	c, resp := dialWS(t, srv, "/mux", http.Header{"Authorization": {"Bearer good-token"}})
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade status = %d, want 101", resp.StatusCode)
	}
	var buf bytes.Buffer

	// 1. hello, sent as a text message: the mux server's hello answer arrives.
	c.sendText(`{"op":"hello","proto":2,"proto_caps":["mux","stream","subscribe"]}` + "\n")
	f := decodeLine(t, c.readLine(&buf))
	if f.Kind != wire.KindHelloAck || f.HelloAck == nil || !f.HelloAck.OK || f.HelloAck.ServerInfo == nil {
		t.Fatalf("hello answer = %+v", f)
	}
	if f.HelloAck.ServerInfo.Proto != wire.Proto {
		t.Fatalf("hello answer proto = %d, want %d", f.HelloAck.ServerInfo.Proto, wire.Proto)
	}

	// 2. one request in one message.
	c.sendText(`{"id":"c1","op":"hosts"}` + "\n")
	f = decodeLine(t, c.readLine(&buf))
	if f.Kind != wire.KindResponse || f.Response == nil || f.Response.ID != "c1" || !f.Response.Resp.OK || f.Response.Resp.Action != "hosts" {
		t.Fatalf("c1 response = %+v", f)
	}

	// 3. the same request split across two messages: the gate forwards bytes,
	// so a frame may straddle message boundaries in both directions.
	c.sendText(`{"id":"c2","op":"ho`)
	c.sendText(`sts"}` + "\n")
	f = decodeLine(t, c.readLine(&buf))
	if f.Response == nil || f.Response.ID != "c2" || !f.Response.Resp.OK {
		t.Fatalf("c2 response = %+v", f)
	}

	// 4. a request fragmented at the WebSocket frame level, with a ping in the
	// middle: the pong carries the same payload and the frame still arrives
	// whole.
	c.writeFrame(false, wsOpText, []byte(`{"id":"c3","op":"ho`))
	c.writeFrame(true, wsOpPing, []byte("ping-1"))
	_, op, payload, err := c.readFrame()
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if op != wsOpPong || string(payload) != "ping-1" {
		t.Fatalf("frame during fragmentation = op %#x %q, want a pong carrying \"ping-1\"", op, payload)
	}
	c.writeFrame(true, wsOpContinuation, []byte(`sts"}`+"\n"))
	f = decodeLine(t, c.readLine(&buf))
	if f.Response == nil || f.Response.ID != "c3" || !f.Response.Resp.OK {
		t.Fatalf("c3 response = %+v", f)
	}

	// 5. upstream -> client: a frame the client never asked for (an event on a
	// subscription) arrives unchanged.
	up.write(&wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{
		Sub: "s1", Topic: wire.TopicAlerts, Event: json.RawMessage(`{"n":1}`)}})
	f = decodeLine(t, c.readLine(&buf))
	if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Sub != "s1" || f.Event.Topic != wire.TopicAlerts {
		t.Fatalf("pushed event = %+v", f)
	}

	// 6. the client closes: the close is echoed and the upstream mux
	// connection ends with it.
	c.sendClose(1000)
	if code := c.readClose(); code != 1000 {
		t.Fatalf("close echo code = %d, want 1000", code)
	}
	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("the upstream mux connection was not closed when the WebSocket closed")
	}
	var ids []string
	for len(reqs) > 0 {
		ids = append(ids, (<-reqs).ID)
	}
	if got := fmt.Sprint(ids); got != "[c1 c2 c3]" {
		t.Fatalf("upstream saw requests %s, want [c1 c2 c3]", got)
	}
}

// When the upstream mux server ends the connection cleanly, the browser gets
// the bytes it sent, then a close frame with 1000.
func TestBridgeClosesClientWhenUpstreamEnds(t *testing.T) {
	ep, ln := listenLocal(t)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = wire.Encode(conn, &wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{
			Sub: "s1", Topic: wire.TopicAlerts, Event: json.RawMessage(`{"n":2}`)}})
		_ = conn.Close()
	}()
	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{
		"tok": {ID: "dev-2", Kind: wire.DeviceDesktop},
	}}
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: EndpointDialer{Endpoint: ep}})
	defer srv.Close()

	c, resp := dialWS(t, srv, "/mux?access_token=tok", nil)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade status = %d, want 101", resp.StatusCode)
	}
	var buf bytes.Buffer
	f := decodeLine(t, c.readLine(&buf))
	if f.Kind != wire.KindEvent {
		t.Fatalf("frame = %+v, want the event the upstream sent before closing", f)
	}
	if code := c.readClose(); code != wsCloseNormal {
		t.Fatalf("close code after upstream EOF = %d, want %d", code, wsCloseNormal)
	}
}

// The static bundle: index at "/", files by their path, SPA fallback for a
// route without an extension, and the wasm types the browser needs.
func TestStaticBundle(t *testing.T) {
	bundle := fstest.MapFS{
		"index.html":      {Data: []byte("<html>shell</html>")},
		"app.js":          {Data: []byte("console.log(1)")},
		"main.wasm":       {Data: []byte("\x00asm\x01\x00\x00\x00")},
		"assets/site.css": {Data: []byte("body{margin:0}")},
	}
	h := &Handler{Static: bundle}
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	for _, tc := range []struct {
		target string
		status int
		ctype  string
		body   string
	}{
		{"/", 200, "text/html; charset=utf-8", "<html>shell</html>"},
		{"/index.html", 200, "text/html; charset=utf-8", "<html>shell</html>"},
		{"/app.js", 200, "text/javascript; charset=utf-8", "console.log(1)"},
		{"/main.wasm", 200, "application/wasm", "\x00asm\x01\x00\x00\x00"},
		{"/assets/site.css", 200, "text/css; charset=utf-8", "body{margin:0}"},
		{"/hosts", 200, "text/html; charset=utf-8", "<html>shell</html>"},
		{"/sessions/3", 200, "text/html; charset=utf-8", "<html>shell</html>"},
		{"/missing.js", 404, "", ""},
	} {
		rec := get(tc.target)
		if rec.Code != tc.status {
			t.Fatalf("GET %s = %d, want %d", tc.target, rec.Code, tc.status)
		}
		if tc.status != 200 {
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != tc.ctype {
			t.Fatalf("GET %s Content-Type = %q, want %q", tc.target, got, tc.ctype)
		}
		if got := rec.Body.String(); got != tc.body {
			t.Fatalf("GET %s body = %q, want %q", tc.target, got, tc.body)
		}
	}

	// A path that tries to climb out of the bundle cannot: it is cleaned into
	// the bundle (the SPA fallback answers the shell), and the file system is
	// never asked for anything outside it.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/../secret"}, Host: "x"})
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>shell</html>" {
		t.Fatalf("traversal path = %d %q, want the index shell from inside the bundle", rec.Code, rec.Body.String())
	}

	// Only GET and HEAD serve the bundle.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / = %d, want 405", rec.Code)
	}

	// No bundle embedded: 404, not a panic.
	empty := &Handler{}
	rec = httptest.NewRecorder()
	empty.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET / with no Static = %d, want 404", rec.Code)
	}
}

// encodingFS is a fake bundle that knows which of its files are stored
// gzipped, like internal/webui.FS. Like webui it accepts the name with or
// without a leading slash and records what it was asked.
type encodingFS struct {
	fstest.MapFS
	gz    map[string]bool
	asked []string
}

func (f *encodingFS) Encoding(name string) string {
	f.asked = append(f.asked, name)
	if f.gz[strings.TrimPrefix(name, "/")] {
		return "gzip"
	}
	return ""
}

func gzipBytes(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return b.Bytes()
}

// A bundle that knows a file is stored gzipped gets Content-Encoding for it
// (GET and HEAD alike, Content-Length stays the stored byte count); a bundle
// that does not know, and a 404, get no such header.
func TestStaticBundleContentEncoding(t *testing.T) {
	const wasmText = "this is the wasm module, gzipped on disk"
	gzWasm := gzipBytes(t, wasmText)
	gzExec := gzipBytes(t, "console.log('wasm_exec')")
	bundle := &encodingFS{
		MapFS: fstest.MapFS{
			"index.html":    {Data: []byte("<html>shell</html>")},
			"hufu-ssh.wasm": {Data: gzWasm},
			"wasm_exec.js":  {Data: gzExec},
		},
		gz: map[string]bool{"hufu-ssh.wasm": true, "wasm_exec.js": true},
	}
	h := &Handler{Static: bundle}

	// GET: the header is there, the body is the stored gzip and decodes back.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hufu-ssh.wasm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hufu-ssh.wasm = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/wasm" {
		t.Fatalf("Content-Type = %q, want application/wasm", got)
	}
	if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(gzWasm)) {
		t.Fatalf("GET Content-Length = %q, want %d (the stored gz bytes)", got, len(gzWasm))
	}
	if !bytes.Equal(rec.Body.Bytes(), gzWasm) {
		t.Fatalf("body is not the stored gzipped bytes (%d served, %d stored)", rec.Body.Len(), len(gzWasm))
	}
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	_ = zr.Close()
	if string(plain) != wasmText {
		t.Fatalf("gunzipped body = %q, want %q", plain, wasmText)
	}

	// HEAD: the same header, no body, Content-Length = the stored gz bytes.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/wasm_exec.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD /wasm_exec.js = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("HEAD Content-Encoding = %q, want gzip", got)
	}
	if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(gzExec)) {
		t.Fatalf("HEAD Content-Length = %q, want %d (the stored gz bytes)", got, len(gzExec))
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD served %d body bytes, want 0", rec.Body.Len())
	}

	// A file the bundle says is stored as is: no header.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /index.html = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("GET /index.html Content-Encoding = %q, want none", got)
	}

	// 404: no header either.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hufu-ssh.wasm.map", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /hufu-ssh.wasm.map = %d, want 404", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("404 Content-Encoding = %q, want none", got)
	}

	// The name handed to Encoding is the served file's name, without a
	// leading slash.
	for _, want := range []string{"hufu-ssh.wasm", "wasm_exec.js", "index.html"} {
		found := false
		for _, n := range bundle.asked {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("Encoding was asked for %v, never %q", bundle.asked, want)
		}
	}

	// A plain fs.FS with no Encoding method: no header, bytes untouched.
	plainFS := &Handler{Static: fstest.MapFS{"hufu-ssh.wasm": {Data: gzWasm}}}
	rec = httptest.NewRecorder()
	plainFS.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hufu-ssh.wasm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with a plain FS = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("plain FS Content-Encoding = %q, want none", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), gzWasm) {
		t.Fatal("plain FS body changed")
	}
}

// echoDeviceUpstream is the fake mux server behind a DialDevice pipe: it
// answers the hello with a ServerInfo naming dev, so the browser sees exactly
// which identity its own upstream connection was opened for.
func echoDeviceUpstream(conn net.Conn, dev wire.DeviceIdentity) {
	go func() {
		defer conn.Close()
		rd := wire.NewReader(conn)
		for {
			f, err := rd.Next()
			if err != nil {
				return
			}
			if f.Kind != wire.KindHello {
				continue
			}
			info := &wire.ServerInfo{Proto: wire.Proto, MinProto: wire.MinProto, Device: dev}
			if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindHelloAck,
				HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: info}}); err != nil {
				return
			}
		}
	}()
}

// deviceEchoDialer implements DeviceDialer, records every identity it was
// handed (as the argument and on the context), and answers each hello on the
// pipe with the device it was given. When arrived/release are set, the dials
// wait in the dialer until the test releases them, so several connections can
// be inside DialDevice at the same time.
type deviceEchoDialer struct {
	arrived chan struct{}
	release chan struct{}

	mu       sync.Mutex
	arg      []wire.DeviceIdentity
	ctxDev   []wire.DeviceIdentity
	problems []string
}

// Dial satisfies Dialer only so the type can be assigned to Handler.Dial; the
// gate must never reach it, because DialDevice is the method it implements.
func (d *deviceEchoDialer) Dial(ctx context.Context) (net.Conn, error) {
	return nil, errors.New("Dial called on a DeviceDialer: the gate must call DialDevice")
}

func (d *deviceEchoDialer) DialDevice(ctx context.Context, dev wire.DeviceIdentity) (net.Conn, error) {
	if d.arrived != nil {
		d.arrived <- struct{}{}
		<-d.release
	}
	ctxDev, ok := DeviceFromContext(ctx)
	d.mu.Lock()
	d.arg = append(d.arg, dev)
	d.ctxDev = append(d.ctxDev, ctxDev)
	switch {
	case !ok:
		d.problems = append(d.problems, "the context of DialDevice carried no device")
	case ctxDev.ID != dev.ID || ctxDev.Kind != dev.Kind || fmt.Sprint(ctxDev.Caps) != fmt.Sprint(dev.Caps):
		d.problems = append(d.problems, fmt.Sprintf("DialDevice argument %+v differs from the device on its context %+v", dev, ctxDev))
	}
	d.mu.Unlock()
	srv, cli := net.Pipe()
	echoDeviceUpstream(srv, dev)
	return cli, nil
}

func (d *deviceEchoDialer) snapshot() (arg, ctxDev []wire.DeviceIdentity, problems []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]wire.DeviceIdentity(nil), d.arg...),
		append([]wire.DeviceIdentity(nil), d.ctxDev...),
		append([]string(nil), d.problems...)
}

// Concurrent browser connections for devices of different privilege: every
// upstream dial gets its own connection's device — as DialDevice's argument
// and on the context — and the hello answer each browser sees names that
// device, never the other one. The dialer holds all four DialDevice calls
// until every one of them has arrived, so the four upgrades overlap.
func TestDialDeviceGetsEachConnectionsDevice(t *testing.T) {
	high := wire.DeviceIdentity{ID: "dev-high", Name: "admin-laptop", Kind: wire.DeviceDesktop,
		Caps: []string{"read", "exec", "session", "forward", "approve", "audit", "admin"}}
	low := wire.DeviceIdentity{ID: "dev-low", Name: "readonly-browser", Kind: wire.DeviceMCP, Caps: []string{"read"}}
	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{
		"tok-high": high,
		"tok-low":  low,
	}}
	dialer := &deviceEchoDialer{arrived: make(chan struct{}, 4), release: make(chan struct{})}
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: dialer})
	defer srv.Close()

	type attempt struct {
		token string
		want  wire.DeviceIdentity
	}
	attempts := []attempt{{"tok-high", high}, {"tok-low", low}, {"tok-high", high}, {"tok-low", low}}
	if len(attempts) != cap(dialer.arrived) {
		t.Fatalf("the barrier expects %d dials", cap(dialer.arrived))
	}
	errs := make(chan error, len(attempts))
	var wg sync.WaitGroup
	for _, a := range attempts {
		wg.Add(1)
		go func(a attempt) {
			defer wg.Done()
			c, resp, err := dialWSErr(t, srv.URL, "/mux", http.Header{"Authorization": {"Bearer " + a.token}})
			if err != nil {
				errs <- err
				return
			}
			_ = resp.Body.Close()
			defer c.conn.Close()
			if resp.StatusCode != http.StatusSwitchingProtocols {
				errs <- fmt.Errorf("upgrade for %s: status = %d, want 101", a.token, resp.StatusCode)
				return
			}
			if err := c.sendFrame(true, wsOpText, []byte(`{"op":"hello","proto":2}`+"\n")); err != nil {
				errs <- err
				return
			}
			var buf bytes.Buffer
			line, err := c.readLineBuf(&buf)
			if err != nil {
				errs <- err
				return
			}
			f, err := wire.DecodeLine([]byte(line))
			if err != nil {
				errs <- err
				return
			}
			if f.Kind != wire.KindHelloAck || f.HelloAck == nil || f.HelloAck.ServerInfo == nil {
				errs <- fmt.Errorf("hello answer = %+v", f)
				return
			}
			got := f.HelloAck.ServerInfo.Device
			if got.ID != a.want.ID || got.Kind != a.want.Kind || fmt.Sprint(got.Caps) != fmt.Sprint(a.want.Caps) {
				errs <- fmt.Errorf("connection for %s got a hello answer naming %+v, want %+v", a.want.ID, got, a.want)
			}
		}(a)
	}
	// Let every DialDevice call arrive before any of them returns.
	for i := 0; i < len(attempts); i++ {
		select {
		case <-dialer.arrived:
		case <-time.After(5 * time.Second):
			close(dialer.release)
			t.Fatalf("only %d of %d DialDevice calls arrived", i, len(attempts))
		}
	}
	close(dialer.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	arg, ctxDev, problems := dialer.snapshot()
	for _, p := range problems {
		t.Error(p)
	}
	if len(arg) != len(attempts) || len(ctxDev) != len(attempts) {
		t.Fatalf("DialDevice called %d times (%d devices on contexts), want %d", len(arg), len(ctxDev), len(attempts))
	}
	counts := map[string]int{}
	for _, d := range arg {
		counts[d.ID]++
	}
	if len(counts) != 2 || counts["dev-high"] != 2 || counts["dev-low"] != 2 {
		t.Fatalf("DialDevice got devices %v, want 2 dev-high and 2 dev-low", counts)
	}
}

// A Dialer that does not implement DeviceDialer is called through Dial, with
// the verified identity available on its context through DeviceFromContext.
func TestDialFallbackCarriesDeviceInContext(t *testing.T) {
	dev := wire.DeviceIdentity{ID: "dev-fallback", Name: "cli-in-browser", Kind: wire.DeviceCLI, Caps: []string{"read", "exec"}}
	verifier := &staticVerifier{tokens: map[string]wire.DeviceIdentity{"tok": dev}}
	var got wire.DeviceIdentity
	var gotOK bool
	checked := make(chan struct{})
	dial := DialerFunc(func(ctx context.Context) (net.Conn, error) {
		got, gotOK = DeviceFromContext(ctx)
		close(checked)
		srv, cli := net.Pipe()
		echoDeviceUpstream(srv, got)
		return cli, nil
	})
	srv := httptest.NewServer(&Handler{Token: verifier, Dial: dial})
	defer srv.Close()

	c, resp := dialWS(t, srv, "/mux", http.Header{"Authorization": {"Bearer tok"}})
	defer c.conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade status = %d, want 101", resp.StatusCode)
	}
	<-checked
	if !gotOK || got.ID != dev.ID || got.Kind != dev.Kind || fmt.Sprint(got.Caps) != fmt.Sprint(dev.Caps) {
		t.Fatalf("DeviceFromContext in Dial = %+v (ok=%v), want %+v", got, gotOK, dev)
	}

	// The hello answer coming back to the browser names the same device.
	c.sendText(`{"op":"hello","proto":2}` + "\n")
	var buf bytes.Buffer
	f := decodeLine(t, c.readLine(&buf))
	if f.Kind != wire.KindHelloAck || f.HelloAck == nil || f.HelloAck.ServerInfo == nil {
		t.Fatalf("hello answer = %+v", f)
	}
	if d := f.HelloAck.ServerInfo.Device; d.ID != dev.ID || d.Kind != dev.Kind {
		t.Fatalf("hello answer device = %+v, want %+v", d, dev)
	}

	// Any other context carries no device.
	if _, ok := DeviceFromContext(context.Background()); ok {
		t.Fatal("DeviceFromContext(context.Background()) reported a device")
	}
}
