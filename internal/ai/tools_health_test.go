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

	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func healthTestEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(`\\.\pipe\hufu-ssh-aitest-` + unique)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// startHealthAgent answers requests with handler and records them.
func startHealthAgent(t *testing.T, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	ep := healthTestEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	var mu sync.Mutex
	var reqs []proto.Request
	done := make(chan struct{})
	go func() {
		defer close(done)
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
				reqs = append(reqs, req)
				mu.Unlock()
				_ = json.NewEncoder(c).Encode(handler(req))
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return ep, func() []proto.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.Request{}, reqs...)
	}
}

func TestHealthToolsAreRegistered(t *testing.T) {
	names := RegisteredToolNames(ipc.Endpoint{})
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	for _, want := range []string{"ssh_health", "ssh_sample"} {
		if !seen[want] {
			t.Fatalf("tool %q not registered: %v", want, names)
		}
	}
	merged := MergeTools(nil, ipc.Endpoint{})
	var mergedNames []string
	for _, c := range merged {
		mergedNames = append(mergedNames, c.Name())
	}
	if len(merged) != len(mergedNames) {
		t.Fatalf("merged = %v", mergedNames)
	}
	count := 0
	for _, n := range mergedNames {
		if n == "ssh_health" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("ssh_health appears %d times in %v", count, mergedNames)
	}
}

func TestMergeToolsKeepsBuiltinsFirst(t *testing.T) {
	ep := ipc.Endpoint{}
	base := []contract.Callable{&fakeCallable{name: "ssh_exec"}, &fakeCallable{name: "ssh_health"}}
	merged := MergeTools(base, ep)
	if len(merged) < 2 || merged[0].Name() != "ssh_exec" || merged[1].Name() != "ssh_health" {
		t.Fatalf("merge order = %v", namesOf(merged))
	}
	for _, c := range merged[2:] {
		if c.Name() == "ssh_health" {
			t.Fatalf("duplicate ssh_health survived: %v", namesOf(merged))
		}
	}
}

type fakeCallable struct{ name string }

func (f *fakeCallable) Name() string            { return f.name }
func (f *fakeCallable) Description() string     { return "fake" }
func (f *fakeCallable) Schema() map[string]any  { return map[string]any{"type": "object"} }
func (f *fakeCallable) Meta() protocol.ToolMeta { return protocol.ToolMeta{} }
func (f *fakeCallable) Run(context.Context, contract.RunContext, string) (string, error) {
	return "", nil
}

func namesOf(cs []contract.Callable) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name()
	}
	return out
}

func TestSSHHealthTool(t *testing.T) {
	snap := proto.HealthSnapshot{
		Host: "prod", SessionID: "prod#1", Status: health.StatusOK,
		ConnectionState: health.StateConnected, Thresholds: health.DefaultThresholds(),
		Current: &health.Sample{OS: "linux", MemPct: 42},
	}
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})

	c := &sshHealthCallable{ep: ep}
	out, err := c.Run(context.Background(), nil, `{"host":"prod","session_id":"prod#1"}`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var got health.Snapshot
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if got.Host != "prod" || got.Current == nil || got.Current.MemPct != 42 {
		t.Fatalf("snapshot = %+v", got)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Op != proto.OpHealth || reqs[0].SessionID != "prod#1" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestSSHHealthToolNoSessionIsData(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		snap := health.NoSessionSnapshot(req.Host, "", time.Now(), health.DefaultThresholds())
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})
	c := &sshHealthCallable{ep: ep}
	out, err := c.Run(context.Background(), nil, `{"host":"prod"}`)
	if err != nil {
		t.Fatalf("a no-session answer is a result, not an error: %v", err)
	}
	var got health.Snapshot
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.ConnectionState != health.StateNoSession || got.Status != health.StatusNoSession {
		t.Fatalf("snapshot = %+v", got)
	}
	if got.Reason == "" {
		t.Fatal("no-session answer must carry a reason")
	}
}

func TestSSHHealthToolError(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Host: req.Host, Error: &proto.Error{Code: proto.ErrUnknownHost, Message: "unknown host"}}
	})
	c := &sshHealthCallable{ep: ep}
	if _, err := c.Run(context.Background(), nil, `{"host":"nope"}`); err == nil {
		t.Fatal("an error reply must become a tool error")
	}
}

func TestSSHSampleTool(t *testing.T) {
	snap := proto.HealthSnapshot{
		Host: "prod", Status: health.StatusOK, ConnectionState: health.StateConnected,
		Samples: []health.Sample{{OS: "linux", CPUPct: 10}, {OS: "linux", CPUPct: 20}},
		Deltas:  []health.Delta{{Field: "cpu", SincePrev: 10, SinceStart: 10}},
	}
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})
	c := &sshSampleCallable{ep: ep}
	out, err := c.Run(context.Background(), nil, `{"host":"prod","samples":2,"interval_s":1,"timeout_s":9}`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var got health.Snapshot
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Samples) != 2 || len(got.Deltas) != 1 {
		t.Fatalf("snapshot = %+v", got)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Op != proto.OpSample || reqs[0].Samples != 2 || reqs[0].Interval != 1 || reqs[0].Timeout != 9 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestSSHSampleToolPartialOnError(t *testing.T) {
	snap := proto.HealthSnapshot{Host: "prod", Status: health.StatusError, ConnectionState: health.StateDisconnected}
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Host: req.Host, Health: &snap,
			Error: &proto.Error{Code: proto.ErrTimeout, Message: "timed out"}}
	})
	c := &sshSampleCallable{ep: ep}
	_, err := c.Run(context.Background(), nil, `{"host":"prod"}`)
	if err == nil {
		t.Fatal("expected an error")
	}
}
