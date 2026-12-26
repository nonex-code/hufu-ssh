package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// containerAgentSeq disambiguates the test pipe names.
var containerAgentSeq atomic.Uint64

// containerAgent is a minimal daemon that answers OpExec with the canned
// response the test wants and records every request.
func containerAgent(t *testing.T, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	// The sequence number keeps two agents built within the same clock tick
	// apart: on Windows a repeated pipe name is refused with access denied
	// while the first listener is still open.
	unique := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), containerAgentSeq.Add(1))
	if runtime.GOOS == "windows" {
		return containerAgentAt(t, ipc.FromAddr(`\\.\pipe\hufu-ssh-ai-cont-`+unique), handler)
	}
	return containerAgentAt(t, ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock")), handler)
}

func containerAgentAt(t *testing.T, ep ipc.Endpoint, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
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

func execOK(stdout string) proto.Response {
	code := 0
	return proto.Response{OK: true, Action: proto.OpExec, Stdout: stdout, ExitCode: &code}
}

const aiContainerFixture = "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t0.0.0.0:80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n"

func TestContainerToolsAreRegistered(t *testing.T) {
	names := map[string]bool{}
	for _, c := range containerToolProvider(ipc.Endpoint{}) {
		names[c.Name()] = true
	}
	for _, want := range []string{
		"ssh_container_list", "ssh_container_logs", "ssh_container_images",
		"ssh_container_start", "ssh_container_stop", "ssh_container_restart", "ssh_container_rm",
		"ssh_k8s_get", "ssh_k8s_logs", "ssh_k8s_describe",
		"ssh_k8s_scale", "ssh_k8s_rollout_restart", "ssh_k8s_delete",
		"ssh_compose_ls", "ssh_compose_ps", "ssh_compose_logs",
		"ssh_compose_up", "ssh_compose_down", "ssh_compose_restart",
	} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
	if len(names) != 19 {
		t.Fatalf("provider has %d tools: %v", len(names), names)
	}
}

// The probe decides the backend: with only podman present the list command is
// a podman command, and both requests are tagged source=ai with their tool.
func TestContainerListAutoPicksPodman(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		cmd := strings.Join(req.Command, " ")
		if cmd == container.ProbeCommand() {
			return execOK("have:podman\n")
		}
		return execOK(aiContainerFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod"}`)
	if err != nil {
		t.Fatalf("ssh_container_list: %v", err)
	}
	var out containerListOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("result is not JSON: %v (%s)", err, text)
	}
	if !out.OK || out.Backend != "podman" || out.Count != 1 || len(out.Containers) != 1 {
		t.Fatalf("result = %+v", out)
	}
	if out.Containers[0].Name != "web-app" || out.Containers[0].Image != "nginx:1.25" || out.Containers[0].Ports != "0.0.0.0:80->80/tcp" {
		t.Fatalf("container = %+v", out.Containers[0])
	}

	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want probe + list: %+v", len(reqs), reqs)
	}
	for _, r := range reqs {
		if r.Op != proto.OpExec || r.Source != proto.SourceAI || r.Host != "prod" || r.Tool != "ssh_container_list" {
			t.Fatalf("request = %+v", r)
		}
		if r.RequireApproval {
			t.Fatal("a read-only container tool must not force approval")
		}
	}
	if reqs[0].Command[0] != container.ProbeCommand() {
		t.Fatalf("first command = %q", reqs[0].Command[0])
	}
	wantCmd, _ := container.ListCommand(container.BackendPodman, true)
	if reqs[1].Command[0] != wantCmd {
		t.Fatalf("list command = %q, want %q", reqs[1].Command[0], wantCmd)
	}
}

// An explicit backend skips the probe: one request only.
func TestContainerListExplicitBackendSkipsProbe(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(aiContainerFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","backend":"docker","all":false}`); err != nil {
		t.Fatalf("ssh_container_list: %v", err)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1 (no probe): %+v", len(reqs), reqs)
	}
	wantCmd, _ := container.ListCommand(container.BackendDocker, false)
	if reqs[0].Command[0] != wantCmd {
		t.Fatalf("command = %q, want %q", reqs[0].Command[0], wantCmd)
	}
	// The list is not a log: it keeps its head when the cap is hit.
	if reqs[0].Tail {
		t.Fatal("ssh_container_list must not set Tail")
	}
	if reqs[0].MaxBytes != containerOutputMaxBytes {
		t.Fatalf("list max_bytes = %d, want %d", reqs[0].MaxBytes, containerOutputMaxBytes)
	}
}

