//go:build unix

package ipc

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// A unix domain socket carries the mux path end to end: DialMux hello, then a
// request/response with ids. The endpoint names the socket explicitly
// (network "unix"), so the proof does not depend on the platform default
// endpoint.
func TestDialMuxOverUnixSocket(t *testing.T) {
	ep := Endpoint{Network: "unix", Addr: filepath.Join(t.TempDir(), "agent.sock")}
	hello := make(chan *wire.Hello, 1)
	serveLocalFakeMux(t, ep, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux over unix socket %s: %v", ep, err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Op != wire.OpHello || h.Proto != wire.Proto {
			t.Fatalf("hello frame = %+v, want op %q proto %d", h, wire.OpHello, wire.Proto)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the unix socket server")
	}
	resp, err := s.Do(ctx, proto.Request{Op: "hosts", Host: "local"})
	if err != nil {
		t.Fatalf("Do over unix socket: %v", err)
	}
	if !resp.OK || resp.Action != "hosts" {
		t.Fatalf("response over unix socket = %+v", resp)
	}
}
