//go:build !js

package ipc

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// localInfo is the ServerInfo a local IPC mux server answers hello with: the
// connection is the machine's own user, the local device.
func localInfo() *wire.ServerInfo {
	info := baseInfo()
	info.Device = wire.DeviceIdentity{ID: "local", Kind: wire.DeviceLocal}
	return info
}

// serveLocalFakeMux runs a minimal mux server on one local endpoint (the unix
// socket on Unix, the named pipe on Windows): it records the hello frame,
// answers it with info, and hands every request to handle. It is the server
// side of the mux path without the daemon.
func serveLocalFakeMux(t *testing.T, ep Endpoint, info *wire.ServerInfo, helloOut chan<- *wire.Hello, handle func(c net.Conn, mu *sync.Mutex, f *wire.Frame)) {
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
		serveMuxConn(conn, info, helloOut, handle)
	}()
}

// serveMuxConn runs the minimal mux server on one accepted connection until
// the peer closes it: hello is answered with info, every request is handed to
// handle.
func serveMuxConn(conn net.Conn, info *wire.ServerInfo, helloOut chan<- *wire.Hello, handle func(c net.Conn, mu *sync.Mutex, f *wire.Frame)) {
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
			if helloOut != nil && f.Hello != nil {
				select {
				case helloOut <- f.Hello:
				default:
				}
			}
			write(&wire.Frame{Kind: wire.KindHelloAck, HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: info}})
		case wire.KindRequest:
			if handle != nil && f.Request != nil {
				handle(conn, &mu, f)
			}
		}
	}
}

// echoHandler answers every request with the op and host it carried.
func echoHandler(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
	resp := proto.Response{OK: true, Action: f.Request.Op, Host: f.Request.Host}
	mu.Lock()
	_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{ID: f.Request.ID, Resp: resp}})
	mu.Unlock()
}

// A local IPC endpoint carries the whole mux path: DialMux sends the hello
// frame, reads the answer, and then request/response frames with ids flow over
// the same connection. The endpoint is the platform's own local transport
// (unix socket on Unix, named pipe on Windows).
func TestDialMuxLocalEndpointHelloAndRequest(t *testing.T) {
	ep := testEndpoint(t)
	hello := make(chan *wire.Hello, 1)
	serveLocalFakeMux(t, ep, localInfo(), hello, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux on local endpoint %s: %v", ep, err)
	}
	defer s.Close()

	select {
	case h := <-hello:
		if h.Op != wire.OpHello || h.Proto != wire.Proto {
			t.Fatalf("hello frame = %+v, want op %q proto %d", h, wire.OpHello, wire.Proto)
		}
		if len(h.ProtoCaps) == 0 {
			t.Fatal("hello must advertise this build's proto_caps")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no hello frame reached the server")
	}
	if s.Info.Proto != wire.Proto || s.Info.Device.Kind != wire.DeviceLocal {
		t.Fatalf("server info from the hello answer = %+v", s.Info)
	}

	// Several requests in sequence: each answer comes back under its own id.
	for _, want := range []string{"hosts", proto.OpExec} {
		resp, err := s.Do(ctx, proto.Request{Op: want, Host: "local"})
		if err != nil {
			t.Fatalf("Do(%s): %v", want, err)
		}
		if !resp.OK || resp.Action != want || resp.Host != "local" {
			t.Fatalf("Do(%s) = %+v, want OK with action %q", want, resp, want)
		}
	}
}

// With nothing listening on the local endpoint, DialMux reports ErrNoDaemon —
// the sentinel a caller starts the agent on — instead of a bare platform dial
// error (which would read as an unexplained failure to the GUI).
func TestDialMuxLocalEndpointNoDaemon(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := DialMux(ctx, ep); err == nil {
		t.Fatal("DialMux must fail with nothing listening")
	} else if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("DialMux error must wrap ErrNoDaemon, got %v", err)
	}
	if _, err := DialTransport(ctx, ep); err == nil {
		t.Fatal("DialTransport must fail with nothing listening")
	} else if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("DialTransport error must wrap ErrNoDaemon, got %v", err)
	}
}

// DialTransport is the raw connection under DialMux, and what internal/webgate
// forwards a browser's mux frames over: the dial itself sends no hello, so the
// caller writes the first frame and speaks the mux protocol itself.
func TestDialTransportCarriesMuxFrames(t *testing.T) {
	ep := testEndpoint(t)
	serveLocalFakeMux(t, ep, localInfo(), nil, echoHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := DialTransport(ctx, ep)
	if err != nil {
		t.Fatalf("DialTransport on %s: %v", ep, err)
	}
	defer conn.Close()

	if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindHello, Hello: &wire.Hello{Op: wire.OpHello, Proto: wire.Proto}}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	rd := wire.NewReader(conn)
	f, err := rd.Next()
	if err != nil {
		t.Fatalf("read hello answer: %v", err)
	}
	if f.Kind != wire.KindHelloAck || f.HelloAck == nil || !f.HelloAck.OK {
		t.Fatalf("hello answer = %+v, want a successful hello_ack", f)
	}

	if err := wire.Encode(conn, &wire.Frame{Kind: wire.KindRequest,
		Request: &wire.Request{ID: "w1", Request: proto.Request{Op: "hosts", Host: "local"}}}); err != nil {
		t.Fatalf("write request: %v", err)
	}
	rf, err := rd.Next()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if rf.Kind != wire.KindResponse || rf.Response == nil || rf.Response.ID != "w1" || !rf.Response.Resp.OK {
		t.Fatalf("response = %+v, want OK under id w1", rf)
	}
}
