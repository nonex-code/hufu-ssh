package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const mcpComposeLS = "NAME   STATUS      CONFIG FILES\nweb    running(2)  /srv/web/compose.yaml\n"

func TestComposeLSMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return mcpExecOK("have:docker\n")
		}
		return mcpExecOK(mcpComposeLS)
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callContainerTool(context.Background(), "ssh_compose_ls", json.RawMessage(`{"host":"prod"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v rerr=%+v", handled, rerr)
	}
	text, isError := containerToolText(t, content)
	if isError || !strings.Contains(text, "web    running(2)") {
		t.Fatalf("text = %q isError=%v", text, isError)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (probe + ls)", reqs)
	}
	if reqs[1].Command[0] != "docker compose ls 2>/dev/null || docker-compose ls" {
		t.Fatalf("command = %q", reqs[1].Command[0])
	}
	if reqs[1].RequireApproval || reqs[1].Tool != "ssh_compose_ls" || reqs[1].Source != proto.SourceMCP {
		t.Fatalf("request = %+v", reqs[1])
	}
}

func TestComposeLogsMCP(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("log line\n")
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_compose_logs",
		json.RawMessage(`{"host":"prod","backend":"docker","project":"web","tail":30}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	if text, isError := containerToolText(t, content); isError || text != "log line\n" {
		t.Fatalf("text = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "docker compose -p 'web' logs --tail 30 2>/dev/null || docker-compose -p 'web' logs --tail 30" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if !reqs[0].Tail || reqs[0].RequireApproval {
		t.Fatalf("request = %+v", reqs[0])
	}
}

// Without confirm a compose write is a plan: one read-only compose ls guard,
// no approval, the verb never sent.
func TestComposeUpMCPDryRun(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK(mcpComposeLS)
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_compose_up",
		json.RawMessage(`{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","dry_run":false}`))
	if rerr != nil {
		t.Fatalf("rerr=%+v", rerr)
	}
	out, isError := containerToolResult(t, content)
	if isError || out["dry_run"] != true || out["found"] != true {
		t.Fatalf("result = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (the guard only)", reqs)
	}
	if reqs[0].RequireApproval {
		t.Fatal("a plan must not force an approval")
	}
	if reqs[0].Command[0] != "docker compose ls 2>/dev/null || docker-compose ls" {
		t.Fatalf("guard command = %q", reqs[0].Command[0])
	}
}

func TestComposeDownMCPExecute(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "removed\n", ExitCode: &code, Approval: "approved"}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, _ := s.callContainerTool(context.Background(), "ssh_compose_down",
		json.RawMessage(`{"host":"prod","backend":"docker","project":"web","confirm":true,"dry_run":false}`))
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
		t.Fatal("a real compose write must carry RequireApproval")
	}
	if reqs[0].Command[0] != "docker compose -p 'web' down 2>/dev/null || docker-compose -p 'web' down" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
}

func TestComposeMCPRefusesBadProjectAndMissingDir(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return mcpExecOK("")
	})
	s := New(Config{Endpoint: ep})
	for _, tc := range []struct{ name, args string }{
		{"ssh_compose_down", `{"host":"prod","backend":"docker","project":"web;id","confirm":true,"dry_run":false}`},
		{"ssh_compose_down", `{"host":"prod","backend":"docker","project":"Web","confirm":true,"dry_run":false}`},
		{"ssh_compose_up", `{"host":"prod","backend":"docker","project":"web","confirm":true,"dry_run":false}`},
		{"ssh_compose_restart", `{"host":"prod","backend":"docker","project":""}`},
	} {
		content, rerr, _ := s.callContainerTool(context.Background(), tc.name, json.RawMessage(tc.args))
		if rerr != nil {
			t.Fatalf("%s: rerr=%+v", tc.name, rerr)
		}
		if _, isError := containerToolResult(t, content); !isError {
			t.Fatalf("%s %s must be a usage error", tc.name, tc.args)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}
