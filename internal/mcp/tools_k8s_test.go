package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestK8sLogsMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("line a\nline b\n")
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callContainerTool(context.Background(), "ssh_k8s_logs",
		json.RawMessage(`{"host":"prod","pod":"web-1","namespace":"default","container":"app","tail":50}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v rerr=%+v", handled, rerr)
	}
	text, isError := containerToolText(t, content)
	if isError || text != "line a\nline b\n" {
		t.Fatalf("text = %q isError=%v", text, isError)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "kubectl logs 'web-1' -c 'app' --tail 50 -n 'default'" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if !reqs[0].Tail || reqs[0].RequireApproval {
		t.Fatalf("request = %+v", reqs[0])
	}
}

func TestK8sDescribeMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("Name: web-1\n")
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_k8s_describe",
		json.RawMessage(`{"host":"prod","resource":"pods","name":"web-1"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	if text, isError := containerToolText(t, content); isError || !strings.Contains(text, "Name: web-1") {
		t.Fatalf("text = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != "kubectl describe pods 'web-1'" {
		t.Fatalf("requests = %+v", reqs)
	}
}

// A cluster write without confirm is a plan: one read-only guard get, no
// approval, the verb never sent.
func TestK8sWriteMCPDryRun(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("NAME   READY\nweb    2/2\n")
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_k8s_scale",
		json.RawMessage(`{"host":"prod","resource":"deployments","name":"web","namespace":"default","replicas":3,"dry_run":false}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["dry_run"] != true || out["found"] != true {
		t.Fatalf("result = %v", out)
	}
	if out["command"] != "kubectl scale deployments/web --replicas=3 -n 'default'" {
		t.Fatalf("command = %v", out["command"])
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (the guard only)", reqs)
	}
	if reqs[0].RequireApproval || reqs[0].Command[0] != "kubectl get deployments -n 'default' 'web'" {
		t.Fatalf("guard request = %+v", reqs[0])
	}
}

// A guard that exits non-zero is an answer (found=false), not an error.
func TestK8sWriteMCPGuardNotFound(t *testing.T) {
	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: proto.OpExec, ExitCode: &code,
			Stderr: `Error from server (NotFound): deployments.apps "ghost" not found`}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_k8s_delete",
		json.RawMessage(`{"host":"prod","resource":"deployments","name":"ghost","namespace":"default"}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["found"] != false || out["dry_run"] != true {
		t.Fatalf("result = %v (isError=%v)", out, isError)
	}
	if !strings.Contains(out["guard_output"].(string), "NotFound") {
		t.Fatalf("guard output = %v", out["guard_output"])
	}
}

func TestK8sWriteMCPExecuteCarriesRequireApproval(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "deployment.apps/web restarted\n",
			ExitCode: &code, Approval: "approved"}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_k8s_rollout_restart",
		json.RawMessage(`{"host":"prod","resource":"deployments","name":"web","confirm":true,"dry_run":false}`))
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
	if !reqs[0].RequireApproval {
		t.Fatal("a real cluster write must carry RequireApproval")
	}
	if reqs[0].Command[0] != "kubectl rollout restart deployments/web" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if reqs[0].Tool != "ssh_k8s_rollout_restart" || reqs[0].Source != proto.SourceMCP {
		t.Fatalf("labels = %+v", reqs[0])
	}
}

func TestK8sWriteMCPRefusesDangerousTargets(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return mcpExecOK("")
	})
	s := New(Config{Endpoint: ep})
	for _, tc := range []struct{ name, args string }{
		{"ssh_k8s_delete", `{"host":"prod","resource":"namespaces","name":"prod","confirm":true,"dry_run":false}`},
		{"ssh_k8s_delete", `{"host":"prod","resource":"nodes","name":"node-1","confirm":true,"dry_run":false}`},
		{"ssh_k8s_delete", `{"host":"prod","resource":"secrets","name":"s","confirm":true,"dry_run":false}`},
		{"ssh_k8s_delete", `{"host":"prod","resource":"pods","name":"","confirm":true,"dry_run":false}`},
		{"ssh_k8s_scale", `{"host":"prod","resource":"pods","name":"web","replicas":2,"confirm":true,"dry_run":false}`},
		{"ssh_k8s_logs", `{"host":"prod","pod":"web;id"}`},
		{"ssh_k8s_logs", `{"host":"prod","pod":"web","kubeconfig":"apiVersion: v1"}`},
	} {
		content, rerr, _ := s.callContainerTool(context.Background(), tc.name, json.RawMessage(tc.args))
		if rerr != nil {
			t.Fatalf("%s %s: rerr=%+v", tc.name, tc.args, rerr)
		}
		if _, isError := containerToolResult(t, content); !isError {
			t.Fatalf("%s %s must be a usage error", tc.name, tc.args)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}
