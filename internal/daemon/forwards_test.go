package daemon

// Tests for the server-held port forwards: the three ops, the forwards topic,
// the capability gate, idempotent stop, a disconnect that does not stop a
// tunnel, and the shutdown that does.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// forwardFake stands in for StartForward: it records what was asked for and
// hands back a Forward that owns no socket (Close is still safe on it).
type forwardFake struct {
	mu     sync.Mutex
	opened []*Forward
	asks   []string
	err    error
}

func (f *forwardFake) open(ctx context.Context, host, kind, listen, target string) (*Forward, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, host+" "+kind+" "+listen+" "+target)
	if f.err != nil {
		return nil, f.err
	}
	fw := &Forward{host: host, kind: kind, listen: listen, target: target}
	f.opened = append(f.opened, fw)
	return fw, nil
}

func (f *forwardFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opened)
}

// isClosed reports whether the tunnel's Close has run.
func (f *Forward) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// forwardTestServer is a daemon whose tunnels are the fake, with the forwards
// topic collected by the returned sink.
func forwardTestServer(t *testing.T) (*Server, *forwardFake, *frameSink) {
	t.Helper()
	// An unlocked vault: the mux path refuses every op but unlock and
	// server_info while it is locked, and the gate test drives that path.
	s := newTestServer(t, nil, "correct-horse")
	fake := &forwardFake{}
	s.forwardOpen = fake.open
	sink := &frameSink{}
	s.bus.subscribe("sub-fw", "conn-9", []string{wire.TopicForwards}, nil, sink.sink())
	return s, fake, sink
}

// forwardConn is one mux connection as the forward ops see it.
func forwardConn(id string, caps ...string) *muxConn {
	if len(caps) == 0 {
		caps = []string{"forward"}
	}
	return &muxConn{id: id, dev: wire.DeviceIdentity{ID: "dev-" + id, Name: id, Kind: wire.DeviceCLI, Caps: caps}}
}

func forwardRaw(t *testing.T, args map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// startForwardOp runs forward_start through the op handler.
func startForwardOp(t *testing.T, s *Server, mc *muxConn, args map[string]any) proto.Response {
	t.Helper()
	return s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_start", Host: "h1"}, forwardRaw(t, args))
}

func forwardEvents(sink *frameSink, typ string) []map[string]any {
	var out []map[string]any
	for _, ev := range sink.events(wire.TopicForwards) {
		if ev["type"] == typ {
			out = append(out, ev)
		}
	}
	return out
}

func TestForwardStartListStopWithEvents(t *testing.T) {
	s, fake, sink := forwardTestServer(t)
	mc := forwardConn("conn-1")

	start := startForwardOp(t, s, mc, map[string]any{
		"host": "h1", "kind": "local", "listen": "127.0.0.1:8080", "target": "db:5432",
	})
	if !start.OK || start.ForwardID == "" {
		t.Fatalf("forward_start = %+v", start)
	}
	if len(start.Forwards) != 1 || start.Forwards[0].State != forwardStarted {
		t.Fatalf("forward_start must answer the forward: %+v", start.Forwards)
	}
	id := start.ForwardID
	if fake.count() != 1 {
		t.Fatalf("tunnels opened = %d, want 1", fake.count())
	}

	list := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_list"}, nil)
	if !list.OK || len(list.Forwards) != 1 || list.Forwards[0].ID != id {
		t.Fatalf("forward_list = %+v", list)
	}
	if got := list.Forwards[0]; got.Host != "h1" || got.Kind != "local" ||
		got.Listen != "127.0.0.1:8080" || got.Target != "db:5432" || got.Started.IsZero() {
		t.Fatalf("listed forward = %+v", got)
	}

	started := forwardEvents(sink, "forward.started")
	if len(started) != 1 {
		t.Fatalf("forward.started events = %d, want 1", len(started))
	}
	ev := started[0]
	if ev["forward_id"] != id || ev["host"] != "h1" || ev["kind"] != "local" ||
		ev["listen"] != "127.0.0.1:8080" || ev["target"] != "db:5432" {
		t.Fatalf("forward.started payload = %v", ev)
	}
	if ev["seq"] == nil || ev["epoch"] == nil {
		t.Fatalf("the bus did not add seq/epoch: %v", ev)
	}

	// stop closes the tunnel, drops it from the list and announces it
	stop := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_stop"},
		forwardRaw(t, map[string]any{"id": id}))
	if !stop.OK || stop.ForwardID != id || len(stop.Forwards) != 1 || stop.Forwards[0].State != forwardStopped {
		t.Fatalf("forward_stop = %+v", stop)
	}
	if !fake.opened[0].isClosed() {
		t.Fatal("forward_stop did not close the tunnel")
	}
	if list := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_list"}, nil); len(list.Forwards) != 0 {
		t.Fatalf("the stopped forward is still listed: %+v", list.Forwards)
	}
	stopped := forwardEvents(sink, "forward.stopped")
	if len(stopped) != 1 || stopped[0]["forward_id"] != id {
		t.Fatalf("forward.stopped events = %v", stopped)
	}
}

