package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func containerToolResult(t *testing.T, content any) (map[string]any, bool) {
	t.Helper()
	res, ok := content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result %T", content)
	}
	isError, _ := res["isError"].(bool)
	items, _ := res["content"].([]map[string]any)
	if len(items) == 0 {
		t.Fatal("tool result has no content")
	}
	text, _ := items[0]["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("result is not JSON: %v (%s)", err, text)
	}
	return out, isError
}

func containerToolText(t *testing.T, content any) (string, bool) {
	t.Helper()
	res, ok := content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result %T", content)
	}
	isError, _ := res["isError"].(bool)
	items, _ := res["content"].([]map[string]any)
	if len(items) == 0 {
		t.Fatal("tool result has no content")
	}
	text, _ := items[0]["text"].(string)
	return text, isError
}

func TestContainerToolDefs(t *testing.T) {
	defs := containerToolDefs()
	byName := map[string]tool{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	for _, want := range []string{
		"ssh_container_list", "ssh_container_logs", "ssh_container_images",
		"ssh_container_start", "ssh_container_stop", "ssh_container_restart", "ssh_container_rm",
		"ssh_k8s_get", "ssh_k8s_logs", "ssh_k8s_describe",
		"ssh_k8s_scale", "ssh_k8s_rollout_restart", "ssh_k8s_delete",
		"ssh_compose_ls", "ssh_compose_ps", "ssh_compose_logs",
		"ssh_compose_up", "ssh_compose_down", "ssh_compose_restart",
	} {
		d, ok := byName[want]
		if !ok {
			t.Fatalf("missing tool %q", want)
		}
		if d.Description == "" {
			t.Fatalf("%s has no description", want)
		}
		schema, ok := d.InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Fatalf("%s schema = %v", want, d.InputSchema)
		}
	}
	if len(defs) != 19 {
		t.Fatalf("containerToolDefs has %d tools", len(defs))
	}

	// Those same 19 definitions are the container / k8s / compose part of
	// the hufu_op catalog: the catalog adds the group label and nothing else.
	groups := map[string]string{}
	for _, e := range opDirectory() {
		groups[e.Name] = e.Group
	}
	for name, want := range map[string]string{
		"ssh_container_list": "container", "ssh_container_logs": "container", "ssh_container_images": "container",
		"ssh_container_start": "container", "ssh_container_stop": "container",
		"ssh_container_restart": "container", "ssh_container_rm": "container",
		"ssh_k8s_get": "k8s", "ssh_k8s_logs": "k8s", "ssh_k8s_describe": "k8s",
		"ssh_k8s_scale": "k8s", "ssh_k8s_rollout_restart": "k8s", "ssh_k8s_delete": "k8s",
		"ssh_compose_ls": "compose", "ssh_compose_ps": "compose", "ssh_compose_logs": "compose",
		"ssh_compose_up": "compose", "ssh_compose_down": "compose", "ssh_compose_restart": "compose",
	} {
		if groups[name] != want {
			t.Fatalf("hufu_op catalog group for %s = %q, want %q", name, groups[name], want)
		}
	}
}

func TestCallContainerToolDeclinesOtherTools(t *testing.T) {
	s := New(Config{})
	if _, _, handled := s.callContainerTool(context.Background(), "ssh_exec", nil); handled {
		t.Fatal("ssh_exec must be delegated, not handled here")
	}
}

const mcpContainerFixture = "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t0.0.0.0:80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n"

func TestContainerListMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return proto.Response{OK: true, Action: proto.OpExec, Stdout: "have:podman\n", ExitCode: &code}
		}
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: mcpContainerFixture, ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{"host":"prod"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v rerr=%+v", handled, rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError {
		t.Fatalf("unexpected error result: %v", out)
	}
	if out["ok"] != true || out["backend"] != "podman" || out["count"].(float64) != 1 {
		t.Fatalf("result = %v", out)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (want probe + list)", reqs)
	}
	for _, r := range reqs {
		if r.Op != proto.OpExec || r.Source != proto.SourceMCP || r.Host != "prod" || r.Tool != "ssh_container_list" {
			t.Fatalf("request = %+v", r)
		}
		if r.RequireApproval {
			t.Fatal("a read-only tool must not force approval")
		}
	}
	if reqs[0].Command[0] != container.ProbeCommand() {
		t.Fatalf("first command = %q", reqs[0].Command[0])
	}
	want, _ := container.ListCommand(container.BackendPodman, true)
	if reqs[1].Command[0] != want {
		t.Fatalf("list command = %q, want %q", reqs[1].Command[0], want)
	}
}

func TestContainerListMCPExplicitBackend(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: mcpContainerFixture, ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{"host":"prod","backend":"docker","all":false}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["backend"] != "docker" {
		t.Fatalf("result = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (no probe expected)", reqs)
	}
	want, _ := container.ListCommand(container.BackendDocker, false)
	if reqs[0].Command[0] != want {
		t.Fatalf("command = %q, want %q", reqs[0].Command[0], want)
	}
}

func TestContainerListMCPNoBackend(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{"host":"prod"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError {
		t.Fatalf("no backend must not be an error result: %v", out)
	}
	if out["ok"] != true || out["count"].(float64) != 0 {
		t.Fatalf("result = %v", out)
	}
	note, _ := out["note"].(string)
	if !strings.Contains(note, "no docker") {
		t.Fatalf("note = %q", note)
	}
}

func TestContainerListMCPRequiresHost(t *testing.T) {
	s := New(Config{})
	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if !isError || out["error"].(map[string]any)["code"] != proto.ErrUsage {
		t.Fatalf("result = %v", out)
	}
}

func TestContainerLogsMCPEscapesName(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "line one\nline two\n", ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_logs",
		json.RawMessage(`{"host":"prod","name":"x'; rm -rf / #","tail":50,"backend":"docker"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	text, isError := containerToolText(t, content)
	if isError || text != "line one\nline two\n" {
		t.Fatalf("text = %q isError=%v", text, isError)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	want, _ := container.LogsCommand(container.BackendDocker, "x'; rm -rf / #", 50)
	if reqs[0].Command[0] != want {
		t.Fatalf("command = %q, want %q", reqs[0].Command[0], want)
	}
	if !reqs[0].Tail {
		t.Fatal("logs must ask for the tail when the byte cap is hit")
	}
}

func TestContainerImagesMCP(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec,
			Stdout: "3f8a1b2c9d0e\tnginx:1.25\t187MB\n", ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_images",
		json.RawMessage(`{"host":"prod","backend":"podman"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["ok"] != true || out["count"].(float64) != 1 || out["backend"] != "podman" {
		t.Fatalf("result = %v", out)
	}
	images := out["images"].([]any)
	first := images[0].(map[string]any)
	if first["repo_tag"] != "nginx:1.25" || first["size"] != "187MB" {
		t.Fatalf("image = %v", first)
	}
}

// A remote exit code is not a tool success: the daemon's own response is
// rendered so the caller keeps error code / exit code.
func TestContainerMCPRemoteFailure(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: proto.OpExec, ExitCode: &code,
			Stderr: "Cannot connect to the Docker daemon"}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{"host":"prod","backend":"docker"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, _ := containerToolResult(t, content)
	if out["ok"] != true {
		t.Fatalf("the rendered daemon response must carry the exit code: %v", out)
	}
	if ec, _ := out["exit_code"].(float64); ec != 1 {
		t.Fatalf("exit_code = %v", out["exit_code"])
	}
}

func TestContainerMCPMalformedOutput(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "id\tname\tnginx:1.25\n", ExitCode: &code}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_list",
		json.RawMessage(`{"host":"prod","backend":"docker"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if !isError || out["ok"] != false {
		t.Fatalf("a short line must be an error result: %v (isError=%v)", out, isError)
	}
	msg, _ := out["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "nginx:1.25") {
		t.Fatalf("error lost the raw line: %q", msg)
	}
}
