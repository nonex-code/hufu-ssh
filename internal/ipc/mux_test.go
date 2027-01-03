//go:build !js

package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// startFakeMux runs a minimal mux server on a local endpoint: it answers the
// hello with info and hands every other frame to handle.
func startFakeMux(t *testing.T, info *wire.ServerInfo, handle func(c net.Conn, mu *sync.Mutex, f *wire.Frame)) Endpoint {
	t.Helper()
	ep := testEndpoint(t)
	startFakeMuxOn(t, ep, info, handle)
	return ep
}

// startFakeMuxOn is startFakeMux on a caller-chosen endpoint, so a test can
// name the exact transport (unix socket or Windows named pipe) it proves.
func startFakeMuxOn(t *testing.T, ep Endpoint, info *wire.ServerInfo, handle func(c net.Conn, mu *sync.Mutex, f *wire.Frame)) {
	t.Helper()
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen on %s: %v", ep, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rd := wire.NewReader(conn)
		var mu sync.Mutex
		write := func(f *wire.Frame) {
			mu.Lock()
			_ = wire.Encode(conn, f)
			mu.Unlock()
		}
		for {
			f, err := rd.Next()
			if err != nil {
				return
			}
			switch f.Kind {
			case wire.KindHello:
				write(&wire.Frame{Kind: wire.KindHelloAck, HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: info}})
			case wire.KindRequest:
				handle(conn, &mu, f)
			}
		}
	}()
}

func baseInfo() *wire.ServerInfo {
	return &wire.ServerInfo{Proto: wire.Proto, MinProto: wire.MinProto}
}

// Several requests are in flight at once and the server answers them out of
// order: every caller gets its own answer back, matched by the request id.
func TestMuxConcurrentRequestsByID(t *testing.T) {
	ep := startFakeMux(t, baseInfo(), func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		id, host := f.Request.ID, f.Request.Host
		// Hop h0 last, h4 first, so answers cannot arrive in send order.
		delay := time.Duration(4-(host[len(host)-1]-'0')) * 5 * time.Millisecond
		go func() {
			time.Sleep(delay)
			mu.Lock()
			_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
				Response: &wire.Response{ID: id, Resp: proto.Response{OK: true, Host: host}}})
			mu.Unlock()
		}()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	const n = 5
	var wg sync.WaitGroup
	got := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			want := fmt.Sprintf("h%d", i)
			resp, err := s.Do(ctx, proto.Request{Op: proto.OpExec, Host: want})
			errs[i] = err
			got[i] = resp.Host
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		if want := fmt.Sprintf("h%d", i); got[i] != want {
			t.Fatalf("request %d got answer for %q, want %q", i, got[i], want)
		}
	}
}

