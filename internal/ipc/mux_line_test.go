//go:build !js

package ipc

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// DialMuxAs declares the client program in the hello frame: the daemon
// attributes a local connection by what the client declared (client.name), so
// the GUI sends "hufu-gui" instead of being recorded as a CLI.
func TestDialMuxAsSendsClientInfo(t *testing.T) {
	ep := testEndpoint(t)
	hello := make(chan *wire.Hello, 1)
	serveLocalFakeMux(t, ep, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := wire.ClientInfo{Name: "hufu-gui", Version: "0.9.9", Platform: "windows"}
	s, err := DialMuxAs(ctx, ep, want)
	if err != nil {
		t.Fatalf("DialMuxAs: %v", err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Client != want {
			t.Fatalf("hello client = %+v, want %+v", h.Client, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the server")
	}

	// The session works as usual afterwards.
	resp, err := s.Do(ctx, proto.Request{Op: "hosts", Host: "local"})
	if err != nil || !resp.OK || resp.Action != "hosts" {
		t.Fatalf("Do after DialMuxAs = %+v err=%v", resp, err)
	}
}

// DialMux keeps the old behaviour: the hello declares no client name.
func TestDialMuxSendsNoClientName(t *testing.T) {
	ep := testEndpoint(t)
	hello := make(chan *wire.Hello, 1)
	serveLocalFakeMux(t, ep, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Client != (wire.ClientInfo{}) {
			t.Fatalf("DialMux hello client = %+v, want an empty ClientInfo", h.Client)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the server")
	}
}

// DoLine sends a hand-built line as the request itself: the session_* ops read
// session, cols, rows, data, since_seq and take from the top level of the line,
// fields proto.Request does not carry. The line is stamped with the fresh id,
// the caller's map is left alone, and the answer is the one for that id.
func TestDoLineSendsTopLevelFields(t *testing.T) {
	ep := testEndpoint(t)
	type seen struct {
		id  string
		op  string
		raw map[string]any
	}
	gotLine := make(chan seen, 1)
	serveLocalFakeMux(t, ep, localInfo(), nil, func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		var m map[string]any
		_ = json.Unmarshal(f.Raw, &m)
		gotLine <- seen{id: f.Request.ID, op: f.Request.Op, raw: m}
		mu.Lock()
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{
			ID: f.Request.ID, Resp: proto.Response{OK: true, Action: f.Request.Op}}})
		mu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	line := map[string]any{
		"op":        "session_open",
		"host":      "local",
		"session":   "s-1",
		"cols":      120,
		"rows":      40,
		"data":      "aGk=",
		"since_seq": 7,
		"take":      3,
		"id":        "bogus", // DoLine supplies the id; this one must be replaced
	}
	resp, err := s.DoLine(ctx, line)
	if err != nil {
		t.Fatalf("DoLine: %v", err)
	}
	if !resp.OK || resp.Action != "session_open" {
		t.Fatalf("DoLine response = %+v", resp)
	}

	sl := <-gotLine
	if sl.op != "session_open" || sl.id == "" {
		t.Fatalf("server saw id %q op %q", sl.id, sl.op)
	}
	if sl.raw["id"] != sl.id {
		t.Fatalf("id on the wire = %v, want %q", sl.raw["id"], sl.id)
	}
	if sl.raw["id"] == "bogus" {
		t.Fatal("the line's own id was not replaced by the generated one")
	}
	for k, want := range map[string]any{
		"session": "s-1", "cols": float64(120), "rows": float64(40),
		"data": "aGk=", "since_seq": float64(7), "take": float64(3),
	} {
		if sl.raw[k] != want {
			t.Fatalf("field %q on the wire = %v (%T), want %v", k, sl.raw[k], sl.raw[k], want)
		}
	}
	// The caller's map is untouched: same fields, its own "id" still there.
	if line["id"] != "bogus" || line["session"] != "s-1" {
		t.Fatalf("DoLine modified the caller's map: %v", line)
	}

	// A line that cannot be a request is refused before anything is sent.
	if _, err := s.DoLine(ctx, nil); err == nil {
		t.Fatal("DoLine(nil) must be refused")
	}
	if _, err := s.DoLine(ctx, map[string]any{"session": "s-1"}); err == nil {
		t.Fatal("DoLine without an op must be refused")
	}
	if _, err := s.DoLineID(ctx, "", map[string]any{"op": "hosts"}); err == nil {
		t.Fatal("DoLineID with an empty id must be refused")
	}
}

// DoLineID is the DoID counterpart: the caller picks the id, registers
// OpenStream(id) first, and the stream frames the request produces arrive on
// that channel.
func TestDoLineIDPairsWithOpenStream(t *testing.T) {
	ep := testEndpoint(t)
	serveLocalFakeMux(t, ep, localInfo(), nil, func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		id := f.Request.ID
		go func() {
			write := func(fr *wire.Frame) {
				mu.Lock()
				_ = wire.Encode(c, fr)
				mu.Unlock()
			}
			write(&wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
				Sub: id, Stream: wire.StreamSessionOut, Seq: 1, Data: json.RawMessage(`"aGk="`)}})
			write(&wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{
				ID: id, Resp: proto.Response{OK: true, Action: "session_input"}}})
		}()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	id := s.NextID()
	chunks, off := s.OpenStream(id)
	defer off()
	resp, err := s.DoLineID(ctx, id, map[string]any{"op": "session_input", "session": "s-1", "data": "aGk="})
	if err != nil {
		t.Fatalf("DoLineID: %v", err)
	}
	if !resp.OK || resp.Action != "session_input" {
		t.Fatalf("DoLineID response = %+v", resp)
	}
	select {
	case ch := <-chunks:
		if ch.Key != id || ch.Stream != wire.StreamSessionOut || ch.Seq != 1 || string(ch.Data) != `"aGk="` {
			t.Fatalf("stream chunk = %+v, want session.out seq 1 for %s", ch, id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no stream chunk arrived for the DoLineID request")
	}
}
