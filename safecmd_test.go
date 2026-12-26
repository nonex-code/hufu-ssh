package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// safeCLIDaemon is a stand-in agent that records requests and answers with
// handler. It exists so the safe/run tests can assert on the exact script and
// on the daemon's error mapping without a real host.
func safeCLIDaemon(t *testing.T, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	var addr string
	if runtime.GOOS == "windows" {
		addr = `\.\pipe\hufu-ssh-safecli-test-` + unique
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
				_ = json.NewEncoder(c).Encode(handler(req))
			}(conn)
		}
	}()
	return ep, func() []proto.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.Request(nil), got...)
	}
}

func okHandler(stdout string) func(proto.Request) proto.Response {
	return func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code, Stdout: stdout}
	}
}

func TestSafeListPrintsEveryTool(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"safe", "list"}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got struct {
		OK    bool           `json:"ok"`
		Tools []safeops.Name `json:"tools"`
		Count int            `json:"count"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Count != 15 || len(got.Tools) != 15 {
		t.Fatalf("list = %+v", got)
	}
	// Stable order, so a script can diff the list.
	for i := 1; i < len(got.Tools); i++ {
		if got.Tools[i-1].Name >= got.Tools[i].Name {
			t.Fatalf("tools are not sorted: %s then %s", got.Tools[i-1].Name, got.Tools[i].Name)
		}
	}
}

func TestSafeDryRunPlanAndConfirmExecution(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("guard ok\n"))
	args := `{"path":"/tmp/app.conf","content":"x=1\n"}`

	code, out := captureStdout(t, func() int {
		return run([]string{"safe", "ssh_safe_write", "--host", "web1", "--args", args, "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got struct {
		OK       bool     `json:"ok"`
		Tool     string   `json:"tool"`
		DryRun   bool     `json:"dry_run"`
		Plan     []string `json:"plan"`
		Output   string   `json:"output"`
		Backup   string   `json:"backup"`
		Rollback string   `json:"rollback"`
		ExitCode int      `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if !got.OK || !got.DryRun || got.Tool != "ssh_safe_write" || len(got.Plan) == 0 {
		t.Fatalf("dry run = %+v", got)
	}
	if got.Backup == "" || got.Rollback == "" {
		t.Fatalf("plan must promise backup and rollback: %+v", got)
	}
	if got.Output != "guard ok\n" {
		t.Fatalf("output = %q", got.Output)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	req := reqs[0]
	if req.Op != proto.OpExec || req.Tool != "ssh_safe_write" || req.Source != proto.SourceCLI {
		t.Fatalf("request = %+v", req)
	}
	if req.RequireApproval {
		t.Fatal("a dry run must not require approval")
	}
	// The dry run executes the guard, not the real script, and carries the
	// Linux guard so a non-Linux host refuses instead of guessing.
	if !strings.HasPrefix(req.Command[0], safeops.LinuxGuard) {
		t.Fatalf("guard prefix missing: %s", req.Command[0])
	}
	if strings.Contains(req.Command[0], "mktemp") {
		t.Fatalf("dry run must not carry the real script: %s", req.Command[0])
	}

	// --confirm flips it to the real script and asks the daemon for approval.
	code, out = captureStdout(t, func() int {
		return run([]string{"safe", "ssh_safe_write", "--host", "web1", "--args", args, "--confirm", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	reqs = requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	real := reqs[1]
	if !real.RequireApproval {
		t.Fatal("--confirm must send RequireApproval so a human approves it")
	}
	if !strings.HasPrefix(real.Command[0], safeops.LinuxGuard) || !strings.Contains(real.Command[0], "mktemp") {
		t.Fatalf("real script = %s", real.Command[0])
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil || got.DryRun {
		t.Fatalf("confirm output = %s err=%v", out, err)
	}
}

// A policy block (or a denied approval) keeps the standard envelope and exits 5.
func TestSafePolicyBlockExitsFive(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: req.Op, Host: req.Host,
			Error: &proto.Error{Code: proto.ErrBlocked, Message: "policy blocks: systemctl"},
		}
	})
	code, out, stderr := captureRun(t, func() int {
		return run([]string{"safe", "ssh_safe_service", "--host", "web1", "--args", `{"name":"nginx","action":"restart"}`, "--confirm", "--endpoint", ep.Addr})
	})
	if code != proto.ExitBlocked {
		t.Fatalf("exit = %d, want %d (blocked)", code, proto.ExitBlocked)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q", stderr)
	}
	var resp struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
		t.Fatalf("stdout = %q", out)
	}
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("response = %+v", resp)
	}
}

func TestSafeApprovalDeniedExitsFive(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: req.Op, Host: req.Host, Approval: "denied",
			Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: "approval denied"},
		}
	})
	code, _ := captureStdout(t, func() int {
		return run([]string{"safe", "ssh_safe_service", "--host", "web1", "--args", `{"name":"nginx","action":"restart"}`, "--confirm", "--endpoint", ep.Addr})
	})
	if code != proto.ExitBlocked {
		t.Fatalf("exit = %d, want 5", code)
	}
}

func TestSafeUsageErrors(t *testing.T) {
	ep, _ := safeCLIDaemon(t, okHandler(""))
	cases := [][]string{
		{"safe"},
		{"safe", "ssh_safe_nope", "--host", "web1"},
		{"safe", "ssh_safe_write", "--args", `{"path":"/tmp/a","content":"x"}`}, // no host
		{"safe", "ssh_safe_write", "--host", "web1", "--args", "not-json", "--endpoint", ep.Addr},
		{"safe", "ssh_safe_rm", "--host", "web1", "--args", `{"paths":["/etc"]}`, "--endpoint", ep.Addr},
	}
	for _, args := range cases {
		code, out := captureStdout(t, func() int { return run(args) })
		if code != proto.ExitUsage {
			t.Fatalf("%v: exit = %d, want 1 (%s)", args, code, out)
		}
		var resp struct {
			OK    bool `json:"ok"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
			t.Fatalf("%v: stdout = %q", args, out)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Fatalf("%v: response = %+v", args, resp)
		}
	}
}

func TestSafeRemoteFailureExitsThree(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code, Stdout: "guard refused\n"}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"safe", "ssh_safe_rm", "--host", "web1", "--args", `{"paths":["/tmp/x"]}`, "--endpoint", ep.Addr})
	})
	if code != proto.ExitRemote {
		t.Fatalf("exit = %d, want %d (%s)", code, proto.ExitRemote, out)
	}
	if !strings.Contains(out, `"exit_code":1`) {
		t.Fatalf("stdout = %s", out)
	}
}
