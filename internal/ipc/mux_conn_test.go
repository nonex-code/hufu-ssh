//go:build !js

package ipc

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// DialMuxConn turns a connection the caller already holds into a session: the
// same hello (with the client info) and reader as DialMuxAs, on any net.Conn.
// Here the connection is one end of a net.Pipe — no endpoint, no listener —
// which is what the browser's WebSocket (GOOS=js) hands over.
func TestDialMuxConnOverNetPipe(t *testing.T) {
	client, server := net.Pipe()
	hello := make(chan *wire.Hello, 1)
	go serveMuxConn(server, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := wire.ClientInfo{Name: "hufu-gui", Version: "1.2.3"}
	s, err := DialMuxConn(ctx, client, want)
	if err != nil {
		t.Fatalf("DialMuxConn: %v", err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Client != want {
			t.Fatalf("hello client = %+v, want %+v", h.Client, want)
		}
		if h.Op != wire.OpHello || h.Proto != wire.Proto {
			t.Fatalf("hello = %+v", h)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the server")
	}
	if s.Info.Proto != wire.Proto || s.Info.Device.Kind != wire.DeviceLocal {
		t.Fatalf("session server info = %+v", s.Info)
	}
	resp, err := s.Do(ctx, proto.Request{Op: "hosts", Host: "local"})
	if err != nil || !resp.OK || resp.Action != "hosts" {
		t.Fatalf("Do after DialMuxConn = %+v err=%v", resp, err)
	}
}

// closeTrackingConn records whether Close was called on it.
type closeTrackingConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *closeTrackingConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// A refused hello is an error and the connection is closed, as DialMuxAs has
// always done: the caller is not left holding a half-open connection.
func TestDialMuxConnClosesConnOnRefusedHello(t *testing.T) {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		rd := wire.NewReader(server)
		f, err := rd.Next()
		if err != nil || f.Kind != wire.KindHello {
			return
		}
		_ = wire.Encode(server, &wire.Frame{Kind: wire.KindHelloAck, HelloAck: &wire.HelloAck{
			Op: wire.OpHello, OK: false,
			Error: &proto.Error{Code: proto.ErrAuth, Message: "device revoked"}}})
	}()
	tc := &closeTrackingConn{Conn: client}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := DialMuxConn(ctx, tc, wire.ClientInfo{Name: "hufu-gui"}); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("DialMuxConn error = %v, want ErrAuthFailed", err)
	}
	if !tc.closed.Load() {
		t.Fatal("DialMuxConn left the connection open after a refused hello")
	}
	if _, err := DialMuxConn(ctx, nil, wire.ClientInfo{}); err == nil {
		t.Fatal("DialMuxConn(nil) must be refused")
	}
}
