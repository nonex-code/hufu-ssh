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

// refreshHosts backs the catalogue used by the editor, groups, servers and
// sessions panes; it is GUI traffic and must be audited as such, not as CLI.
func TestRefreshHostsTagsSourceGUI(t *testing.T) {
	ep, requests := batchSourceRecorder(t)
	a := hostAssetsApp()
	a.opts.Endpoint = ep
	a.refreshHosts()

	deadline := time.Now().Add(5 * time.Second)
	for {
		got := requests()
		if len(got) > 0 {
			if got[0].Op != proto.OpHosts {
				t.Fatalf("op = %q, want %q", got[0].Op, proto.OpHosts)
			}
			if got[0].Source != proto.SourceGUI {
				t.Fatalf("refreshHosts sent source=%q, want %q", got[0].Source, proto.SourceGUI)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("refreshHosts sent no request")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
