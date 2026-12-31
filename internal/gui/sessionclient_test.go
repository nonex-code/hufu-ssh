package gui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// fakeSessionMux is a hand-rolled mux server for the session adapter: it
// answers the hello, records every request line as it arrived (top-level
// fields included), and lets the test push session.out / session.closed
// frames on the session's stream key.
// fakeCall is one request the fake mux server saw: the op and its args object.
type fakeCall struct {
	Op   string
	Args map[string]any
}

type fakeSessionMux struct {
	t     *testing.T
	mu    sync.Mutex
	lines []map[string]any
	calls []fakeCall
	conn  net.Conn
	sid   string
	ep    ipc.Endpoint

	// caps is what the hello grants this device (nil = allCaps).
	caps []string
	// settings is the appearance preference the fake stores for
	// settings_get / settings_set (nil = the server holds none yet, and
	// settings_get answers an empty document).
	settings map[string]string
	// completerState / completer records: the answers completer_state and
	// completer_records_get give (empty = the store has nothing yet).
	completerStateJSON   string
	completerRecordsJSON string
	// completerDenied makes the completer writes answer a capability refusal
	// (a device without admin, as the real server does).
	completerDenied bool

	// copilot_send's answer, per test.
	copilotReply string
	copilotErr   string
	copilotDelay time.Duration
	done         chan struct{}
}

// callFor returns the last call of this op.
func (f *fakeSessionMux) callFor(op string) (fakeCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Op == op {
			return f.calls[i], true
		}
	}
	return fakeCall{}, false
}

