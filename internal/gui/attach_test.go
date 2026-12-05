package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// testEndpointSeq keeps names unique within one process; the random suffix
// keeps them unique across runs, because a named pipe from a previous test
// binary can linger on Windows and make its name unavailable briefly.
var testEndpointSeq atomic.Uint64

func testEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		name := fmt.Sprintf("hufu-ssh-guitest-%d-%d-%s",
			os.Getpid(), testEndpointSeq.Add(1), hex.EncodeToString(b[:]))
		return ipc.FromAddr(`\\.\pipe\` + name)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// listenTestEndpoint creates a fresh endpoint and listens. Named pipe creation
// can fail transiently on Windows when a previous name is still being torn
// down, so a bounded retry with a new name keeps the suite stable.
func listenTestEndpoint(t *testing.T) (ipc.Endpoint, net.Listener) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ep := testEndpoint(t)
		ln, err := ep.Listen()
		if err == nil {
			t.Cleanup(func() { _ = ln.Close() })
			return ep, ln
		}
		lastErr = err
		if runtime.GOOS != "windows" {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	t.Fatalf("listen: %v", lastErr)
	return ipc.Endpoint{}, nil
}

// fakeFrontEndServer accepts one attach, pushes an approval and records the
// decision the app sends back.
func fakeFrontEndServer(t *testing.T, decisions chan<- proto.Decision) ipc.Endpoint {
	t.Helper()
	ep, ln := listenTestEndpoint(t)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		dec := json.NewDecoder(conn)
		var req proto.Request
		if err := dec.Decode(&req); err != nil || req.Op != proto.OpAttach {
			return
		}
		enc := json.NewEncoder(conn)
		_ = enc.Encode(proto.Response{OK: true, Action: proto.OpAttach})
		_ = enc.Encode(proto.Event{
			Type: proto.EventApprovalRequest,
			Approval: &proto.Approval{
				ID: "ap-9", Op: proto.OpExec, Host: "prod",
				Command: "systemctl restart nginx", TimeoutS: 120,
			},
		})
		var d proto.Decision
		if err := dec.Decode(&d); err == nil {
			decisions <- d
		}
	}()
	return ep
}

func TestAttachReceivesAndAnswersApprovals(t *testing.T) {
	decisions := make(chan proto.Decision, 1)
	ep := fakeFrontEndServer(t, decisions)

	a := readyApp(demoHosts...)
	a.opts.Endpoint = ep

	conn := a.attach(context.Background())
	if conn == nil {
		t.Fatal("attach returned no connection")
	}
	a.decider = a.sendOn(conn)
	t.Cleanup(func() { _ = conn.Close() })

	// The event arrives on the reader goroutine.
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.mu.Lock()
		n := len(a.pending)
		a.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval never showed up")
		}
		time.Sleep(10 * time.Millisecond)
	}

	a.mu.Lock()
	ap := a.pending[0]
	a.mu.Unlock()
	if ap.ID != "ap-9" || ap.Host != "prod" {
		t.Fatalf("pending = %+v", ap)
	}

	a.decide(ap.ID, true)

	select {
	case d := <-decisions:
		if d.ID != "ap-9" || !d.Allow || d.Op != proto.OpDecide {
			t.Fatalf("decision = %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the decision never reached the daemon")
	}

	a.mu.Lock()
	left := len(a.pending)
	a.mu.Unlock()
	if left != 0 {
		t.Fatalf("pending = %d", left)
	}
}

func TestAttachFailsWithoutDaemon(t *testing.T) {
	a := readyApp(demoHosts...)
	a.opts.Endpoint = testEndpoint(t) // nothing listening
	if conn := a.attach(context.Background()); conn != nil {
		conn.Close()
		t.Fatal("expected no connection")
	}
}

func TestAuditLoopIgnoresMissingFile(t *testing.T) {
	a := readyApp(demoHosts...)
	a.auditPath = filepath.Join(t.TempDir(), "nope.log")
	if got := readAudit(a.auditPath, 10); got != nil {
		t.Fatalf("got %+v", got)
	}
	_ = os.Remove(a.auditPath)
}

// recordOneRequest serves exactly one IPC request and returns the endpoint and
// a channel with what the window sent. It keeps the connection open when the
// caller needs to answer on it afterwards.
func recordOneRequest(t *testing.T, keepOpen bool) (ipc.Endpoint, <-chan proto.Request, <-chan net.Conn) {
	t.Helper()
	ep, ln := listenTestEndpoint(t)
	reqs := make(chan proto.Request, 1)
	conns := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		var req proto.Request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			_ = conn.Close()
			return
		}
		reqs <- req
		_ = json.NewEncoder(conn).Encode(proto.Response{OK: true, Action: req.Op})
		if keepOpen {
			conns <- conn
			return
		}
		_ = conn.Close()
	}()
	return ep, reqs, conns
}

func waitRequest(t *testing.T, reqs <-chan proto.Request) proto.Request {
	t.Helper()
	select {
	case req := <-reqs:
		return req
	case <-time.After(5 * time.Second):
		t.Fatal("the window sent no request")
		return proto.Request{}
	}
}

// F4.4.2: approvals are the GUI's attach stream, and its lock and hosts
// requests are also GUI traffic. None of them may fall back to source=cli.
func TestGUISourceTagsAttachAndHosts(t *testing.T) {
	ep, reqs, conns := recordOneRequest(t, true)
	a := readyApp(demoHosts...)
	a.opts.Endpoint = ep
	conn := a.attach(context.Background())
	if conn == nil {
		t.Fatal("attach returned no connection")
	}
	t.Cleanup(func() { _ = conn.Close() })
	if req := waitRequest(t, reqs); req.Source != proto.SourceGUI {
		t.Fatalf("attach source = %q, want %q", req.Source, proto.SourceGUI)
	}
	select {
	case c := <-conns:
		_ = c.Close()
	default:
	}

	ep2, reqs2, _ := recordOneRequest(t, false)
	a.opts.Endpoint = ep2
	a.refreshHosts()
	if req := waitRequest(t, reqs2); req.Op != proto.OpHosts || req.Source != proto.SourceGUI {
		t.Fatalf("hosts request = %+v", req)
	}
}

func TestGUISourceTagsLock(t *testing.T) {
	ep, reqs, _ := recordOneRequest(t, false)
	a := readyApp(demoHosts...)
	a.opts.Endpoint = ep
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	a.takeOverEndpoint(ctx)
	if req := waitRequest(t, reqs); req.Op != proto.OpLock || req.Source != proto.SourceGUI {
		t.Fatalf("lock request = %+v", req)
	}
}
