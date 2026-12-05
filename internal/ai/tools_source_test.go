package ai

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

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// sourceRecorder is a minimal daemon that records the proto.Request it receives,
// so a test can assert the AI tools tag their traffic.
func sourceRecorder(t *testing.T) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	var addr string
	if runtime.GOOS == "windows" {
		addr = `\\.\pipe\hufu-ssh-ai-test-` + unique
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
				resp := proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code}
				if req.Op == proto.OpHosts {
					resp.Hosts = []proto.HostInfo{{Alias: "h", User: "u"}}
				} else {
					resp.Bytes = 1
				}
				_ = json.NewEncoder(c).Encode(resp)
			}(conn)
		}
	}()

	return ep, func() []proto.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.Request(nil), got...)
	}
}

// F4.4.2: every AI tool must set source=ai, otherwise client.Call defaults it to
// cli and ai.policy.approval is bypassed.
func TestSSHToolsTagRequestsAsAI(t *testing.T) {
	ep, requests := sourceRecorder(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	calls := []struct {
		name string
		run  func() error
	}{
		{"ssh_exec", func() error {
			_, err := (&sshExecCallable{ep: ep}).Run(ctx, nil, `{"host":"h","command":["echo","hi"]}`)
			return err
		}},
		{"ssh_upload", func() error {
			_, err := (&sshUploadCallable{ep: ep}).Run(ctx, nil, `{"host":"h","local":"/tmp/a","remote":"/tmp/b"}`)
			return err
		}},
		{"ssh_download", func() error {
			_, err := (&sshDownloadCallable{ep: ep}).Run(ctx, nil, `{"host":"h","remote":"/tmp/a","local":"/tmp/b"}`)
			return err
		}},
		{"ssh_ping", func() error {
			_, err := (&sshPingCallable{ep: ep}).Run(ctx, nil, `{"host":"h"}`)
			return err
		}},
		{"ssh_list_hosts", func() error {
			_, err := (&sshListHostsCallable{ep: ep}).Run(ctx, nil, `{}`)
			return err
		}},
	}
	for _, c := range calls {
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}

	got := requests()
	if len(got) != len(calls) {
		t.Fatalf("forwarded %d requests, want %d", len(got), len(calls))
	}
	for i, req := range got {
		if req.Source != proto.SourceAI {
			t.Fatalf("%s sent source=%q, want %q (AI traffic must follow ai.policy)", calls[i].name, req.Source, proto.SourceAI)
		}
	}
}
