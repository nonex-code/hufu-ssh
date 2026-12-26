package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// mcpEndpointSeq disambiguates the test endpoint names. time.Now().UnixNano()
// is not unique back-to-back on every machine (coarse clock granularity), and
// on Windows a repeated pipe name is refused with access denied while the
// first listener is still open.
var mcpEndpointSeq atomic.Uint64

func mcpEndpointName() string {
	return fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), mcpEndpointSeq.Add(1))
}

func mcpHealthEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	unique := mcpEndpointName()
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(`\\.\pipe\hufu-ssh-mcph-` + unique)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

func startHealthAgent(t *testing.T, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	ep := mcpHealthEndpoint(t)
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

func TestHealthToolDefs(t *testing.T) {
	defs := healthToolDefs()
	byName := map[string]tool{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	for _, want := range []string{"ssh_health", "ssh_sample"} {
		d, ok := byName[want]
		if !ok {
			t.Fatalf("missing tool %q", want)
		}
		schema, ok := d.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s schema = %T", want, d.InputSchema)
		}
		required, _ := schema["required"].([]string)
		if len(required) != 1 || required[0] != "host" {
			t.Fatalf("%s required = %v", want, required)
		}
		if d.Description == "" {
			t.Fatalf("%s has no description", want)
		}
	}
}

func TestCallHealthTool(t *testing.T) {
	snap := proto.HealthSnapshot{
		Host: "prod", SessionID: "prod#2", Status: health.StatusOK,
		ConnectionState: health.StateConnected, Thresholds: health.DefaultThresholds(),
		Current: &health.Sample{OS: "linux", MemPct: 55},
	}
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callHealthTool(context.Background(), "ssh_health",
		json.RawMessage(`{"host":"prod","session_id":"prod#2"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	body, err := healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true {
		t.Fatalf("body = %v", body)
	}
	raw, err := json.Marshal(body["health"])
	if err != nil {
		t.Fatal(err)
	}
	var got health.Snapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Host != "prod" || got.Current == nil || got.Current.MemPct != 55 {
		t.Fatalf("snapshot = %+v", got)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Op != proto.OpHealth || reqs[0].SessionID != "prod#2" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestCallSampleTool(t *testing.T) {
	snap := proto.HealthSnapshot{Host: "prod", Status: health.StatusOK,
		ConnectionState: health.StateConnected,
		Samples:         []health.Sample{{OS: "linux"}, {OS: "linux"}}}
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callHealthTool(context.Background(), "ssh_sample",
		json.RawMessage(`{"host":"prod","samples":2,"interval_s":1,"timeout_s":9}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	if _, err := healthToolJSON(content); err != nil {
		t.Fatal(err)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Op != proto.OpSample || reqs[0].Samples != 2 || reqs[0].Interval != 1 || reqs[0].Timeout != 9 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestCallHealthToolDeclinesOtherTools(t *testing.T) {
	s := New(Config{})
	if _, _, handled := s.callHealthTool(context.Background(), "ssh_exec", nil); handled {
		t.Fatal("ssh_exec must not be handled by the health tools")
	}
}

func TestCallHealthToolRequiresHost(t *testing.T) {
	s := New(Config{})
	content, rerr, handled := s.callHealthTool(context.Background(), "ssh_health", json.RawMessage(`{}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	res, ok := content.(map[string]any)
	if !ok || res["isError"] != true {
		t.Fatalf("content = %+v", content)
	}
}

func TestCallHealthToolUnlockRequired(t *testing.T) {
	s := New(Config{Ensure: func(context.Context) error {
		return fmt.Errorf("vault is locked")
	}})
	content, rerr, handled := s.callHealthTool(context.Background(), "ssh_health", json.RawMessage(`{"host":"prod"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	body, err := healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	errObj, _ := body["error"].(map[string]any)
	if body["ok"] != false || errObj["code"] != proto.ErrUnlockRequired {
		t.Fatalf("body = %v", body)
	}
}

func TestCallHealthToolKeepsNoSessionAnswer(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		snap := health.NoSessionSnapshot(req.Host, "", time.Now(), health.DefaultThresholds())
		return proto.Response{OK: true, Host: req.Host, Health: &snap}
	})
	s := New(Config{Endpoint: ep})
	content, _, _ := s.callHealthTool(context.Background(), "ssh_health", json.RawMessage(`{"host":"prod"}`))
	body, err := healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body["health"])
	var got health.Snapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ConnectionState != health.StateNoSession || got.Reason == "" {
		t.Fatalf("snapshot = %+v", got)
	}
	if res, _ := content.(map[string]any); res["isError"] != false {
		t.Fatal("a no-session answer is data, not a tool error")
	}
}
