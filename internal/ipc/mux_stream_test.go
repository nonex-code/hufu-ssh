//go:build !js

package ipc

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// A stream whose reader has fallen behind must not stall the connection: the
// chunks that do not fit are dropped and counted, a later chunk delivered to
// the reader carries the count in Gap, and requests on the same session still
// get their answers.
func TestMuxSlowStreamReaderDoesNotBlockOthers(t *testing.T) {
	const burst = 400
	ep := startFakeMux(t, baseInfo(), func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		if f.Request.Op == proto.OpUpload {
			id := f.Request.ID
			go func() {
				for i := 1; i <= burst; i++ {
					mu.Lock()
					_ = wire.Encode(c, &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
						Sub: id, Stream: wire.StreamXfer, Seq: int64(i)}})
					mu.Unlock()
				}
				mu.Lock()
				_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
					Response: &wire.Response{ID: id, Resp: proto.Response{OK: true}}})
				mu.Unlock()
			}()
			return
		}
		mu.Lock()
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
			Response: &wire.Response{ID: f.Request.ID, Resp: proto.Response{OK: true, Host: f.Request.Host}}})
		mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	id := s.NextID()
	chunks, off := s.OpenStream(id)
	defer off()

	// A deliberately slow reader: one chunk per millisecond, so the burst
	// outruns it and some chunks are dropped.
	var got, gapSeen atomic.Int64
	stop := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case ch, ok := <-chunks:
				if !ok {
					return
				}
				got.Add(1)
				if ch.Gap > 0 {
					gapSeen.Store(ch.Gap)
				}
				time.Sleep(time.Millisecond)
			case <-stop:
				return
			}
		}
	}()

	if resp, err := s.DoID(ctx, id, proto.Request{Op: proto.OpUpload}); err != nil || !resp.OK {
		close(stop)
		<-readerDone
		t.Fatalf("DoID with a slow stream reader: %+v err=%v", resp, err)
	}
	// Another request on the same session is answered while the stream is
	// still being drained.
	resp, err := s.Do(ctx, proto.Request{Op: proto.OpHosts, Host: "x"})
	if err != nil || !resp.OK || resp.Host != "x" {
		close(stop)
		<-readerDone
		t.Fatalf("follow-up request: %+v err=%v", resp, err)
	}

	// Let the reader drain what is left (the response above already proves the
	// connection was not stalled).
	for { // drain until the reader stops seeing new chunks
		before := got.Load()
		time.Sleep(50 * time.Millisecond)
		if got.Load() == before {
			break
		}
	}
	close(stop)
	<-readerDone

	if got.Load() == 0 || got.Load() >= burst {
		t.Fatalf("received %d of %d chunks, want some dropped", got.Load(), burst)
	}
	if gapSeen.Load() == 0 {
		t.Fatalf("no delivered chunk carried the drop count (received %d of %d)", got.Load(), burst)
	}
}
