package daemon

// Tests for the browser entry: web tokens (issue, verify, rotate, revoke) and
// the rules a browser connection is held to — it is served as the ledger
// device its token names, never as the local socket: no local unlock, no
// create, no hello-declared source, capabilities from the ledger only.

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// webTestServer builds a server whose data directory holds server.json and
// web-tokens.json in dir, with a ledger over that directory.
func webTestServer(t *testing.T, dir string) *Server {
	t.Helper()
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewDeviceLedger(dir, nil)
	s, err := New(Options{
		Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log",
		Network: &NetworkOptions{DataDir: dir, Ledger: ledger},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	return s
}

func TestIssueWebTokenStoreAndVerify(t *testing.T) {
	dir := t.TempDir()
	issue, err := IssueWebToken(dir, "browser", "desktop", []string{"read", "exec", "session", "approve", "audit", "admin"})
	if err != nil {
		t.Fatalf("IssueWebToken: %v", err)
	}
	if !strings.HasPrefix(issue.Token, webTokenPrefix) || issue.DeviceID == "" || issue.Kind != "desktop" {
		t.Fatalf("issue = %+v", issue)
	}
	if issue.ExistingDevice {
		t.Fatal("a new device must not report ExistingDevice")
	}

	// The token is stored only as a SHA-256, never in plaintext.
	raw, err := os.ReadFile(filepath.Join(dir, "web-tokens.json"))
	if err != nil {
		t.Fatalf("web-tokens.json: %v", err)
	}
	if strings.Contains(string(raw), issue.Token) {
		t.Fatalf("web-tokens.json holds the plaintext token: %s", raw)
	}
	if !strings.Contains(string(raw), webTokenHash(issue.Token)) {
		t.Fatalf("web-tokens.json is missing the token hash: %s", raw)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(dir, "web-tokens.json")); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("web-tokens.json mode = %v %v, want 0600", fi, err)
		}
	}
	// The ledger entry exists and holds no public key (a browser has no cert).
	load, err := servconf.LoadServer(dir)
	if err != nil || load.Server == nil {
		t.Fatalf("server.json: %v", err)
	}
	found := false
	for _, d := range load.Server.Devices {
		if d.ID == issue.DeviceID {
			found = true
			if d.Kind != "desktop" || d.PubKey != "" || len(d.Caps) != 6 {
				t.Fatalf("ledger entry = %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("the device is missing from server.json")
	}

	s := webTestServer(t, dir)
	dev, err := s.WebDeviceFromToken(issue.Token)
	if err != nil {
		t.Fatalf("WebDeviceFromToken: %v", err)
	}
	if dev.ID != issue.DeviceID || dev.Kind != "desktop" || len(dev.Caps) != 6 {
		t.Fatalf("device from token = %+v", dev)
	}
	if _, err := s.WebDeviceFromToken("hufu-web-bogus"); err == nil {
		t.Fatal("an unknown token must be refused")
	}
	if _, err := s.WebDeviceFromToken(""); err == nil {
		t.Fatal("an empty token must be refused")
	}

	// Rotating the token for the same device kills the old one.
	rot, err := IssueWebToken(dir, "browser", "desktop", []string{"read"})
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if !rot.ExistingDevice || rot.DeviceID != issue.DeviceID {
		t.Fatalf("rotate = %+v", rot)
	}
	if _, err := s.WebDeviceFromToken(issue.Token); err == nil {
		t.Fatal("the old token must stop working after a rotation")
	}
	dev, err = s.WebDeviceFromToken(rot.Token)
	if err != nil || len(dev.Caps) != 1 || dev.Caps[0] != "read" {
		t.Fatalf("rotated token: %+v %v", dev, err)
	}

	// A machine kind can never be issued a human-only capability.
	if _, err := IssueWebToken(dir, "model", "mcp", []string{"read", "admin"}); err == nil {
		t.Fatal("an mcp device with admin must be refused at issue time")
	}
	if _, err := IssueWebToken(dir, "browser", "cli", []string{"read"}); err == nil {
		t.Fatal("a device name already taken by another kind must be refused")
	}

	// device revoke kills the token at once.
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	rev, _ := json.Marshal(map[string]any{"id": rot.DeviceID})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceRevoke, Args: rev}); !r.OK {
		t.Fatalf("device_revoke = %+v", r.Error)
	}
	if _, err := s.WebDeviceFromToken(rot.Token); err == nil {
		t.Fatal("a revoked device's token must be refused")
	}

	// An untrusted web-tokens.json (0644 on POSIX) is ignored: fail closed.
	if runtime.GOOS != "windows" {
		dir2 := t.TempDir()
		issue2, err := IssueWebToken(dir2, "b2", "desktop", []string{"read"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir2, "web-tokens.json"), 0o644); err != nil {
			t.Fatal(err)
		}
		s2 := webTestServer(t, dir2)
		if _, err := s2.WebDeviceFromToken(issue2.Token); err == nil {
			t.Fatal("a token file with open permissions must be ignored")
		}
	}
}

// dialWebMux runs one hello + requests over ServeWebMux and returns the frames
// the daemon wrote.
func dialWebMux(t *testing.T, s *Server, dev wire.DeviceIdentity, helloClient string, requests ...string) []map[string]any {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	go s.ServeWebMux(server, dev)
	hello := `{"op":"hello","proto":2`
	if helloClient != "" {
		hello += `,"client":{"name":"` + helloClient + `"}`
	}
	hello += "}\n"
	lines := append([]string{hello}, requests...)
	go func() {
		for _, l := range lines {
			_, _ = client.Write([]byte(l))
		}
	}()
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	rd := wire.NewReader(client)
	var out []map[string]any
	for i := 0; i < len(lines); i++ {
		f, err := rd.Next()
		if err != nil {
			break
		}
		var v map[string]any
		_ = json.Unmarshal(f.Raw, &v)
		out = append(out, v)
	}
	return out
}

// The browser is never the local socket: capabilities come from the ledger
// (passing more in the identity does not help), unlock stays behind
// allow_remote_unlock, create:true is refused and the hello name is ignored.
func TestServeWebMuxIsNotLocal(t *testing.T) {
	dir := t.TempDir()
	issue, err := IssueWebToken(dir, "reader", "cli", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	// A serve-form server whose vault is locked (no key) so unlock matters.
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewDeviceLedger(dir, nil)
	s, err := New(Options{
		Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log",
		Network: &NetworkOptions{DataDir: dir, Ledger: ledger}, OwnVault: true, VaultKey: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	t.Setenv("HOME", dir)

	// The caller claims all seven capabilities and kind desktop; the ledger
	// device holds read only and is kind cli. The ledger wins.
	claim := wire.DeviceIdentity{ID: issue.DeviceID, Kind: wire.DeviceDesktop, Caps: allCapsForTest()}
	frames := dialWebMux(t, s, claim, "gui",
		`{"id":"c1","op":"server_info"}`+"\n",
		`{"id":"c2","op":"hosts"}`+"\n",
		`{"id":"c3","op":"exec","host":"h1","command":["id"]}`+"\n",
		`{"id":"c4","op":"unlock","passphrase":"whatever"}`+"\n",
		`{"id":"c5","op":"unlock","passphrase":"first","create":true}`+"\n",
	)
	if len(frames) < 4 {
		t.Fatalf("only %d frames came back: %v", len(frames), frames)
	}
	// server_info (hello ack shape) carries the ledger device, not the claim.
	info, _ := frames[0]["device"].(map[string]any)
	if info["kind"] != "cli" || info["id"] != issue.DeviceID {
		t.Fatalf("server_info device = %v", info)
	}
	if caps, _ := info["caps"].([]any); len(caps) != 1 || caps[0] != "read" {
		t.Fatalf("caps must come from the ledger (read only), got %v", info["caps"])
	}
	// exec is refused: read only.
	var execResp map[string]any
	for _, f := range frames {
		if resp, ok := f["resp"].(map[string]any); ok && f["id"] == "c3" {
			execResp = resp
		}
	}
	if execResp == nil {
		t.Fatalf("no response for exec: %v", frames)
	}
	if e, _ := execResp["error"].(map[string]any); e == nil || e["code"] != proto.ErrBlocked {
		t.Fatalf("exec with read only = %v, want blocked", execResp)
	}
	// unlock and create:true are refused with the remote-unlock block: the
	// browser is not the local socket.
	for _, id := range []string{"c4", "c5"} {
		var got map[string]any
		for _, f := range frames {
			if r, ok := f["resp"].(map[string]any); ok && f["id"] == id {
				got = r
			}
		}
		if got == nil {
			t.Fatalf("no response for %s: %v", id, frames)
		}
		if e, _ := got["error"].(map[string]any); e == nil || e["code"] != proto.ErrBlocked {
			t.Fatalf("%s = %v, want blocked", id, got)
		}
	}
}

// The audit source of a browser connection is the ledger device's kind, not
// the hello's client name: a cli device that declares "gui" stays cli, and a
// desktop device is gui.
func TestServeWebMuxSourceFollowsLedgerKind(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want string
	}{
		{"desktop", proto.SourceGUI},
		{"cli", proto.SourceCLI},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			issue, err := IssueWebToken(dir, "b-"+tc.kind, tc.kind, []string{"read"})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
			if err != nil {
				t.Fatal(err)
			}
			s, err := New(Options{Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log",
				Network: &NetworkOptions{DataDir: dir, Ledger: NewDeviceLedger(dir, nil)}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Shutdown)
			dialWebMux(t, s, wire.DeviceIdentity{ID: issue.DeviceID}, "gui", `{"id":"c1","op":"server_info"}`+"\n")
			waitFor(t, "the audit row", func() bool { return len(readAuditRows(t, s)) > 0 })
			row := lastAuditRow(t, s)
			if row["source"] != tc.want {
				t.Fatalf("audit source = %v, want %v (hello name must be ignored)", row["source"], tc.want)
			}
		})
	}
}

// A revoked device (or one that never existed) cannot open ServeWebMux, and
// the legacy one-shot path is refused on a webgate connection.
func TestServeWebMuxRefusals(t *testing.T) {
	dir := t.TempDir()
	issue, err := IssueWebToken(dir, "b", "cli", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	s := webTestServer(t, dir)

	// Unknown device: the connection is closed without a hello answer.
	client, server := net.Pipe()
	go s.ServeWebMux(server, wire.DeviceIdentity{ID: "dev-nope"})
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	if n, err := client.Read(buf); err == nil && n > 0 {
		t.Fatalf("an unknown device must get no answer, got %q", buf[:n])
	}
	_ = client.Close()

	// A legacy one-shot request (no hello, no id) is refused: local only.
	client, server = net.Pipe()
	go s.ServeWebMux(server, wire.DeviceIdentity{ID: issue.DeviceID})
	go func() { _, _ = client.Write([]byte(`{"op":"hosts"}` + "\n")) }()
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := client.Read(buf); err == nil && n > 0 {
		t.Fatalf("a legacy frame must be refused on a webgate connection, got %q", buf[:n])
	}
	_ = client.Close()
}

// --- a minimal RFC 6455 client for the end-to-end HTTP test ---

func wsTestSend(t *testing.T, w io.Writer, payload []byte) {
	t.Helper()
	hdr := []byte{0x82} // FIN + binary
	switch {
	case len(payload) < 126:
		hdr = append(hdr, 0x80|byte(len(payload)))
	case len(payload) < 1<<16:
		hdr = append(hdr, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		t.Fatalf("test payload too large: %d", len(payload))
	}
	mask := [4]byte{0x11, 0x22, 0x33, 0x44}
	hdr = append(hdr, mask[:]...)
	out := make([]byte, len(payload))
	for i, b := range payload {
		out[i] = b ^ mask[i%4]
	}
	if _, err := w.Write(append(hdr, out...)); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func wsTestRead(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	h, err := r.ReadByte()
	if err != nil {
		return nil
	}
	b1, err := r.ReadByte()
	if err != nil {
		return nil
	}
	if h&0x0f == 0x8 { // close
		return nil
	}
	length := int(b1 & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil
		}
		length = int(ext[0])<<8 | int(ext[1])
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil
		}
		length = 0
		for _, b := range ext {
			length = length<<8 | int(b)
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil
	}
	return payload
}

func TestWebHTTPHandlerEndToEnd(t *testing.T) {
	dir := t.TempDir()
	issue, err := IssueWebToken(dir, "browser", "desktop", []string{"read", "exec", "session", "approve", "audit", "admin"})
	if err != nil {
		t.Fatal(err)
	}
	s := webTestServer(t, dir)

	var logMu sync.Mutex
	var logLines []string
	logf := func(format string, args ...any) {
		logMu.Lock()
		logLines = append(logLines, format)
		logMu.Unlock()
	}
	srv := httptest.NewServer(s.NewWebHandler(logf))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	// Static: the bundle is served without a token, with the SPA fallback.
	for _, p := range []string{"/", "/hosts/3"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, resp.StatusCode)
		}
	}

	// The mux endpoint refuses without a token and with a wrong one.
	for _, p := range []string{"/mux", "/mux?access_token=hufu-web-bogus"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s = %d, want 401", p, resp.StatusCode)
		}
	}

	// A real WebSocket upgrade: hello + requests over the bridge, authenticated
	// with the token in the query (what a browser does).
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	hs := "GET /mux?access_token=" + issue.Token + " HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(key) + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(hs)); err != nil {
		t.Fatalf("handshake write: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake = %v %v, want 101", resp, err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	wsTestSend(t, conn, []byte(`{"op":"hello","proto":2}`+"\n"))
	wsTestSend(t, conn, []byte(`{"id":"c1","op":"hosts"}`+"\n"))
	wsTestSend(t, conn, []byte(`{"id":"c2","op":"unlock","passphrase":"x","create":true}`+"\n"))

	var buf []byte
	lines := map[string]map[string]any{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (lines["c1"] == nil || lines["c2"] == nil) {
		if msg := wsTestRead(t, br); msg != nil {
			buf = append(buf, msg...)
		}
		for {
			i := strings.IndexByte(string(buf), '\n')
			if i < 0 {
				break
			}
			line := string(buf[:i])
			buf = buf[i+1:]
			var v map[string]any
			if json.Unmarshal([]byte(line), &v) == nil {
				if id, _ := v["id"].(string); id != "" {
					lines[id] = v
				}
			}
		}
	}
	if lines["c1"] == nil {
		t.Fatalf("no response to hosts over the WebSocket: %v", lines)
	}
	if respObj, _ := lines["c1"]["resp"].(map[string]any); respObj["ok"] != true {
		t.Fatalf("hosts over the WebSocket = %v", lines["c1"])
	}
	if lines["c2"] == nil {
		t.Fatalf("no response to unlock over the WebSocket: %v", lines)
	}
	unlockResp, _ := lines["c2"]["resp"].(map[string]any)
	if e, _ := unlockResp["error"].(map[string]any); e == nil || e["code"] != proto.ErrBlocked {
		t.Fatalf("unlock with create over the WebSocket = %v, want blocked (a browser is not local)", unlockResp)
	}

	// No log line may carry the token or the query string.
	logMu.Lock()
	defer logMu.Unlock()
	for _, l := range logLines {
		if strings.Contains(l, issue.Token) || strings.Contains(l, "hufu-web-") || strings.Contains(l, "access_token") {
			t.Fatalf("a log line leaked the token or the query: %q", l)
		}
	}
}

// device_list marks the browser device row (a token on file) without ever
// exposing the token.
func TestDeviceListMarksWebTokens(t *testing.T) {
	dir := t.TempDir()
	issue, err := IssueWebToken(dir, "browser", "desktop", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	s := webTestServer(t, dir)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceList})
	if !r.OK {
		t.Fatalf("device_list = %+v", r.Error)
	}
	if strings.Contains(string(r.Data), issue.Token) || strings.Contains(string(r.Data), "token_sha256") {
		t.Fatalf("device_list leaked token material: %s", r.Data)
	}
	if !strings.Contains(string(r.Data), `"web_token":true`) {
		t.Fatalf("device_list does not mark the web-token device: %s", r.Data)
	}
}