func startFakeSessionMux(t *testing.T) *fakeSessionMux {
	t.Helper()
	ep, ln := listenTestEndpoint(t)
	stop := make(chan struct{})
	f := &fakeSessionMux{t: t, ep: ep, done: stop}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = conn
		f.mu.Unlock()
		defer conn.Close()
		rd := wire.NewReader(conn)
		fr, err := rd.Next()
		if err != nil || fr.Kind != wire.KindHello {
			return
		}
		info := wire.ServerInfo{
			Proto: wire.Proto, MinProto: wire.MinProto, Unlocked: true,
			Server: wire.ServerIdentity{Version: "test"},
			Device: wire.DeviceIdentity{ID: "local", Kind: wire.DeviceLocal, Caps: allCaps},
		}
		f.mu.Lock()
		if f.caps != nil {
			info.Device.Caps = f.caps
		}
		f.mu.Unlock()
		if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindHelloAck,
			HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: &info}}); err != nil {
			return
		}
		for {
			f2, err := rd.Next()
			if err != nil {
				return
			}
			if f2.Kind != wire.KindRequest || f2.Request == nil {
				continue
			}
			var line map[string]any
			_ = json.Unmarshal(f2.Raw, &line)
			f.mu.Lock()
			f.lines = append(f.lines, line)
			f.mu.Unlock()

			resp := proto.Response{OK: true}
			// Args of the fs_* / forward_* ops arrive as a JSON object in the
			// request's args field; decode them for the assertions and to answer.
			var args map[string]any
			if rawArgs, ok := line["args"]; ok {
				if b, err := json.Marshal(rawArgs); err == nil {
					_ = json.Unmarshal(b, &args)
				}
			}
			opName, _ := line["op"].(string)
			f.mu.Lock()
			f.calls = append(f.calls, fakeCall{Op: opName, Args: args})
			f.mu.Unlock()

			switch op, _ := line["op"].(string); op {
			case proto.OpConfigGet:
				resp.Data = json.RawMessage(`{"rev":1,"hosts":{},"ai":{"enabled":true,"endpoint":"http://provider.invalid/v1","active_model":"m1","models":[{"id":"m1"}]}}`)
			case "settings_get":
				f.mu.Lock()
				s := f.settings
				f.mu.Unlock()
				if s != nil {
					resp.Data, _ = json.Marshal(map[string]any{
						"ok":             true,
						"theme":          s["theme"],
						"appearance":     appearanceOfThemeKey(s["theme"]),
						"terminal_theme": s["terminal_theme"],
						"language":       s["language"],
					})
				}
			case "settings_set":
				f.mu.Lock()
				if f.settings == nil {
					f.settings = map[string]string{"theme": "system", "terminal_theme": "window", "language": "system"}
				}
				for _, k := range []string{"theme", "terminal_theme", "language"} {
					if v, ok := args[k].(string); ok {
						f.settings[k] = v
					}
				}
				f.mu.Unlock()
				resp.Data = json.RawMessage(`{"ok":true}`)
			case "completer_state":
				f.mu.Lock()
				doc := f.completerStateJSON
				f.mu.Unlock()
				if doc == "" {
					doc = `{"ok":true,"prefs":{"paused":false,"sanitize":true,"retentionDays":90,"maxRowsPerHost":100000,"abbr":[],"pinned":[],"hidden":[]},"abbr":[],"hosts":{}}`
				}
				resp.Data = json.RawMessage(doc)
			case "completer_records_get":
				f.mu.Lock()
				doc := f.completerRecordsJSON
				f.mu.Unlock()
				if doc == "" {
					doc = `{"ok":true,"count":0,"hosts":{}}`
				}
				resp.Data = json.RawMessage(doc)
				// {"host": "x"} narrows the answer to that host, as the real
				// op does: keep only the requested host of the seeded document.
				if host, _ := args["host"].(string); host != "" {
					var doc struct {
						OK    bool                       `json:"ok"`
						Host  string                     `json:"host"`
						Count int                        `json:"count"`
						Hosts map[string]json.RawMessage `json:"hosts"`
					}
					if json.Unmarshal(resp.Data, &doc) == nil && doc.Hosts != nil {
						kept := map[string]json.RawMessage{}
						if raw, ok := doc.Hosts[host]; ok {
							kept[host] = raw
						}
						var n int
						var list []json.RawMessage
						if raw, ok := kept[host]; ok && json.Unmarshal(raw, &list) == nil {
							n = len(list)
						}
						out, _ := json.Marshal(map[string]any{
							"ok": true, "host": host, "count": n, "hosts": kept,
						})
						resp.Data = out
					}
				}
			case "completer_import":
				f.mu.Lock()
				denied := f.completerDenied
				f.mu.Unlock()
				if denied {
					resp = proto.Response{Error: &proto.Error{Code: proto.ErrBlocked, Message: "blocked: admin required"}}
					break
				}
				if prefs, ok := args["prefs"]; ok {
					resp.Data, _ = json.Marshal(map[string]any{"ok": true, "prefs": prefs})
				} else {
					resp.Data = json.RawMessage(`{"ok":true}`)
				}
			case "completer_record_add", "completer_clear_host":
				f.mu.Lock()
				denied := f.completerDenied
				f.mu.Unlock()
				if denied {
					resp = proto.Response{Error: &proto.Error{Code: proto.ErrBlocked, Message: "blocked: admin required"}}
					break
				}
				resp.Data = json.RawMessage(`{"ok":true}`)
			case "ai_models":
				resp.Data = json.RawMessage(`{"ok":true,"count":2,"models":["m1","m2"]}`)
			case "session_open":
				f.mu.Lock()
				f.sid = "s-test1"
				f.mu.Unlock()
				w := true
				resp.Session, resp.Writer = "s-test1", &w
			case "attach_session":
				resp.Session = "s-test1"
			case "fs_home":
				resp.Data = json.RawMessage(`{"session":"s-test1","home":"/home/ops"}`)
			case "fs_list":
				resp.Files = []proto.FSFile{
					{Name: "a.txt", Path: "/home/a.txt", Size: 10, Mode: "-rw-r--r--", ModTime: "2027-01-02T03:04:05Z"},
					{Name: "dir", Path: "/home/dir", Mode: "drwxr-xr-x", IsDir: true},
				}
			case proto.OpUpload, proto.OpDownload:
				// Progress frames carry the request id (wire.StreamXfer).
				raw, _ := json.Marshal(map[string]any{"op": op, "done": 40, "total": 100})
				_ = wire.Encode(conn, &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
					ID: f2.Request.ID, Stream: wire.StreamXfer, Seq: 1, Data: raw,
				}})
				resp.Bytes = 100
			case "upload_dir", "download_dir":
				resp.Bytes = 20
				resp.Data = json.RawMessage(`{"files":2,"bytes":20}`)
			case "forward_start":
				resp.ForwardID = "fw-1"
				resp.Forwards = []proto.ForwardInfo{{
					ID: "fw-1", Host: "prod", Kind: "local", Listen: "127.0.0.1:8080", Target: "10.0.0.5:80",
				}}
			case "ai_session_list":
				// No conversations on the server yet (the migration test seeds
				// the local directory instead).
				resp.Data = json.RawMessage(`{"ok":true,"sessions":[]}`)
			case "ai_session_read":
				resp.Data = json.RawMessage(`{"id":"s1","title":"one","messages":[{"role":"user","text":"hi"}]}`)
			case "ops_status_get":
				resp.Data = json.RawMessage(`{"version":3,"hosts":{"web1":{}}}`)
			case "script_list":
				resp.Data = json.RawMessage(`{"ok":true,"count":2,"scripts":[{"id":"rb1","kind":"runbook","title":"自定义","description":"desc","source":"user","steps":2,"custom":true},{"id":"builtin-rb","kind":"runbook","title":"内嵌","source":"embedded","steps":1,"custom":false}]}`)
			case "script_show":
				resp.Data = json.RawMessage(`{"id":"rb1","kind":"runbook","source":"user","custom":true,"document":{"schema":1,"id":"rb1","title":"自定义","steps":[{"name":"a","safe":"uptime"},{"name":"b","safe":"df -h"}]}}`)
			case "copilot_send":
				f.mu.Lock()
				reply, cerr, delay := f.copilotReply, f.copilotErr, f.copilotDelay
				f.mu.Unlock()
				if delay > 0 {
					select {
					case <-time.After(delay):
					case <-f.done:
						return
					}
				}
				if cerr != "" {
					resp = proto.Response{Error: &proto.Error{Code: proto.ErrInternal, Message: cerr}}
				} else {
					resp.Copilot = &proto.CopilotTurn{ConversationID: "conv-1", Reply: reply}
				}
			}
			if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindResponse,
				Response: &wire.Response{ID: f2.Request.ID, Resp: resp}}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		f.mu.Lock()
		if f.conn != nil {
			_ = f.conn.Close()
		}
		f.mu.Unlock()
		<-done
	})
	return f
}

