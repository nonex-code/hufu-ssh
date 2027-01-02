package daemon

// Tests for the session registry: the ops, the ring replay, the write lease,
// the idle reaper and the audit rules. The PTY is a fake (fakePTY), so nothing
// here needs an SSH host.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// fakePTY stands in for the SSH channel behind a session: a test feeds what
// the "shell" prints and reads back what the server typed into it.
type fakePTY struct {
	mu      sync.Mutex
	pending []byte
	in      []byte
	cols    int
	rows    int
	closed  bool
	feed    chan []byte
	done    chan struct{}
}

func newFakePTY() *fakePTY {
	return &fakePTY{feed: make(chan []byte, 64), done: make(chan struct{})}
}

// push makes the PTY produce these bytes, which the pump turns into session.out.
func (p *fakePTY) push(s string) { p.feed <- []byte(s) }

// eof ends the output the way a shell exiting does (the session then closes
// with reason "exited"). Call it at most once, and not after Close.
func (p *fakePTY) eof() { close(p.feed) }

func (p *fakePTY) Read(b []byte) (int, error) {
	p.mu.Lock()
	if len(p.pending) > 0 {
		n := copy(b, p.pending)
		p.pending = p.pending[n:]
		p.mu.Unlock()
		return n, nil
	}
	p.mu.Unlock()
	select {
	case data, ok := <-p.feed:
		if !ok {
			return 0, io.EOF
		}
		n := copy(b, data)
		if n < len(data) {
			p.mu.Lock()
			p.pending = append(p.pending, data[n:]...)
			p.mu.Unlock()
		}
		return n, nil
	case <-p.done:
		return 0, io.ErrClosedPipe
	}
}

func (p *fakePTY) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	p.in = append(p.in, b...)
	return len(b), nil
}

func (p *fakePTY) Resize(cols, rows int) error {
	p.mu.Lock()
	p.cols, p.rows = cols, rows
	p.mu.Unlock()
	return nil
}

func (p *fakePTY) Close() error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.done)
	}
	p.mu.Unlock()
	return nil
}

func (p *fakePTY) typed() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.in)
}

func (p *fakePTY) size() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows
}

func (p *fakePTY) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// frameSink collects the frames a mux connection would have been sent.
type frameSink struct {
	mu     sync.Mutex
	frames []*wire.Frame
}

func (fs *frameSink) sink() eventSink {
	return func(f *wire.Frame) bool {
		fs.mu.Lock()
		fs.frames = append(fs.frames, f)
		fs.mu.Unlock()
		return true
	}
}

// streams lists the stream frames carrying this stream name.
func (fs *frameSink) streams(name string) []*wire.Stream {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var out []*wire.Stream
	for _, f := range fs.frames {
		if f.Kind == wire.KindStream && f.Stream != nil && f.Stream.Stream == name {
			out = append(out, f.Stream)
		}
	}
	return out
}

// decoded concatenates the base64 payload of every stream frame with this name.
func (fs *frameSink) decoded(name string) (s string, ok bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var b strings.Builder
	for _, f := range fs.frames {
		if f.Kind != wire.KindStream || f.Stream == nil || f.Stream.Stream != name {
			continue
		}
		raw, err := decodeStreamData(f.Stream)
		if err != nil {
			return "", false
		}
		b.WriteString(raw)
		ok = true
	}
	return b.String(), ok
}

// decodedLen is decoded without failing the test, for polling.
func (fs *frameSink) decodedLen(name string) int {
	s, _ := fs.decoded(name)
	return len(s)
}