// Stream frames reach the reader that opened the request id, in the order they
// arrived (an out-of-order seq stays visible), and a gap frame is not lost.
func TestMuxStreamFramesAndGap(t *testing.T) {
	ep := startFakeMux(t, baseInfo(), func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		id := f.Request.ID
		go func() {
			write := func(st *wire.Stream) {
				mu.Lock()
				_ = wire.Encode(c, &wire.Frame{Kind: wire.KindStream, Stream: st})
				mu.Unlock()
			}
			for _, seq := range []int64{1, 3, 2} {
				write(&wire.Stream{Sub: id, Stream: wire.StreamXfer, Seq: seq, Data: json.RawMessage(`"aGk="`)})
			}
			write(&wire.Stream{Sub: id, Stream: wire.StreamXfer, Seq: 9, Gap: 5})
			mu.Lock()
			_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
				Response: &wire.Response{ID: id, Resp: proto.Response{OK: true}}})
			mu.Unlock()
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
	resp, err := s.DoID(ctx, id, proto.Request{Op: proto.OpUpload})
	if err != nil || !resp.OK {
		t.Fatalf("DoID: %+v err=%v", resp, err)
	}
	var seqs []int64
	var gaps []int64
	for i := 0; i < 4; i++ {
		select {
		case ch := <-chunks:
			seqs = append(seqs, ch.Seq)
			gaps = append(gaps, ch.Gap)
			if ch.Stream != wire.StreamXfer {
				t.Fatalf("stream = %q", ch.Stream)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d stream chunks arrived", i)
		}
	}
	if fmt.Sprint(seqs) != "[1 3 2 9]" {
		t.Fatalf("seqs = %v, want arrival order [1 3 2 9]", seqs)
	}
	if gaps[3] != 5 {
		t.Fatalf("gap frame lost: gaps = %v", gaps)
	}
}

// Subscribe sends the subscribe request (topics + since), delivers events by
// sub id, and Close sends unsubscribe and closes the channel.
func TestMuxSubscribeEventsAndClose(t *testing.T) {
	var sawSubscribe atomic.Value
	var sawUnsubscribe atomic.Value
	info := baseInfo()
	info.Epoch = map[string]string{"audit": "e1", "alerts": "e2"}
	ep := startFakeMux(t, info, func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		switch f.Request.Op {
		case "subscribe":
			var body struct {
				Topics []string         `json:"topics"`
				Since  map[string]int64 `json:"since"`
			}
			if err := json.Unmarshal(f.Raw, &body); err != nil {
				t.Errorf("subscribe body: %v", err)
				return
			}
			// The wire form must be a number, not a quoted string: the server
			// decodes since into int64 (ops-action #369).
			if !strings.Contains(string(f.Raw), `"since":{"audit":5}`) {
				t.Errorf("since was not sent as a number: %s", f.Raw)
			}
			sawSubscribe.Store(fmt.Sprintf("%v|%v", body.Topics, body.Since["audit"]))
			id := f.Request.ID
			mu.Lock()
			_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
				Response: &wire.Response{ID: id, Resp: proto.Response{OK: true}}})
			mu.Unlock()
			go func() {
				time.Sleep(10 * time.Millisecond)
				mu.Lock()
				_ = wire.Encode(c, &wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{
					Sub: id, Topic: "audit", Event: json.RawMessage(`{"seq":"6","entry":{"op":"exec"}}`)}})
				mu.Unlock()
			}()
		case "unsubscribe":
			sawUnsubscribe.Store(string(f.Raw))
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	sub, err := s.Subscribe(ctx, []string{"audit", "alerts"}, map[string]int64{"audit": 5})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if got := sawSubscribe.Load(); got == nil || got != "[audit alerts]|5" {
		t.Fatalf("subscribe request = %v, want [audit alerts]|5", got)
	}
	select {
	case ev := <-sub.Events:
		if ev.Topic != "audit" || ev.Sub != sub.Sub || ev.Err != nil {
			t.Fatalf("event = %+v", ev)
		}
		if !strings.Contains(string(ev.Payload), `"seq":"6"`) {
			t.Fatalf("payload = %s", ev.Payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event arrived")
	}

	if err := sub.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case _, ok := <-sub.Events:
		if ok {
			t.Fatal("the events channel must be closed after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("events channel stayed open after Close")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && sawUnsubscribe.Load() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := sawUnsubscribe.Load().(string)
	if !strings.Contains(got, `"op":"unsubscribe"`) || !strings.Contains(got, sub.Sub) {
		t.Fatalf("unsubscribe request = %q", got)
	}
}

// An event whose epoch differs from the one the hello carried means the
// sequence numbers are meaningless: the subscription reports ErrEpochChanged
// and closes rather than pretending the stream is continuous.
func TestMuxEpochChangeSurfacesError(t *testing.T) {
	info := baseInfo()
	info.Epoch = map[string]string{"audit": "e1"}
	ep := startFakeMux(t, info, func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		id := f.Request.ID
		mu.Lock()
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
			Response: &wire.Response{ID: id, Resp: proto.Response{OK: true}}})
		mu.Unlock()
		go func() {
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			_ = wire.Encode(c, &wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{
				Sub: id, Topic: "audit", Event: json.RawMessage(`{"epoch":"e2","seq":"1"}`)}})
			mu.Unlock()
		}()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()
	sub, err := s.Subscribe(ctx, []string{"audit"}, nil)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	select {
	case ev := <-sub.Events:
		if !errors.Is(ev.Err, ErrEpochChanged) {
			t.Fatalf("event err = %v, want ErrEpochChanged", ev.Err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event arrived")
	}
	select {
	case _, ok := <-sub.Events:
		if ok {
			t.Fatal("subscription must close after ErrEpochChanged")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription stayed open after the epoch change")
	}
}