// A start that fails says why and is announced as forward.error.
func TestForwardStartErrorIsAnnounced(t *testing.T) {
	s, fake, sink := forwardTestServer(t)
	fake.err = errf(proto.ErrUnknownHost, "no host %q in the configuration", "nope")
	resp := startForwardOp(t, s, forwardConn("conn-1"), map[string]any{
		"host": "nope", "kind": "local", "listen": "127.0.0.1:8080", "target": "db:5432",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("forward_start on an unknown host = %+v, want code %s", resp, proto.ErrUnknownHost)
	}
	errs := forwardEvents(sink, "forward.error")
	if len(errs) != 1 || errs[0]["host"] != "nope" || !strings.Contains(errs[0]["error"].(string), "no host") {
		t.Fatalf("forward.error events = %v", errs)
	}
	if list := s.handleForwardOp(context.Background(), forwardConn("conn-1"), proto.Request{Op: "forward_list"}, nil); len(list.Forwards) != 0 {
		t.Fatalf("a failed start left an entry: %+v", list.Forwards)
	}

	// A start without the two required fields is a usage error.
	if r := startForwardOp(t, s, forwardConn("conn-1"), map[string]any{"host": "h1"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("forward_start without listen = %+v", r)
	}
}

// Starting or stopping a tunnel needs the forward capability and a human
// device; listing only needs the capability.
func TestForwardOpsAreGated(t *testing.T) {
	s, _, _ := forwardTestServer(t)
	ctx := context.Background()
	args := json.RawMessage(`{"args":{"host":"h1","kind":"local","listen":"127.0.0.1:8080","target":"db:5432"}}`)

	reader := &muxConn{id: "conn-r", dev: wire.DeviceIdentity{ID: "d-r", Kind: wire.DeviceCLI, Caps: []string{"read"}}}
	if resp, _ := s.muxDispatch(ctx, reader, "r1", proto.Request{Op: "forward_start"}, args); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("forward_start without the forward cap = %+v, want blocked", resp)
	}
	if resp, _ := s.muxDispatch(ctx, reader, "r2", proto.Request{Op: "forward_list"}, nil); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("forward_list without the forward cap = %+v, want blocked", resp)
	}

	machine := &muxConn{id: "conn-m", dev: wire.DeviceIdentity{ID: "d-m", Kind: wire.DeviceMCP, Caps: []string{"forward", "read"}}}
	if resp, _ := s.muxDispatch(ctx, machine, "r3", proto.Request{Op: "forward_start"}, args); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("a machine device may not start a tunnel: %+v", resp)
	}

	human := forwardConn("conn-h")
	if resp, _ := s.muxDispatch(ctx, human, "r4", proto.Request{Op: "forward_start", Host: "h1"}, args); resp.Error != nil || !resp.OK {
		t.Fatalf("a human device with the forward cap must be allowed: %+v", resp)
	}
	if resp, _ := s.muxDispatch(ctx, human, "r5", proto.Request{Op: "forward_list"}, nil); resp.Error != nil || len(resp.Forwards) != 1 {
		t.Fatalf("forward_list for a reader with the cap = %+v", resp)
	}
}