// events lists the subscription events seen on one topic, decoded.
func (fs *frameSink) events(topic string) []map[string]any {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var out []map[string]any
	for _, f := range fs.frames {
		if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Topic != topic {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(f.Event.Event, &payload); err != nil {
			continue
		}
		out = append(out, payload)
	}
	return out
}

func decodeStreamData(st *wire.Stream) (string, error) {
	var b64 string
	if err := json.Unmarshal(st.Data, &b64); err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// sessionConn is one mux connection as the session ops see it: an id, a
// device identity and a sink that keeps the frames the server sends.
func sessionConn(id, devID, name string) (*muxConn, *frameSink) {
	fs := &frameSink{}
	return &muxConn{
		id:   id,
		dev:  wire.DeviceIdentity{ID: devID, Name: name, Kind: wire.DeviceCLI, Caps: []string{"session"}},
		sink: fs.sink(),
	}, fs
}

// pipeConn is a mux connection with a real net.Conn, for the tests that drive
// the full mux request path (serveMuxRequest writes the response to the conn).
func pipeConn(t *testing.T, id, devID, name string) *muxConn {
	t.Helper()
	srvConn, cliConn := net.Pipe()
	t.Cleanup(func() {
		_ = srvConn.Close()
		_ = cliConn.Close()
	})
	go func() { _, _ = io.Copy(io.Discard, cliConn) }()
	fs := &frameSink{}
	return &muxConn{
		id:      id,
		conn:    srvConn,
		writeMu: &sync.Mutex{},
		dev:     wire.DeviceIdentity{ID: devID, Name: name, Kind: wire.DeviceCLI, Caps: []string{"session"}},
		sink:    fs.sink(),
	}
}

// sessionTestServer is a daemon whose PTY is a fake: "h1" opens one and hands
// it back on the returned channel, anything else is an unknown host.
func sessionTestServer(t *testing.T) (*Server, chan *fakePTY) {
	t.Helper()
	// An unlocked vault: the mux path refuses every op but unlock and
	// server_info while it is locked, and the audit test drives that path.
	s := newTestServer(t, nil, "correct-horse")
	created := make(chan *fakePTY, 8)
	s.sessionPTY = func(ctx context.Context, host string, cols, rows int) (ptySession, error) {
		if host != "h1" {
			return nil, errf(proto.ErrUnknownHost, "no host %q in the configuration", host)
		}
		p := newFakePTY()
		p.cols, p.rows = cols, rows
		created <- p
		return p, nil
	}
	return s, created
}

func openSession(t *testing.T, s *Server, mc *muxConn) string {
	t.Helper()
	resp, _ := s.handleSessionOp(context.Background(), mc,
		proto.Request{Op: "session_open", Host: "h1"}, json.RawMessage(`{"host":"h1","cols":120,"rows":40}`))
	if !resp.OK {
		t.Fatalf("session_open failed: %+v", resp.Error)
	}
	if resp.Session == "" || resp.Writer == nil || !*resp.Writer {
		t.Fatalf("session_open must answer session + writer:true, got %+v", resp)
	}
	if resp.Remote != "" {
		t.Fatalf("session_open borrowed Response.Remote = %q", resp.Remote)
	}
	return resp.Session
}

func TestSessionOpenInputAndStreamOut(t *testing.T) {
	s, created := sessionTestServer(t)
	mc, sink := sessionConn("conn-1", "dev-a", "t-cli")
	ctx := context.Background()

	id := openSession(t, s, mc)
	pty := <-created
	if cols, rows := pty.size(); cols != 120 || rows != 40 {
		t.Fatalf("pty size = %dx%d, want 120x40", cols, rows)
	}

	// attach: the opener is attached from byte 0 and still holds the lease
	att, _ := s.handleSessionOp(ctx, mc, proto.Request{Op: "attach_session"},
		json.RawMessage(`{"session":"`+id+`","since_seq":0}`))
	if !att.OK || att.Session != id || att.SeqFrom != 0 || att.Truncated {
		t.Fatalf("attach_session = %+v", att)
	}
	if att.Writer == nil || !*att.Writer {
		t.Fatalf("the lease holder must be told it may write: %+v", att)
	}

	// output from the PTY arrives as a session.out stream frame addressed by
	// the session id, seq = the byte offset after the data
	pty.push("hello\r\n")
	waitFor(t, "the session.out frame", func() bool { return sink.decodedLen(wire.StreamSessionOut) >= 7 })
	if got, _ := sink.decoded(wire.StreamSessionOut); got != "hello\r\n" {
		t.Fatalf("stream out = %q", got)
	}
	outs := sink.streams(wire.StreamSessionOut)
	if outs[0].Sub != id {
		t.Fatalf("stream sub = %q, want the session id %q", outs[0].Sub, id)
	}
	if outs[0].Seq != 7 {
		t.Fatalf("first frame seq = %d, want 7 (bytes produced)", outs[0].Seq)
	}

	// input from the lease holder reaches the PTY
	in, _ := s.handleSessionOp(ctx, mc, proto.Request{Op: "session_input"},
		json.RawMessage(`{"session":"`+id+`","data":"ls\n"}`))
	if !in.OK {
		t.Fatalf("session_input from the writer: %+v", in.Error)
	}
	if got := pty.typed(); got != "ls\n" {
		t.Fatalf("pty got %q", got)
	}

	// resize reaches the PTY
	if r, _ := s.handleSessionOp(ctx, mc, proto.Request{Op: "session_resize"},
		json.RawMessage(`{"session":"`+id+`","cols":200,"rows":50}`)); !r.OK {
		t.Fatalf("session_resize: %+v", r.Error)
	}
	if cols, rows := pty.size(); cols != 200 || rows != 50 {
		t.Fatalf("pty size after resize = %dx%d, want 200x50", cols, rows)
	}

	// session_close is the one op that kills the PTY
	cl, _ := s.handleSessionOp(ctx, mc, proto.Request{Op: "session_close"},
		json.RawMessage(`{"session":"`+id+`"}`))
	if !cl.OK {
		t.Fatalf("session_close: %+v", cl.Error)
	}
	closed := sink.streams(wire.StreamSessionClosed)
	if len(closed) != 1 || closed[0].Reason != "killed" || closed[0].Sub != id {
		t.Fatalf("session.closed frames = %+v", closed)
	}
	if !pty.isClosed() {
		t.Fatal("session_close did not kill the PTY")
	}
	if s.sessions.get(id) != nil {
		t.Fatal("the closed session is still in the store")
	}
}

func TestAttachReplaySinceSeqAndTruncated(t *testing.T) {
	s := newTestServer(t, nil, "")
	se := newSessionForTest(s, "s-ring", newFakePTY())
	se.appendOut([]byte("0123456789"))

	// an offset inside the ring: the replay starts exactly there
	mc, sink := sessionConn("conn-2", "dev-b", "t-cli")
	resp, _ := s.handleSessionOp(context.Background(), mc, proto.Request{Op: "attach_session"},
		json.RawMessage(`{"session":"s-ring","since_seq":4}`))
	if !resp.OK || resp.Truncated || resp.SeqFrom != 4 || resp.Session != "s-ring" {
		t.Fatalf("attach since 4 = %+v", resp)
	}
	if resp.Writer == nil || *resp.Writer {
		t.Fatalf("a reader that does not hold the lease must be told writer:false, got %v", resp.Writer)
	}
	if got, _ := sink.decoded(wire.StreamSessionOut); got != "456789" {
		t.Fatalf("replay from 4 = %q", got)
	}
	if st := sink.streams(wire.StreamSessionOut)[0]; st.Seq != 10 {
		t.Fatalf("replay frame seq = %d, want 10", st.Seq)
	}

	// roll the ring: 300 KiB through a 256 KiB ring
	chunk := bytes.Repeat([]byte("a"), 1024)
	for i := 0; i < 300; i++ {
		se.appendOut(chunk)
	}
	total := int64(10 + 300*1024)
	base := total - sessionRingCap
	if got := se.offsets(); got != (offsets{base: base, total: total}) {
		t.Fatalf("offsets = %+v, want base %d total %d", got, base, total)
	}

	// an offset older than the ring: truncated, and the replay starts at base
	old, oldSink := sessionConn("conn-3", "dev-c", "t-cli")
	resp2, _ := s.handleSessionOp(context.Background(), old, proto.Request{Op: "attach_session"},
		json.RawMessage(`{"session":"s-ring","since_seq":5}`))
	if !resp2.OK || !resp2.Truncated {
		t.Fatalf("attach from a rolled-off offset must be truncated: %+v", resp2)
	}
	if resp2.SeqFrom != base {
		t.Fatalf("seq_from = %d, want the ring base %d", resp2.SeqFrom, base)
	}
	if n := oldSink.decodedLen(wire.StreamSessionOut); n != sessionRingCap {
		t.Fatalf("truncated replay = %d bytes, want the whole ring %d", n, sessionRingCap)
	}

	// live output continues after the replay with a higher seq
	se.appendOut([]byte("tail"))
	waitFor(t, "the live frame after the replay", func() bool {
		outs := oldSink.streams(wire.StreamSessionOut)
		return len(outs) == 2 && outs[1].Seq == total+4
	})
	if got, _ := oldSink.decoded(wire.StreamSessionOut); !strings.HasSuffix(got, "tail") {
		t.Fatalf("out ends with %q, want tail", got[len(got)-8:])
	}
}

func TestSessionLeaseNotWriterAndSessionGone(t *testing.T) {
	s, created := sessionTestServer(t)
	writer, writerSink := sessionConn("conn-1", "dev-a", "t-cli")
	other, _ := sessionConn("conn-2", "dev-b", "t-cli")
	ctx := context.Background()
	id := openSession(t, s, writer)
	pty := <-created

	// a connection without the lease cannot type
	bad, _ := s.handleSessionOp(ctx, other, proto.Request{Op: "session_input"},
		json.RawMessage(`{"session":"`+id+`","data":"rm -rf /\n"}`))
	if bad.OK || bad.Error == nil || bad.Error.Code != "not_writer" {
		t.Fatalf("session_input from a reader = %+v, want code not_writer", bad)
	}
	if bad.ExitCodeFor() != 1 {
		t.Fatalf("not_writer exits %d, want 1", bad.ExitCodeFor())
	}
	if got := pty.typed(); got != "" {
		t.Fatalf("a refused session_input still wrote %q into the PTY", got)
	}

	// take:true hands the lease over and the sessions topic learns it
	s.bus.subscribe("sub-1", "conn-9", []string{wire.TopicSessions}, nil, writerSink.sink())
	lease, _ := s.handleSessionOp(ctx, other, proto.Request{Op: "session_lease"},
		json.RawMessage(`{"session":"`+id+`","take":true}`))
	if !lease.OK || lease.Writer == nil || !*lease.Writer || lease.Session != id {
		t.Fatalf("session_lease = %+v", lease)
	}
	var sawLease bool
	for _, ev := range writerSink.events(wire.TopicSessions) {
		if ev["type"] == "session.lease" && ev["session"] == id && ev["writer"] == "conn-2" {
			sawLease = true
		}
	}
	if !sawLease {
		t.Fatalf("no session.lease event on the sessions topic: %v", writerSink.events(wire.TopicSessions))
	}

	// the previous holder lost the lease, the new one has it
	old, _ := s.handleSessionOp(ctx, writer, proto.Request{Op: "session_input"},
		json.RawMessage(`{"session":"`+id+`","data":"x"}`))
	if old.Error == nil || old.Error.Code != "not_writer" {
		t.Fatalf("the old writer could still type: %+v", old)
	}
	now, _ := s.handleSessionOp(ctx, other, proto.Request{Op: "session_input"},
		json.RawMessage(`{"session":"`+id+`","data":"x"}`))
	if !now.OK {
		t.Fatalf("the new writer could not type: %+v", now.Error)
	}

	// every session op on an unknown id answers session_gone, which exits 1
	for _, op := range []string{"attach_session", "session_input", "session_resize", "session_lease", "session_close"} {
		r, _ := s.handleSessionOp(ctx, writer, proto.Request{Op: op, Host: "h1"},
			json.RawMessage(`{"session":"s-nope","take":true,"data":"x","cols":80,"rows":24}`))
		if r.Error == nil || r.Error.Code != "session_gone" {
			t.Errorf("%s on an unknown session = %+v, want code session_gone", op, r)
			continue
		}
		if r.ExitCodeFor() != 1 {
			t.Errorf("%s: session_gone exits %d, want 1", op, r.ExitCodeFor())
		}
		if r.OK {
			t.Errorf("%s: answered ok for a session that does not exist", op)
		}
	}
}

func TestDisconnectDetachesAndAttachReplays(t *testing.T) {
	s, created := sessionTestServer(t)
	mc1, sink1 := sessionConn("conn-1", "dev-a", "t-cli")
	ctx := context.Background()
	id := openSession(t, s, mc1)
	pty := <-created

	if att, _ := s.handleSessionOp(ctx, mc1, proto.Request{Op: "attach_session"},
		json.RawMessage(`{"session":"`+id+`","since_seq":0}`)); !att.OK {
		t.Fatalf("attach_session = %+v", att.Error)
	}
	pty.push("before")
	waitFor(t, "the first output", func() bool { return sink1.decodedLen(wire.StreamSessionOut) >= 6 })

	// the client's connection drops: detach, not kill (on_disconnect = keep)
	s.sessions.detachOwner("conn-1")
	if s.sessions.get(id) == nil {
		t.Fatal("a disconnect killed the session")
	}
	if pty.isClosed() {
		t.Fatal("a disconnect closed the PTY")
	}

	// output produced while nobody was attached is kept for the reattach
	pty.push("while-away")
	waitFor(t, "the bytes produced while detached", func() bool {
		o := s.sessions.get(id).offsets()
		return o.total >= int64(len("before")+len("while-away"))
	})

	mc2, sink2 := sessionConn("conn-2", "dev-b", "t-cli")
	resp, _ := s.handleSessionOp(ctx, mc2, proto.Request{Op: "attach_session"},
		json.RawMessage(fmt.Sprintf(`{"session":%q,"since_seq":%d}`, id, len("before"))))
	if !resp.OK || resp.Truncated || resp.SeqFrom != int64(len("before")) {
		t.Fatalf("reattach = %+v", resp)
	}
	if got, _ := sink2.decoded(wire.StreamSessionOut); got != "while-away" {
		t.Fatalf("replay after reattach = %q, want the bytes produced while away", got)
	}

	// the lease went with the connection that dropped: nobody can type until
	// someone takes it
	if r, _ := s.handleSessionOp(ctx, mc2, proto.Request{Op: "session_input"},
		json.RawMessage(`{"session":"`+id+`","data":"x"}`)); r.Error == nil || r.Error.Code != "not_writer" {
		t.Fatalf("session_input after the writer dropped = %+v, want not_writer", r)
	}
	if r, _ := s.handleSessionOp(ctx, mc2, proto.Request{Op: "session_lease"},
		json.RawMessage(`{"session":"`+id+`","take":true}`)); !r.OK {
		t.Fatalf("session_lease take after reattach: %+v", r.Error)
	}
}

func TestIdleSessionIsReaped(t *testing.T) {
	s, created := sessionTestServer(t)
	mc, _ := sessionConn("conn-1", "dev-a", "t-cli")
	ctx := context.Background()
	id := openSession(t, s, mc)
	pty := <-created
	se := s.sessions.get(id)
	base := se.nowTime()

	// a reader is attached: the session is not idle however long it sits
	if att, _ := s.handleSessionOp(ctx, mc, proto.Request{Op: "attach_session"},
		json.RawMessage(`{"session":"`+id+`","since_seq":0}`)); !att.OK {
		t.Fatalf("attach_session = %+v", att.Error)
	}
	s.sessions.reap(base.Add(sessionIdleTimeout + time.Minute))
	if s.sessions.get(id) == nil || pty.isClosed() {
		t.Fatal("a session with a reader attached was reaped")
	}

	// the reader detaches; ten minutes later the reaper closes it
	s.sessions.detachOwner("conn-1")
	s.sessions.reap(base.Add(sessionIdleTimeout - time.Second))
	if s.sessions.get(id) == nil {
		t.Fatal("the session was reaped before the idle timeout")
	}
	s.sessions.reap(base.Add(sessionIdleTimeout + time.Second))
	if s.sessions.get(id) != nil {
		t.Fatal("the idle session is still in the store after the timeout")
	}
	if !pty.isClosed() {
		t.Fatal("the reaped session kept its PTY")
	}
}

// The reaper has to be called by something: this is the ticker that makes the
// ten-minute timeout real (design #392).
func TestReaperTickerClosesIdleSessions(t *testing.T) {
	st := newSessionStore()
	st.reapInterval = 2 * time.Millisecond
	base := time.Now()
	st.now = func() time.Time { return base }

	pty := newFakePTY()
	idle := &session{id: "s-idle", host: "h1", pty: pty, outs: map[string]*sessionOut{},
		lastSeen: base.Add(-sessionIdleTimeout - time.Second)}
	st.add(idle)
	fresh := &session{id: "s-fresh", host: "h1", pty: newFakePTY(), outs: map[string]*sessionOut{}, lastSeen: base}
	st.add(fresh)

	done := make(chan struct{})
	st.startReaper(done)
	defer close(done)

	waitFor(t, "the reaper ticker to close the idle session", func() bool {
		idle.mu.Lock()
		defer idle.mu.Unlock()
		return idle.closed
	})
	if st.get("s-idle") != nil {
		t.Fatal("the reaped session is still in the store")
	}
	if !pty.isClosed() {
		t.Fatal("the reaper did not close the PTY")
	}
	if st.get("s-fresh") == nil {
		t.Fatal("the reaper closed a session that was not idle")
	}
}

// The PTY ending on its own is "exited"; a session_close or a teardown is
// "killed". The two must not collapse into one branch (#395.4).
func TestPumpReportsExitedSeparately(t *testing.T) {
	s := newTestServer(t, nil, "")
	pty := newFakePTY()
	se := newSessionForTest(s, "s-exit", pty)
	mc, sink := sessionConn("conn-2", "dev-b", "t-cli")
	se.attach(mc, 0)

	go se.pump()
	pty.push("bye")
	pty.eof()
	waitFor(t, "the session.closed frame", func() bool { return len(sink.streams(wire.StreamSessionClosed)) == 1 })
	if got := sink.streams(wire.StreamSessionClosed)[0].Reason; got != "exited" {
		t.Fatalf("reason = %q, want exited", got)
	}
	if got, _ := sink.decoded(wire.StreamSessionOut); got != "bye" {
		t.Fatalf("output before exit = %q", got)
	}
	if s.sessions.get("s-exit") != nil {
		t.Fatal("the exited session is still in the store")
	}
}

// The audit trail: no row for session_input, one each for open/lease/close
// with the session facts in Detail, and never a byte of input or output.
func TestSessionAuditSkipsInputAndCountsBytes(t *testing.T) {
	s, created := sessionTestServer(t)
	writer := pipeConn(t, "conn-1", "dev-a", "t-cli")
	reader := pipeConn(t, "conn-2", "dev-b", "t-cli")
	ctx := context.Background()

	s.serveMuxRequest(ctx, writer, "r1", proto.Request{Op: "session_open", Host: "h1"}, json.RawMessage(`{"host":"h1"}`))
	<-created
	all := s.sessions.snapshot()
	if len(all) != 1 {
		t.Fatalf("sessions = %d, want 1", len(all))
	}
	se := all[0]
	id := se.id

	s.serveMuxRequest(ctx, writer, "r2", proto.Request{Op: "attach_session", Host: "h1"},
		json.RawMessage(`{"session":"`+id+`","since_seq":0}`))
	for i := 0; i < 5; i++ {
		s.serveMuxRequest(ctx, writer, fmt.Sprintf("in-%d", i), proto.Request{Op: "session_input", Host: "h1"},
			json.RawMessage(`{"session":"`+id+`","data":"keystrokes-xyz"}`))
	}
	se.appendOut([]byte("output-bytes"))
	s.serveMuxRequest(ctx, reader, "r3", proto.Request{Op: "session_lease", Host: "h1"},
		json.RawMessage(`{"session":"`+id+`","take":true}`))
	s.serveMuxRequest(ctx, reader, "r4", proto.Request{Op: "session_close", Host: "h1"},
		json.RawMessage(`{"session":"`+id+`"}`))

	raw, err := os.ReadFile(s.audit.path)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	text := string(raw)
	for _, secret := range []string{"keystrokes-xyz", "output-bytes"} {
		if strings.Contains(text, secret) {
			t.Fatalf("session bytes reached the audit log: %q", secret)
		}
	}
	counts := map[string]int{}
	var openRow, leaseRow, closeRow auditEntry
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		var e auditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		counts[e.Op]++
		switch e.Op {
		case "session_open":
			openRow = e
		case "session_lease":
			leaseRow = e
		case "session_close":
			closeRow = e
		}
	}
	if counts["session_input"] != 0 {
		t.Fatalf("session_input wrote %d audit rows, want 0 (a keystroke stream must not fill the trail)", counts["session_input"])
	}
	for _, op := range []string{"session_open", "session_lease", "session_close"} {
		if counts[op] != 1 {
			t.Fatalf("audit rows for %s = %d, want 1 (%v)", op, counts[op], counts)
		}
	}
	if !strings.Contains(openRow.Detail, id) || !strings.Contains(openRow.Detail, "lease granted to dev-a (t-cli)") {
		t.Fatalf("session_open detail = %q", openRow.Detail)
	}
	if !strings.Contains(leaseRow.Detail, "lease transferred from dev-a (t-cli) to dev-b (t-cli)") {
		t.Fatalf("session_lease detail = %q", leaseRow.Detail)
	}
	// 5 inputs of 14 bytes each; 12 bytes of output
	if !strings.Contains(closeRow.Detail, "in 70 bytes") || !strings.Contains(closeRow.Detail, "out 12 bytes") {
		t.Fatalf("session_close detail = %q, want the byte counts", closeRow.Detail)
	}
}

// A shell that cannot be opened says why: an unknown host is unknown_host, not
// connect_failed (#395.3).
func TestSessionOpenPassesTheOpenErrorThrough(t *testing.T) {
	s := newTestServer(t, nil, "") // no SSH hosts configured
	mc, _ := sessionConn("conn-1", "dev-a", "t-cli")
	resp, _ := s.handleSessionOp(context.Background(), mc, proto.Request{Op: "session_open", Host: "nope"},
		json.RawMessage(`{"host":"nope"}`))
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("session_open on an unknown host = %+v, want code %s", resp, proto.ErrUnknownHost)
	}
	if got := resp.ExitCodeFor(); got != 1 {
		t.Fatalf("unknown_host exits %d, want 1", got)
	}
}

// offsets reports the ring bookkeeping under the lock.
type offsets struct{ base, total int64 }

func (se *session) offsets() offsets {
	se.mu.Lock()
	defer se.mu.Unlock()
	return offsets{base: se.base, total: se.total}
}

// newSessionForTest puts a session straight into the server's registry, for
// the tests that exercise the ring without going through session_open.
func newSessionForTest(s *Server, id string, pty ptySession) *session {
	se := &session{id: id, host: "h1", pty: pty, srv: s, writer: "conn-1", writerLabel: "dev-a (t-cli)",
		outs: map[string]*sessionOut{}}
	se.now = s.sessions.nowTime
	se.lastSeen = s.sessions.nowTime()
	s.sessions.add(se)
	return se
}
