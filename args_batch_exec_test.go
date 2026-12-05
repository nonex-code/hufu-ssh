package main

import (
	"encoding/json"
	"fmt"
	"io"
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
)

// batchCLIRecorder is a stand-in agent for the CLI: it answers hosts, ping and
// exec, and records every request so the test can check the source tag.
func batchCLIRecorder(t *testing.T) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	var addr string
	if runtime.GOOS == "windows" {
		addr = `\.\pipe\hufu-ssh-cli-test-` + unique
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
					resp.Hosts = []proto.HostInfo{
						{Alias: "web1", User: "u", Tags: []string{"env=prod", "role=web"}},
						{Alias: "web2", User: "u", Tags: []string{"env=test", "role=web"}},
						{Alias: "db1", User: "u", Tags: []string{"env=prod", "role=db"}},
					}
				} else {
					resp.Stdout = req.Host + " ok\n"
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

func captureRun(t *testing.T, run func() int) (code int, stdout, stderr string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	captured := make(chan [2]string, 1)
	go func() {
		out, _ := io.ReadAll(outR)
		errs, _ := io.ReadAll(errR)
		captured <- [2]string{string(out), string(errs)}
	}()
	code = run()
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	got := <-captured
	_ = outR.Close()
	_ = errR.Close()
	return code, got[0], got[1]
}

func TestCmdExecBatchHostsPrintsTargetsMatrixAndOutput(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	reportPath := filepath.Join(t.TempDir(), "batch.json")

	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{
			"--endpoint", ep.Addr,
			"--hosts", "web1, web2", "--concurrency", "2",
			"--output", reportPath,
			"--", "uptime",
		})
	})
	if code != proto.ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "batch targets (2)") || !strings.Contains(stderr, "web1, web2") {
		t.Fatalf("target list missing from stderr: %q", stderr)
	}
	var report struct {
		OK      bool `json:"ok"`
		Results []struct {
			Host string `json:"host"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if !report.OK || len(report.Results) != 2 {
		t.Fatalf("stdout report = %s", stdout)
	}
	if report.Results[0].Host != "web1" || report.Results[1].Host != "web2" {
		t.Fatalf("results = %+v", report.Results)
	}
	b, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("--output file: %v", err)
	}
	if !strings.Contains(string(b), `"web1"`) || !strings.Contains(string(b), `"web2"`) {
		t.Fatalf("output file = %s", b)
	}
	for _, req := range requests() {
		if req.Source != proto.SourceCLI {
			t.Fatalf("%s sent source=%q, want %q", req.Op, req.Source, proto.SourceCLI)
		}
	}
}

func TestCmdExecBatchTagSelection(t *testing.T) {
	ep, _ := batchCLIRecorder(t)
	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{
			"--endpoint", ep.Addr, "--tag", "env=prod", "--", "uptime",
		})
	})
	if code != proto.ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "batch targets (2)") {
		t.Fatalf("tag selection stderr = %q", stderr)
	}
	if strings.Contains(stdout, `"web2"`) || !strings.Contains(stdout, `"web1"`) || !strings.Contains(stdout, `"db1"`) {
		t.Fatalf("tag selection ran the wrong hosts: %s", stdout)
	}
}

func TestCmdExecBatchEmptyTargetFails(t *testing.T) {
	ep, _ := batchCLIRecorder(t)
	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{"--endpoint", ep.Addr, "--tag", "env=nope", "--", "uptime"})
	})
	if code == proto.ExitOK {
		t.Fatalf("an empty selection must fail, stdout = %s", stdout)
	}
	if !strings.Contains(stdout, "no target hosts") {
		t.Fatalf("stdout = %s, stderr = %s", stdout, stderr)
	}
}

// A host positional plus a batch selection used to be folded into the command
// and run on every filtered host. It must be a usage error before any request
// leaves the process.
func TestBatchExecRejectsHostPositional(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{"--endpoint", ep.Addr, "web1", "--tag", "env=prod", "--", "uptime"})
	})
	if code != proto.ExitUsage {
		t.Fatalf("exit = %d, want %d (stdout %q, stderr %q)", code, proto.ExitUsage, stdout, stderr)
	}
	if got := requests(); len(got) != 0 {
		t.Fatalf("a rejected batch line sent %d requests: %+v", len(got), got)
	}
	if !strings.Contains(stdout, "host positional") {
		t.Fatalf("stdout does not explain the usage error: %s", stdout)
	}
}

// Batch mode needs the "--" separator: without it there is no way to tell a
// command from a stray positional, so it is rejected instead of guessed.
func TestBatchExecRequiresCommandAfterSeparator(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{"--endpoint", ep.Addr, "--tag", "env=prod", "uptime"})
	})
	if code != proto.ExitUsage {
		t.Fatalf("exit = %d, want usage (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if got := requests(); len(got) != 0 {
		t.Fatalf("a malformed batch line sent %d requests: %+v", len(got), got)
	}
}

// Transfer retry and resume belong to the daemon, not the request: proto.Request
// is a shared contract and the CLI must not send keys it does not define. The
// old --resume/--retry flags therefore have to be rejected loudly instead of
// being accepted and silently dropped.
func TestUploadAndDownloadRejectUndeclaredTransferFlags(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	cases := []struct {
		name string
		run  func() int
	}{
		{"upload --resume", func() int {
			return cmdUpload([]string{"web1", "/tmp/a", "/tmp/b", "--resume", "--endpoint", ep.Addr})
		}},
		{"upload --retry", func() int {
			return cmdUpload([]string{"web1", "/tmp/a", "/tmp/b", "--retry", "3", "--endpoint", ep.Addr})
		}},
		{"download --resume", func() int {
			return cmdDownload([]string{"web1", "/tmp/b", "/tmp/c", "--resume", "--endpoint", ep.Addr})
		}},
	}
	for _, c := range cases {
		code, _, _ := captureRun(t, c.run)
		if code != proto.ExitUsage {
			t.Fatalf("%s: exit = %d, want usage", c.name, code)
		}
	}
	if got := requests(); len(got) != 0 {
		t.Fatalf("rejected flags still sent %d requests: %+v", len(got), got)
	}
}

// The transfer request body must stay inside the shared schema: mode and verify
// travel, resume/retry do not exist on the wire.
func TestUploadAndDownloadForwardOnlySharedFields(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	if code, _, stderr := captureRun(t, func() int {
		return cmdUpload([]string{"web1", "/tmp/a", "/tmp/b", "--mkdir", "--mode", "0600", "--verify", "--endpoint", ep.Addr})
	}); code != proto.ExitOK {
		t.Fatalf("upload exit = %d, stderr = %q", code, stderr)
	}
	if code, _, stderr := captureRun(t, func() int {
		return cmdDownload([]string{"web1", "/tmp/b", "/tmp/c", "--verify", "--endpoint", ep.Addr})
	}); code != proto.ExitOK {
		t.Fatalf("download exit = %d, stderr = %q", code, stderr)
	}
	got := requests()
	if len(got) != 2 {
		t.Fatalf("sent %d requests, want 2", len(got))
	}
	if !got[0].Mkdir || !got[0].Verify || got[0].Mode != "0600" {
		t.Fatalf("upload request = %+v", got[0])
	}
	if !got[1].Verify {
		t.Fatalf("download request = %+v", got[1])
	}
	for _, req := range got {
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"resume", "retry"} {
			if strings.Contains(string(body), forbidden) {
				t.Fatalf("%s request carries undeclared %q key: %s", req.Op, forbidden, body)
			}
		}
	}
}

// A caller who asked for an export needs a non-zero exit when it cannot be
// written; the matrix still goes to stdout so the result is not lost.
func TestCmdExecBatchReportsExportFailure(t *testing.T) {
	ep, _ := batchCLIRecorder(t)
	reportPath := filepath.Join(t.TempDir(), "missing", "batch.json")
	code, stdout, stderr := captureRun(t, func() int {
		return cmdExec([]string{
			"--endpoint", ep.Addr, "--hosts", "web1",
			"--output", reportPath,
			"--", "uptime",
		})
	})
	if code == proto.ExitOK {
		t.Fatalf("a failed export returned success (stderr %q)", stderr)
	}
	if !strings.Contains(stdout, `"web1"`) {
		t.Fatalf("the matrix should still be printed: %s", stdout)
	}
	if !strings.Contains(stderr, "write batch report") {
		t.Fatalf("stderr does not explain the export failure: %q", stderr)
	}
}

// Batch-only flags on a single-host line used to be accepted and silently
// ignored (e.g. --output never wrote a file). They must be a usage error.
func TestSingleExecRejectsBatchOnlyFlags(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	code, stdout, _ := captureRun(t, func() int {
		return cmdExec([]string{"web1", "--output", "x.json", "--endpoint", ep.Addr, "--", "uptime"})
	})
	if code != proto.ExitUsage {
		t.Fatalf("exit = %d, want usage (stdout %q)", code, stdout)
	}
	if !strings.Contains(stdout, "only valid with a batch selection") {
		t.Fatalf("stdout does not explain the usage error: %s", stdout)
	}
	if got := requests(); len(got) != 0 {
		t.Fatalf("a rejected single exec sent %d requests: %+v", len(got), got)
	}
}
