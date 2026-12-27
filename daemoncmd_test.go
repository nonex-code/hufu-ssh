package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func testEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(`\.\pipe\hufu-ssh-doctor-test-` + unique)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// F7.2.3: the doctor sees a running daemon and its host count.
func TestProbeAgentRunning(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		var req proto.Request
		_ = json.NewDecoder(c).Decode(&req)
		resp := proto.Response{OK: true, Action: req.Op, Hosts: []proto.HostInfo{
			{Alias: "a", User: "u"}, {Alias: "b", User: "u"},
		}}
		_ = json.NewEncoder(c).Encode(resp)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, hosts, err := probeAgent(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" || hosts != 2 {
		t.Fatalf("status = %q, hosts = %d", status, hosts)
	}
}

// A missing daemon is reported as "not running", not as a doctor failure.
func TestProbeAgentNotRunning(t *testing.T) {
	ep := testEndpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, hosts, err := probeAgent(ctx, ep)
	if err != nil {
		t.Fatalf("not-running probe returned an error: %v", err)
	}
	if status != "not running" || hosts != 0 {
		t.Fatalf("status = %q, hosts = %d", status, hosts)
	}
}

func TestCollectDiagnostics(t *testing.T) {
	ep := testEndpoint(t)
	rep := collectDiagnostics(context.Background(), ep, "/tmp/vault", func(context.Context, ipc.Endpoint) (string, int, error) {
		return "running", 3, nil
	})
	if rep.Version == "" || rep.Vault != "/tmp/vault" || rep.Config != filepath.Dir("/tmp/vault") {
		t.Fatalf("paths = %+v", rep)
	}
	if rep.Config == rep.Vault {
		t.Fatalf("the config path must be its own line, not a copy of the vault: %+v", rep)
	}
	if rep.Daemon != "running" || rep.Hosts != 3 {
		t.Fatalf("daemon = %+v", rep)
	}
	if rep.AuditLog == "" || rep.LogPath == "" {
		t.Fatalf("missing log paths: %+v", rep)
	}
	if !strings.Contains(rep.Endpoint, filepath.Base(ep.Addr)) {
		t.Fatalf("endpoint = %q, want %q", rep.Endpoint, ep.Addr)
	}
}

func TestDiagText(t *testing.T) {
	got := diagText(diagReport{
		Version: "1.2.3", Vault: "/v/vault", Config: "/v", Endpoint: "ipc://x",
		AuditLog: "/a", LogPath: "stderr", Daemon: "running", Hosts: 2,
	})
	for _, want := range []string{
		"hufu-ssh 1.2.3", "vault: /v/vault", "config dir: /v", "endpoint: ipc://x",
		"audit log: /a", "log: stderr", "daemon: running (2 hosts)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, got)
		}
	}
}

func TestDiagJSONShape(t *testing.T) {
	rep := diagReport{Version: "1.2.3", Daemon: "not running", AuditLog: "/a", LogPath: "stderr"}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"version":"1.2.3"`, `"daemon":"not running"`, `"audit_log":"/a"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("JSON missing %s: %s", want, b)
		}
	}
}

// F7.1.2: the manual rollback command reports a missing backup instead of
// pretending it succeeded.
func TestRollbackCLI(t *testing.T) {
	if rc := cmdRollbackWith(func() error { return errors.New("no previous executable") }); rc == 0 {
		t.Fatal("rollback without a backup exited 0")
	}
	if rc := cmdRollbackWith(func() error { return nil }); rc != 0 {
		t.Fatalf("successful rollback exit = %d", rc)
	}
}

// The doctor names the account the endpoint comes from: a front end started
// under another account uses another pipe, which is one way the CLI ends up
// talking to an endpoint nobody listens on.
func TestDiagTextNamesTheAccount(t *testing.T) {
	t.Setenv("USERNAME", "alice")
	got := diagText(diagReport{Version: "1.2.3", Endpoint: `pipe:\\.\pipe\hufu-ssh-agent-alice`, User: "alice", Daemon: "not running"})
	if !strings.Contains(got, "user: alice") {
		t.Fatalf("doctor output missing the account:\n%s", got)
	}
	rep := collectDiagnostics(context.Background(), testEndpoint(t), "/tmp/vault", nil)
	if rep.User == "" || rep.User == "?" {
		t.Fatalf("collectDiagnostics must report the account, got %q", rep.User)
	}
}
