package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// batchSourceRecorder is a minimal daemon that records the source of every
// request, so a GUI batch can prove it does not look like CLI traffic.
func batchSourceRecorder(t *testing.T) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	var addr string
	if runtime.GOOS == "windows" {
		addr = `\.\pipe\hufu-ssh-gui-test-` + unique
	} else {
		addr = filepath.Join(t.TempDir(), "agent.sock")
	}
	ep := ipc.FromAddr(addr)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var got []proto.Request
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var req proto.Request
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				mu.Lock()
				got = append(got, req)
				mu.Unlock()
				code := 0
				_ = json.NewEncoder(c).Encode(proto.Response{
					OK: true, Action: req.Op, Host: req.Host, ExitCode: &code,
				})
			}(conn)
		}
	}()
	return ep, func() []proto.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.Request(nil), got...)
	}
}

func TestGUIBatchExecTagsSourceGUI(t *testing.T) {
	ep, requests := batchSourceRecorder(t)
	a := hostAssetsApp()
	a.opts.Endpoint = ep
	report, err := a.runBatchExecSync(context.Background(), []string{"web1", "web2"}, "uptime",
		daemon.BatchOptions{Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK {
		t.Fatalf("report = %+v", report)
	}
	got := requests()
	if len(got) != 2 {
		t.Fatalf("sent %d requests, want 2", len(got))
	}
	for _, req := range got {
		if req.Source != proto.SourceGUI {
			t.Fatalf("%s sent source=%q, want %q", req.Host, req.Source, proto.SourceGUI)
		}
	}
}

// muxRecorder is a minimal mux server: it answers the hello and records the op
// of every request on the connection (and the client name the hello carried).
func muxRecorder(t *testing.T) (ipc.Endpoint, func() []string, func() string) {
	t.Helper()
	ep, ln := listenTestEndpoint(t)
	var mu sync.Mutex
	var ops []string
	var client string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				rd := wire.NewReader(c)
				fr, err := rd.Next()
				if err != nil || fr.Kind != wire.KindHello || fr.Hello == nil {
					return
				}
				mu.Lock()
				client = fr.Hello.Client.Name
				mu.Unlock()
				info := wire.ServerInfo{
					Proto: wire.Proto, MinProto: wire.MinProto, Unlocked: true,
					Server: wire.ServerIdentity{Version: "test"},
					Device: wire.DeviceIdentity{ID: "local", Kind: wire.DeviceLocal, Caps: allCaps},
				}
				if err := wire.Encode(c, &wire.Frame{Kind: wire.KindHelloAck,
					HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: &info}}); err != nil {
					return
				}
				for {
					f, err := rd.Next()
					if err != nil {
						return
					}
					if f.Kind != wire.KindRequest || f.Request == nil {
						continue
					}
					op := f.Request.Op
					mu.Lock()
					ops = append(ops, op)
					mu.Unlock()
					resp := proto.Response{OK: true}
					if op == proto.OpConfigGet {
						resp.Data = []byte(`{}`)
					}
					_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
						Response: &wire.Response{ID: f.Request.ID, Resp: resp}})
				}
			}(conn)
		}
	}()
	getOps := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ops...)
	}
	getClient := func() string {
		mu.Lock()
		defer mu.Unlock()
		return client
	}
	return ep, getOps, getClient
}

// refreshHosts backs the catalogue used by the editor, groups, servers and
// sessions panes. It is a mux request on the server's connection (the source
// is settled at hello: TestRefreshHostsSendsTheHostsOp checks the client name).
func TestRefreshHostsOnTheMuxConnection(t *testing.T) {
	ep, ops, client := muxRecorder(t)
	a := readyApp()
	a.opts.Endpoint = ep
	rc := a.localClient()
	a.servers = []serverEntry{a.localServerEntry()}
	a.curServer = localServerID
	if err := rc.Connect(context.Background(), a); err != nil {
		t.Fatalf("connect to the mux recorder: %v", err)
	}
	t.Cleanup(rc.Close)

	// The hello names the window as the client: the daemon reads it on the local
	// transport to record this window's requests as source=gui
	// (opcap.SourceForLocal accepts "hufu-gui" and "hufu-gui/…").
	if got := client(); got != "hufu-gui" {
		t.Fatalf("hello client name = %q, want hufu-gui (source=gui)", got)
	}

	a.refreshHosts()
	deadline := time.Now().Add(5 * time.Second)
	for {
		found := false
		for _, op := range ops() {
			if op == proto.OpHosts {
				found = true
			}
		}
		if found {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("refreshHosts sent no hosts op; ops = %v", ops())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
