//go:build !js

package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func testEndpoint(t *testing.T) Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		return FromAddr(fmt.Sprintf(`\\.\pipe\hufu-ssh-ipctest-%d-%s`, os.Getpid(), hex.EncodeToString(b[:])))
	}
	return FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// serveOne accepts one connection, answers a single request and returns.
func serveOne(ln net.Listener, reply proto.Response) {
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req proto.Request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			return
		}
		reply.Action = req.Op
		_ = json.NewEncoder(conn).Encode(reply)
	}()
}

// The window takes the endpoint over from an on-demand agent: for a moment no
// listener exists at all, and a dial gets "the system cannot find the file
// specified". A request that lands in that gap must wait for the new listener
// instead of telling the user the daemon is not running.
func TestRoundTripWaitsOutAnEndpointGap(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Nothing listens at first; the endpoint appears 80ms later.
	go func() {
		time.Sleep(80 * time.Millisecond)
		ln, err := ep.Listen()
		if err != nil {
			t.Errorf("listen: %v", err)
			return
		}
		t.Cleanup(func() { _ = ln.Close() })
		serveOne(ln, proto.Response{OK: true})
	}()

	resp, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("RoundTrip must wait out the gap, got %v", err)
	}
	if !resp.OK || resp.Action != proto.OpHosts {
		t.Fatalf("resp = %+v", resp)
	}
}

// The wait is bounded: with nothing listening the call fails with ErrNoDaemon
// and the original dial error, not an endless loop.
func TestRoundTripFailsBoundedWhenNoDaemonComes(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected an error with no daemon")
	}
	if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("error must still wrap ErrNoDaemon: %v", err)
	}
	if elapsed < dialWait/2 || elapsed > 3*time.Second {
		t.Fatalf("waited %s, want roughly %s", elapsed, dialWait)
	}
}

// A daemon that answers is reached on the first attempt: nothing is retried
// and the response is the daemon's.
func TestRoundTripAnswersImmediately(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	serveOne(ln, proto.Response{OK: true, Hosts: []proto.HostInfo{{Alias: "prod"}}})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if !resp.OK || len(resp.Hosts) != 1 {
		t.Fatalf("resp = %+v", resp)
	}
}

// A cancelled context is not waited on: the caller's deadline wins.
func TestRoundTripHonoursTheCallerDeadline(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	if err == nil {
		t.Fatal("expected an error")
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("RoundTrip overshot the caller's deadline by %s", d)
	}
}

// The request must reach the daemon exactly once even when the first dial
// failed: only the connection is retried.
func TestRoundTripSendsTheRequestOnce(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var served int
	done := make(chan struct{})
	go func() {
		time.Sleep(60 * time.Millisecond)
		ln, err := ep.Listen()
		if err != nil {
			t.Errorf("listen: %v", err)
			return
		}
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Errorf("deadline: %v", err)
		}
		var req proto.Request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		served++
		// Drain: a second copy of the request would show up here.
		_, more, _ := readAll(conn, 50*time.Millisecond)
		if more {
			t.Errorf("the request was sent twice")
		}
		_ = json.NewEncoder(conn).Encode(proto.Response{OK: true, Action: req.Op})
		conn.Close()
		close(done)
	}()

	resp, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if !resp.OK {
		t.Fatalf("resp = %+v", resp)
	}
	<-done
	if served != 1 {
		t.Fatalf("served %d requests, want 1", served)
	}
}

func readAll(conn net.Conn, wait time.Duration) ([]byte, bool, error) {
	if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		return nil, false, err
	}
	b, err := io.ReadAll(conn)
	return b, len(b) > 0, err
}