// A host with no backend is an answer, not a failure: ok true, no containers,
// and a note that says why.
func TestContainerListWithoutBackend(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod"}`)
	if err != nil {
		t.Fatalf("ssh_container_list must not fail without a backend: %v", err)
	}
	var out containerListOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if !out.OK || out.Count != 0 || out.Backend != "" || out.Containers == nil {
		t.Fatalf("result = %+v", out)
	}
	if !strings.Contains(out.Note, "没有发现 docker") {
		t.Fatalf("note = %q", out.Note)
	}
}

// kubectl alone is not a list backend in M1, and the note must say so rather
// than claim the host has nothing installed.
func TestContainerListKubectlOnlyNote(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("have:kubectl\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod"}`)
	if err != nil {
		t.Fatalf("ssh_container_list: %v", err)
	}
	var out containerListOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Note, "kubectl") || strings.Contains(out.Note, "没有发现") {
		t.Fatalf("note = %q", out.Note)
	}
}

func TestContainerLogsEscapesName(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("line one\nline two\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerLogsCallable{ep: ep}).Run(ctx, nil,
		`{"host":"prod","name":"x'; rm -rf / #","tail":50,"backend":"docker"}`)
	if err != nil {
		t.Fatalf("ssh_container_logs: %v", err)
	}
	if text != "line one\nline two\n" {
		t.Fatalf("logs = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests: %+v", len(reqs), reqs)
	}
	cmd := reqs[0].Command[0]
	if !strings.Contains(cmd, `'\''`) {
		t.Fatalf("the name was not escaped: %q", cmd)
	}
	want, _ := container.LogsCommand(container.BackendDocker, "x'; rm -rf / #", 50)
	if cmd != want {
		t.Fatalf("command = %q, want %q", cmd, want)
	}
	if reqs[0].Tool != "ssh_container_logs" || reqs[0].Source != proto.SourceAI {
		t.Fatalf("request = %+v", reqs[0])
	}
	// B1: the log read must keep its tail when the byte cap is hit, or the
	// model gets the oldest lines while the tool promises the newest.
	if !reqs[0].Tail {
		t.Fatal("ssh_container_logs must set Tail so the cap keeps the end of the log")
	}
	if reqs[0].MaxBytes != containerLogMaxBytes {
		t.Fatalf("logs max_bytes = %d, want %d", reqs[0].MaxBytes, containerLogMaxBytes)
	}
}

func TestContainerLogsRequiresName(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := (&sshContainerLogsCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","name":" "}`); err == nil {
		t.Fatal("an empty name must fail")
	}
}

func TestContainerImages(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("3f8a1b2c9d0e\tnginx:1.25\t187MB\n9a8b7c6d5e4f\tpostgres:16\t432MB\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerImagesCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","backend":"docker"}`)
	if err != nil {
		t.Fatalf("ssh_container_images: %v", err)
	}
	var out containerImagesOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if !out.OK || out.Count != 2 || out.Images[1].RepoTag != "postgres:16" || out.Images[1].Size != "432MB" {
		t.Fatalf("result = %+v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests: %+v", len(reqs), reqs)
	}
	want, _ := container.ImagesCommand(container.BackendDocker)
	if reqs[0].Command[0] != want || reqs[0].Tool != "ssh_container_images" {
		t.Fatalf("request = %+v", reqs[0])
	}
}

// A non-zero exit (docker daemon down, unknown container) is an error that
// carries what the tool printed, not an empty list.
func TestContainerToolsReportNonZeroExit(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: proto.OpExec, ExitCode: &code,
			Stdout: "", Stderr: "Cannot connect to the Docker daemon"}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","backend":"docker"}`)
	if err == nil {
		t.Fatal("a non-zero exit must be an error")
	}
	if !strings.Contains(err.Error(), "Cannot connect to the Docker daemon") {
		t.Fatalf("error lost the remote text: %v", err)
	}
}

// A malformed answer (a short tab line) is an error carrying the raw line,
// never a container with empty columns.
func TestContainerListRejectsMalformedOutput(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("id\tname\tnginx:1.25\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := (&sshContainerListCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","backend":"docker"}`)
	if err == nil {
		t.Fatal("a short line must fail")
	}
	if !strings.Contains(err.Error(), "nginx:1.25") {
		t.Fatalf("error lost the raw line: %v", err)
	}
}

// A capped log read says so: the kept tail is what came back, with the
// truncation marker appended.
func TestContainerLogsMarksTruncation(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "last lines\n", Truncated: true, ExitCode: &code}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerLogsCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","name":"web","backend":"docker"}`)
	if err != nil {
		t.Fatalf("ssh_container_logs: %v", err)
	}
	if !strings.HasPrefix(text, "last lines\n") || !strings.HasSuffix(text, "（输出已达上限并被截断）") {
		t.Fatalf("truncation marker = %q", text)
	}
}