// Stopping is idempotent: an unknown id (or a second stop) succeeds.
func TestForwardStopIsIdempotent(t *testing.T) {
	s, _, _ := forwardTestServer(t)
	mc := forwardConn("conn-1")
	unknown := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_stop"},
		forwardRaw(t, map[string]any{"id": "fw-unknown"}))
	if !unknown.OK || unknown.Error != nil {
		t.Fatalf("forward_stop of an unknown id = %+v, want ok", unknown)
	}

	start := startForwardOp(t, s, mc, map[string]any{"host": "h1", "kind": "dynamic", "listen": "127.0.0.1:1080"})
	first := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_stop"},
		forwardRaw(t, map[string]any{"forward_id": start.ForwardID}))
	second := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_stop"},
		forwardRaw(t, map[string]any{"id": start.ForwardID}))
	if !first.OK || !second.OK || second.Error != nil {
		t.Fatalf("stop twice: first=%+v second=%+v", first, second)
	}
	if r := s.handleForwardOp(context.Background(), mc, proto.Request{Op: "forward_stop"}, forwardRaw(t, map[string]any{})); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("forward_stop without an id = %+v", r)
	}
}

// A tunnel outlives the connection that opened it: dropping the connection
// (the per-connection cleanup the mux path runs) leaves the forward up, and
// another connection still sees it.
func TestForwardOutlivesItsConnection(t *testing.T) {
	s, fake, _ := forwardTestServer(t)
	ctx := context.Background()
	start := startForwardOp(t, s, forwardConn("conn-1"), map[string]any{
		"host": "h1", "kind": "local", "listen": "127.0.0.1:8080", "target": "db:5432",
	})
	if !start.OK {
		t.Fatalf("forward_start = %+v", start)
	}

	// What serveMux runs when a connection ends: drop its subscriptions and
	// detach its sessions. A forward is the server's, so it stays.
	s.bus.dropOwner("conn-1")
	s.sessions.detachOwner("conn-1")

	if fake.opened[0].isClosed() {
		t.Fatal("a disconnect closed the tunnel")
	}
	list := s.handleForwardOp(ctx, forwardConn("conn-2"), proto.Request{Op: "forward_list"}, nil)
	if len(list.Forwards) != 1 || list.Forwards[0].ID != start.ForwardID {
		t.Fatalf("forward_list after the disconnect = %+v", list.Forwards)
	}
	// and the other connection can stop it
	stop := s.handleForwardOp(ctx, forwardConn("conn-2"), proto.Request{Op: "forward_stop"},
		forwardRaw(t, map[string]any{"id": start.ForwardID}))
	if !stop.OK || !fake.opened[0].isClosed() {
		t.Fatalf("forward_stop from another connection = %+v", stop)
	}
}

// Shutting the server down closes every tunnel.
func TestShutdownClosesForwards(t *testing.T) {
	s, fake, sink := forwardTestServer(t)
	mc := forwardConn("conn-1")
	a := startForwardOp(t, s, mc, map[string]any{"host": "h1", "kind": "local", "listen": "127.0.0.1:8080", "target": "db:5432"})
	b := startForwardOp(t, s, mc, map[string]any{"host": "h2", "kind": "dynamic", "listen": "127.0.0.1:1080"})
	if !a.OK || !b.OK || fake.count() != 2 {
		t.Fatalf("forward_start a=%+v b=%+v", a, b)
	}

	s.Shutdown()
	for i, fw := range fake.opened {
		if !fw.isClosed() {
			t.Fatalf("tunnel %d was not closed by Shutdown", i)
		}
	}
	if len(s.forwards.list()) != 0 {
		t.Fatalf("forwards left after Shutdown: %+v", s.forwards.list())
	}
	stopped := forwardEvents(sink, "forward.stopped")
	waitFor(t, "two forward.stopped events", func() bool { return len(forwardEvents(sink, "forward.stopped")) == 2 })
	if len(stopped) > 2 {
		t.Fatalf("forward.stopped events = %d", len(stopped))
	}
}