// pushOut sends one session.out chunk (base64 in a JSON string, the shape the
// daemon's outFrame writes).
func (f *fakeSessionMux) pushOut(data string) {
	raw, _ := json.Marshal(base64.StdEncoding.EncodeToString([]byte(data)))
	f.mu.Lock()
	conn, sid := f.conn, f.sid
	f.mu.Unlock()
	_ = wire.Encode(conn, &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: sid, Stream: wire.StreamSessionOut, Seq: 1, Data: raw,
	}})
}

// pushClosed sends the session.closed frame that ends the stream.
func (f *fakeSessionMux) pushClosed(reason string) {
	f.mu.Lock()
	conn, sid := f.conn, f.sid
	f.mu.Unlock()
	_ = wire.Encode(conn, &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: sid, Stream: wire.StreamSessionClosed, Seq: 2, Reason: reason,
	}})
}

// lineFor returns the first recorded line with this op.
func (f *fakeSessionMux) lineFor(op string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.lines {
		if got, _ := l["op"].(string); got == op {
			return l
		}
	}
	return nil
}

func (f *fakeSessionMux) waitLine(t *testing.T, op string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if l := f.lineFor(op); l != nil {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window never sent %s", op)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestSessionShellOverMux drives the session adapter end to end against the
// fake mux server: session_open carries host/cols/rows at the top of the line
// (they are not proto.Request fields), attach_session replays, the output
// arrives as session.out, keystrokes are queued without waiting, resize is
// synchronous, and the end of the session is io.EOF.
func TestSessionShellOverMux(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	rc := attachTestServer(t, a, f.ep)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sh, err := a.openSession(ctx, rc, "prod", 81, 25)
	if err != nil {
		t.Fatalf("openSession: %v", err)
	}
	if sh.SessionID() != "s-test1" {
		t.Fatalf("session id = %q", sh.SessionID())
	}
	open := f.waitLine(t, "session_open")
	if open["host"] != "prod" || open["cols"] != float64(81) || open["rows"] != float64(25) {
		t.Fatalf("session_open line = %v, want host=prod cols=81 rows=25", open)
	}
	att := f.waitLine(t, "attach_session")
	if att["session"] != "s-test1" || att["since_seq"] != float64(0) {
		t.Fatalf("attach_session line = %v, want session=s-test1 since_seq=0", att)
	}

	// Output arrives on the session's stream, base64 in a JSON string.
	f.pushOut("hello from the server\r\n")
	buf := make([]byte, 64)
	readDone := make(chan int, 1)
	go func() {
		n, _ := sh.Read(buf)
		readDone <- n
	}()
	select {
	case n := <-readDone:
		if got := string(buf[:n]); got != "hello from the server\r\n" {
			t.Fatalf("Read = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no output reached the terminal")
	}

	// Keystrokes are queued and sent in order without a round trip per key.
	if _, err := sh.Write([]byte("l")); err != nil {
		t.Fatal(err)
	}
	if _, err := sh.Write([]byte("s\r")); err != nil {
		t.Fatal(err)
	}
	if l := f.waitLine(t, "session_input"); l["session"] != "s-test1" || l["data"] != "l" {
		t.Fatalf("session_input line = %v", l)
	}

	// Resize is synchronous: by the time it returns the server has it.
	if err := sh.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if l := f.lineFor("session_resize"); l == nil || l["cols"] != float64(120) || l["rows"] != float64(40) {
		t.Fatalf("session_resize line = %v", l)
	}

	// The server closing the session ends the stream with io.EOF.
	f.pushClosed("exited")
	eof := make(chan error, 1)
	go func() {
		_, err := sh.Read(buf)
		eof <- err
	}()
	select {
	case err := <-eof:
		if err != io.EOF {
			t.Fatalf("Read after session.closed = %v, want io.EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session.closed did not end the read")
	}
	if sh.ExitReason() != "exited" {
		t.Fatalf("ExitReason = %q", sh.ExitReason())
	}

	// Close tells the server (session_close kills the PTY and audits it).
	if err := sh.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if l := f.lineFor("session_close"); l == nil || l["session"] != "s-test1" {
		t.Fatalf("session_close line = %v", l)
	}
}
