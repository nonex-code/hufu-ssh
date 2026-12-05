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

func TestUploadAndDownloadCarryResumeRetry(t *testing.T) {
	ep, requests := batchCLIRecorder(t)
	if code, _, stderr := captureRun(t, func() int {
		return cmdUpload([]string{"web1", "/tmp/a", "/tmp/b", "--resume", "--retry", "3", "--endpoint", ep.Addr})
	}); code != proto.ExitOK {
		t.Fatalf("upload exit = %d, stderr = %q", code, stderr)
	}
	if code, _, stderr := captureRun(t, func() int {
		return cmdDownload([]string{"web1", "/tmp/b", "/tmp/c", "--resume", "--retry", "4", "--endpoint", ep.Addr})
	}); code != proto.ExitOK {
		t.Fatalf("download exit = %d, stderr = %q", code, stderr)
	}
	got := requests()
	if len(got) != 2 {
		t.Fatalf("sent %d requests, want 2", len(got))
	}
	if !got[0].Resume || got[0].Retry != 3 {
		t.Fatalf("upload request = %+v", got[0])
	}
	if !got[1].Resume || got[1].Retry != 4 {
		t.Fatalf("download request = %+v", got[1])
	}
}
