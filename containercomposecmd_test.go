package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const cliComposeLS = "NAME   STATUS      CONFIG FILES\nweb    running(2)  /srv/web/compose.yaml\n"

func TestContainerComposeUsage(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler(""))
	for _, args := range [][]string{
		{"container", "compose"},
		{"container", "compose", "pause", "prod"},
		{"container", "compose", "ps", "prod"},
		{"container", "compose", "logs", "prod"},
		{"container", "compose", "up", "prod", "web"},                     // up needs --dir
		{"container", "compose", "down", "prod", "Web"},                   // bad project name
		{"container", "compose", "down", "prod", "web;id"},                // injection
		{"container", "compose", "ls", "prod", "extra"},                   // one positional
		{"container", "compose", "down", "prod", "web", "--confirm", "x"}, // extra positional
	} {
		code, out := captureStdout(t, func() int {
			return run(append(args, "--endpoint", ep.Addr))
		})
		resp := containerCLIResp(t, out)
		if code == 0 || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Fatalf("%v: exit=%d response=%+v", args, code, resp)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestContainerComposeLSCLI(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "have:docker\n", ExitCode: &code}
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: cliComposeLS, ExitCode: &code}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "compose", "ls", "prod", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	resp := containerCLIResp(t, out)
	if !resp.OK || !strings.Contains(resp.Stdout, "web    running(2)") {
		t.Fatalf("response = %+v", resp)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (probe + ls)", reqs)
	}
	if reqs[1].Command[0] != "docker compose ls 2>/dev/null || docker-compose ls" {
		t.Fatalf("command = %q", reqs[1].Command[0])
	}
	if reqs[1].RequireApproval {
		t.Fatalf("request = %+v", reqs[1])
	}
}

func TestContainerComposeLogsCLI(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("line\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "compose", "logs", "prod", "web", "--tail", "30", "--backend", "docker", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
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

// Without --confirm a compose write is a plan: one read-only compose ls
// guard, no approval, the verb never sent.
func TestContainerComposeUpCLIDryRun(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler(cliComposeLS))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "compose", "up", "prod", "web", "--dir", "/srv/web", "--backend", "docker", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got["dry_run"] != true || got["found"] != true {
		t.Fatalf("result = %v", got)
	}
	wantCmd := "cd '/srv/web' && docker compose -p 'web' up -d 2>/dev/null || docker-compose -p 'web' up -d"
	if got["command"] != wantCmd {
		t.Fatalf("command = %v, want %q", got["command"], wantCmd)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (the guard only)", reqs)
	}
	if reqs[0].RequireApproval {
		t.Fatalf("a plan must not force an approval: %+v", reqs[0])
	}
	if reqs[0].Command[0] != "docker compose ls 2>/dev/null || docker-compose ls" {
		t.Fatalf("guard command = %q", reqs[0].Command[0])
	}
}

func TestContainerComposeDownCLIConfirm(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "removed\n", ExitCode: &code, Approval: "approved"}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "compose", "down", "prod", "web", "--backend", "docker", "--confirm", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got["dry_run"] != false || got["approval"] != "approved" {
		t.Fatalf("result = %v", got)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if !reqs[0].RequireApproval {
		t.Fatal("--confirm must send RequireApproval so a human approves it")
	}
	if reqs[0].Command[0] != "docker compose -p 'web' down 2>/dev/null || docker-compose -p 'web' down" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
}

// A denied approval keeps the daemon's envelope and exits 5.
func TestContainerComposeCLIApprovalDeniedExits5(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: req.Op, Host: req.Host, Approval: "denied",
			Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: "the user denied this action"},
		}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "compose", "restart", "prod", "web", "--backend", "docker", "--confirm", "--endpoint", ep.Addr})
	})
	if code != proto.ExitBlocked {
		t.Fatalf("exit = %d, want ExitBlocked (%d); out = %s", code, proto.ExitBlocked, out)
	}
	resp := containerCLIResp(t, out)
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied {
		t.Fatalf("response = %+v", resp)
	}
}
