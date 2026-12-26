package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const mcpWriteListFixture = "3f8a1b2c9d0e\tweb\tdocker.io/nginx:1.25\trunning\tUp 2 hours\t0.0.0.0:80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n"

func mcpExecOK(stdout string) proto.Response {
	code := 0
	return proto.Response{OK: true, Action: proto.OpExec, Stdout: stdout, ExitCode: &code}
}

// A write tool without confirm is a plan: one read-only guard list, no
// approval asked, the write command never sent.
func TestContainerWriteMCPDryRun(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return mcpExecOK("have:docker\n")
		}
		return mcpExecOK(mcpWriteListFixture)
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callContainerTool(context.Background(), "ssh_container_restart",
		json.RawMessage(`{"host":"prod","name":"web"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v rerr=%+v", handled, rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError {
		t.Fatalf("unexpected error result: %v", out)
	}
	if out["dry_run"] != true || out["found"] != true || out["state"] != "running" {
		t.Fatalf("result = %v", out)
	}
	if out["command"] != "docker restart 'web'" {
		t.Fatalf("command = %v", out["command"])
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (probe + guard list)", reqs)
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("a plan must not force approval: %+v", r)
		}
		if strings.Contains(strings.Join(r.Command, " "), "restart") {
			t.Fatalf("the restart command was sent on a plan: %+v", r)
		}
		if r.Source != proto.SourceMCP || r.Tool != "ssh_container_restart" {
			t.Fatalf("labels = %+v", r)
		}
	}
}

// confirm=true + dry_run=false sends exactly the command with RequireApproval.
func TestContainerWriteMCPExecuteCarriesRequireApproval(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "web\n", ExitCode: &code, Approval: "approved"}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_stop",
		json.RawMessage(`{"host":"prod","name":"web","backend":"docker","confirm":true,"dry_run":false}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["dry_run"] != false || out["approval"] != "approved" {
		t.Fatalf("result = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	r := reqs[0]
	if !r.RequireApproval {
		t.Fatal("a real container write must carry RequireApproval")
	}
	if r.Command[0] != "docker stop 'web'" {
		t.Fatalf("command = %q", r.Command[0])
	}
	if r.Source != proto.SourceMCP || r.Tool != "ssh_container_stop" {
		t.Fatalf("labels = %+v", r)
	}
}

// A denied approval is rendered as the daemon's own error with its code.
func TestContainerWriteMCPApprovalDenied(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: proto.OpExec, Host: req.Host, Approval: "denied",
			Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: "the user denied this action"},
		}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_rm",
		json.RawMessage(`{"host":"prod","name":"db","backend":"docker","confirm":true,"dry_run":false}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, _ := containerToolResult(t, content)
	errObj, _ := out["error"].(map[string]any)
	if errObj == nil || errObj["code"] != proto.ErrApprovalDenied {
		t.Fatalf("result = %v", out)
	}
}

func TestContainerWriteMCPNeedsBothConfirmAndDryRunFalse(t *testing.T) {
	for _, args := range []string{
		`{"host":"prod","name":"web","backend":"docker","confirm":true}`,
		`{"host":"prod","name":"web","backend":"docker","confirm":true,"dry_run":true}`,
		`{"host":"prod","name":"web","backend":"docker","dry_run":false}`,
	} {
		ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
			return mcpExecOK(mcpWriteListFixture)
		})
		s := New(Config{Endpoint: ep})
		content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_restart", json.RawMessage(args))
		if rerr != nil {
			t.Fatalf("%s: rerr=%+v", args, rerr)
		}
		out, isError := containerToolResult(t, content)
		if isError || out["dry_run"] != true {
			t.Fatalf("%s: result = %v", args, out)
		}
		for _, r := range requests() {
			if r.RequireApproval || strings.Contains(strings.Join(r.Command, " "), "restart") {
				t.Fatalf("%s: a plan must not run the command: %+v", args, r)
			}
		}
	}
}

// The reference is validated before any request is sent.
func TestContainerWriteMCPRefusesInjectedName(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent for an invalid name: %+v", req)
		return mcpExecOK("")
	})
	s := New(Config{Endpoint: ep})
	for _, name := range []string{"x'; rm -rf / #", "-f", "web; reboot", "$(id)", "a b", ""} {
		args, _ := json.Marshal(map[string]any{"host": "prod", "name": name, "backend": "docker", "confirm": true, "dry_run": false})
		content, rerr, _ := s.callContainerTool(context.Background(), "ssh_container_restart", json.RawMessage(args))
		if rerr != nil {
			t.Fatalf("%q: rerr=%+v", name, rerr)
		}
		if _, isError := containerToolResult(t, content); !isError {
			t.Fatalf("%q must be a usage error", name)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestK8sGetMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("NAME   READY   STATUS\nweb    1/1     Running\n")
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_k8s_get",
		json.RawMessage(`{"host":"prod","resource":"pods","kubeconfig":"/root/.kube/config"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	text, isError := containerToolText(t, content)
	if isError || !strings.Contains(text, "web    1/1     Running") {
		t.Fatalf("text = %q isError=%v", text, isError)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "kubectl get pods -A --kubeconfig '/root/.kube/config'" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if reqs[0].Tool != "ssh_k8s_get" || reqs[0].Source != proto.SourceMCP || reqs[0].RequireApproval {
		t.Fatalf("labels = %+v", reqs[0])
	}

	// secrets and kubeconfig content are refused before anything is sent.
	before := len(requests())
	content, _, _ = s.callContainerTool(context.Background(), "ssh_k8s_get", json.RawMessage(`{"host":"prod","resource":"secrets"}`))
	if _, isError := containerToolResult(t, content); !isError {
		t.Fatal("secrets must be refused")
	}
	content, _, _ = s.callContainerTool(context.Background(), "ssh_k8s_get",
		json.RawMessage(`{"host":"prod","resource":"pods","kubeconfig":"apiVersion: v1\nkind: Config"}`))
	if _, isError := containerToolResult(t, content); !isError {
		t.Fatal("kubeconfig content must be refused")
	}
	if got := len(requests()); got != before {
		t.Fatalf("refused calls still sent %d requests", got-before)
	}
}
