package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const composeLSFixture = "NAME   STATUS      CONFIG FILES\nweb    running(2)  /srv/web/compose.yaml\n"

func TestComposeLSTool(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return execOK("have:docker\n")
		}
		return execOK(composeLSFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&composeCallable{ep: ep, name: "ssh_compose_ls", action: "ls"}).Run(ctx, nil, `{"host":"prod"}`)
	if err != nil {
		t.Fatalf("ssh_compose_ls: %v", err)
	}
	if !strings.Contains(text, "web    running(2)") {
		t.Fatalf("output = %q", text)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (probe + ls)", reqs)
	}
	if reqs[1].Command[0] != "docker compose ls 2>/dev/null || docker-compose ls" {
		t.Fatalf("command = %q", reqs[1].Command[0])
	}
	if reqs[1].RequireApproval || reqs[1].Tool != "ssh_compose_ls" {
		t.Fatalf("request = %+v", reqs[1])
	}
}

func TestComposeLogsTail(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("log line\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := (&composeCallable{ep: ep, name: "ssh_compose_logs", action: "logs"}).Run(ctx, nil,
		`{"host":"prod","backend":"docker","project":"web","tail":30}`); err != nil {
		t.Fatalf("ssh_compose_logs: %v", err)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "docker compose -p 'web' logs --tail 30 2>/dev/null || docker-compose -p 'web' logs --tail 30" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if !reqs[0].Tail || reqs[0].MaxBytes != containerLogMaxBytes {
		t.Fatalf("log read must keep the tail: %+v", reqs[0])
	}
}

// A compose write without confirm is a plan: one read-only compose ls guard,
// no approval, the verb never sent.
func TestComposeUpDryRunIsPlanOnly(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(composeLSFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&composeCallable{ep: ep, name: "ssh_compose_up", action: "up"}).Run(ctx, nil,
		`{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","dry_run":false}`)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if out["dry_run"] != true || out["found"] != true {
		t.Fatalf("result = %v", out)
	}
	wantCmd := "cd '/srv/web' && docker compose -p 'web' up -d 2>/dev/null || docker-compose -p 'web' up -d"
	if out["command"] != wantCmd {
		t.Fatalf("command = %v", out["command"])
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

func TestComposeUpConfirmCarriesRequireApproval(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "Started web\n", ExitCode: &code, Approval: "approved"}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&composeCallable{ep: ep, name: "ssh_compose_down", action: "down"}).Run(ctx, nil,
		`{"host":"prod","backend":"docker","project":"web","confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["dry_run"] != false || out["approval"] != "approved" {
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
	if reqs[0].Tool != "ssh_compose_down" || reqs[0].Source != proto.SourceAI {
		t.Fatalf("labels = %+v", reqs[0])
	}
}

func TestComposeNeedsBothConfirmAndDryRunFalse(t *testing.T) {
	for _, args := range []string{
		`{"host":"prod","backend":"docker","project":"web","confirm":true}`,
		`{"host":"prod","backend":"docker","project":"web","confirm":true,"dry_run":true}`,
		`{"host":"prod","backend":"docker","project":"web","dry_run":false}`,
	} {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
			return execOK(composeLSFixture)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		text, err := (&composeCallable{ep: ep, name: "ssh_compose_restart", action: "restart"}).Run(ctx, nil, args)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if out["dry_run"] != true {
			t.Fatalf("%s: dry_run = %v, want true", args, out["dry_run"])
		}
		for _, r := range requests() {
			if r.RequireApproval || strings.Contains(r.Command[0], "restart") {
				t.Fatalf("%s: a plan must not run the verb: %+v", args, r)
			}
		}
	}
}

func TestComposeRefusesBadProjectAndMissingDir(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return execOK("")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, args := range []string{
		`{"host":"prod","backend":"docker","project":"web;id","confirm":true,"dry_run":false}`,
		`{"host":"prod","backend":"docker","project":"Web","confirm":true,"dry_run":false}`,
		`{"host":"prod","backend":"docker","project":"","dry_run":true}`,
	} {
		if _, err := (&composeCallable{ep: ep, name: "ssh_compose_down", action: "down"}).Run(ctx, nil, args); err == nil {
			t.Errorf("down %s must be refused", args)
		}
		if _, err := (&composeCallable{ep: ep, name: "ssh_compose_up", action: "up"}).Run(ctx, nil, args); err == nil {
			t.Errorf("up %s must be refused", args)
		}
	}
	// up additionally needs dir: without it compose cannot find the compose file.
	if _, err := (&composeCallable{ep: ep, name: "ssh_compose_up", action: "up"}).Run(ctx, nil,
		`{"host":"prod","backend":"docker","project":"web","confirm":true,"dry_run":false}`); err == nil {
		t.Error("compose up without dir must be refused")
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestComposeToolRegisterNames(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range containerToolProvider(ipc.Endpoint{}) {
		if cc, ok := c.(*composeCallable); ok {
			seen[cc.Name()] = true
		}
	}
	for _, want := range []string{
		"ssh_compose_ls", "ssh_compose_ps", "ssh_compose_logs",
		"ssh_compose_up", "ssh_compose_down", "ssh_compose_restart",
	} {
		if !seen[want] {
			t.Errorf("missing compose tool %q", want)
		}
	}
	if len(seen) != 6 {
		t.Fatalf("compose tools = %v", seen)
	}
	// The write tools must not borrow #3's ssh_safe_ prefix.
	for name := range seen {
		if strings.HasPrefix(name, "ssh_safe_") {
			t.Errorf("%q must not use the ssh_safe_ prefix", name)
		}
	}
}
