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
type fakeSessionMux struct {
	t     *testing.T
	mu    sync.Mutex
	lines []map[string]any
	conn  net.Conn
	sid   string
	ep    ipc.Endpoint
}

func startFakeSessionMux(t *testing.T) *fakeSessionMux {
	t.Helper()
	ep, ln := listenTestEndpoint(t)
	f := &fakeSessionMux{t: t, ep: ep}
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
			switch op, _ := line["op"].(string); op {
			case proto.OpConfigGet:
				resp.Data = json.RawMessage(`{}`)
			case "session_open":
				f.mu.Lock()
				f.sid = "s-test1"
				f.mu.Unlock()
				w := true
				resp.Session, resp.Writer = "s-test1", &w
			case "attach_session":
				resp.Session = "s-test1"
			}
			if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindResponse,
				Response: &wire.Response{ID: f2.Request.ID, Resp: resp}}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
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
