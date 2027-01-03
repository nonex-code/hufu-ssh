//go:build windows

package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// A Windows named pipe carries the mux path end to end: DialMux hello, then a
// request/response with ids. The endpoint names the pipe explicitly (network
// "pipe"), so the proof does not depend on the platform default endpoint.
func TestDialMuxOverNamedPipe(t *testing.T) {
	var b [6]byte
	_, _ = rand.Read(b[:])
	ep := Endpoint{
		Network: "pipe",
		Addr:    fmt.Sprintf(`\\.\pipe\hufu-ssh-muxpipe-%d-%s`, os.Getpid(), hex.EncodeToString(b[:])),
	}
	hello := make(chan *wire.Hello, 1)
	serveLocalFakeMux(t, ep, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux over named pipe %s: %v", ep, err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Op != wire.OpHello || h.Proto != wire.Proto {
			t.Fatalf("hello frame = %+v, want op %q proto %d", h, wire.OpHello, wire.Proto)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the named pipe server")
	}
	resp, err := s.Do(ctx, proto.Request{Op: "hosts", Host: "local"})
	if err != nil {
		t.Fatalf("Do over named pipe: %v", err)
	}
	if !resp.OK || resp.Action != "hosts" {
		t.Fatalf("response over named pipe = %+v", resp)
	}
}
