package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const writeListFixture = "3f8a1b2c9d0e\tweb\tdocker.io/nginx:1.25\trunning\tUp 2 hours\t0.0.0.0:80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n" +
	"9a8b7c6d5e4f\tdb\tpostgres:16\texited\tExited (0) 3 hours ago\t\t2024-04-30 08:00:00 +0000 UTC\n"

// containerWriteTool returns the write callable the provider registers.
func containerWriteTool(t *testing.T, ep ipc.Endpoint, name string) *containerWriteCallable {
	t.Helper()
	for _, c := range containerToolProvider(ep) {
		if w, ok := c.(*containerWriteCallable); ok && w.Name() == name {
			return w
		}
	}
	t.Fatalf("no such write tool %q", name)
	return nil
}

func TestContainerWriteDryRunIsPlanOnly(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return execOK("have:docker\n")
		}
		return execOK(writeListFixture)
	})
	w := containerWriteTool(t, ep, "ssh_container_restart")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","name":"web","dry_run":false}`)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if out["dry_run"] != true || out["ok"] != true || out["found"] != true {
		t.Fatalf("result = %v", out)
	}
	if out["state"] != "running" || out["status"] != "Up 2 hours" {
		t.Fatalf("guard state = %v / %v", out["state"], out["status"])
	}
	if out["command"] != "docker restart 'web'" {
		t.Fatalf("command = %v", out["command"])
	}
	plan, _ := out["plan"].([]any)
	if len(plan) == 0 || plan[0] != "docker restart 'web'" {
		t.Fatalf("plan = %v", plan)
	}
	if !strings.Contains(text, "confirm=true") {
		t.Fatalf("the note must say how to execute: %s", text)
	}

	// dry_run=false without confirm must still be a plan, and the real
	// command must never have been sent.
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (want probe + guard list only)", reqs)
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("the plan path must not force an approval: %+v", r)
		}
		if strings.Contains(strings.Join(r.Command, " "), "restart") {
			t.Fatalf("the restart command was sent on a dry run: %+v", r)
		}
		if r.Source != proto.SourceAI || r.Tool != "ssh_container_restart" {
			t.Fatalf("request labels = %+v", r)
		}
	}
}

// confirm=true with dry_run still true (or omitted) is a plan; only
// confirm=true AND dry_run=false executes.
func TestContainerWriteNeedsBothConfirmAndDryRunFalse(t *testing.T) {
	for _, args := range []string{
		`{"host":"prod","name":"web","confirm":true,"backend":"docker"}`,
		`{"host":"prod","name":"web","confirm":true,"dry_run":true,"backend":"docker"}`,
		`{"host":"prod","name":"web","dry_run":false,"backend":"docker"}`,
		`{"host":"prod","name":"web","backend":"docker"}`,
	} {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
			return execOK(writeListFixture)
		})
		w := containerWriteTool(t, ep, "ssh_container_restart")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		text, err := w.Run(ctx, nil, args)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatalf("not JSON: %v", err)
		}
		if out["dry_run"] != true {
			t.Fatalf("%s: dry_run = %v, want true", args, out["dry_run"])
		}
		for _, r := range requests() {
			if r.RequireApproval {
				t.Fatalf("%s: an approval was asked on a plan: %+v", args, r)
			}
			if strings.Contains(strings.Join(r.Command, " "), "restart") {
				t.Fatalf("%s: the restart command ran: %+v", args, r)
			}
		}
	}
}

// confirm=true + dry_run=false sends exactly the command with RequireApproval.
func TestContainerWriteExecuteCarriesRequireApproval(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "web\n", ExitCode: &code, Approval: "approved"}
	})
	w := containerWriteTool(t, ep, "ssh_container_restart")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","name":"web","backend":"docker","confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if out["dry_run"] != false || out["approval"] != "approved" || out["exit_code"].(float64) != 0 {
		t.Fatalf("result = %v", out)
	}
	if out["output"] != "web\n" {
		t.Fatalf("output = %v", out["output"])
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (the execute path sends only the command)", reqs)
	}
	r := reqs[0]
	if !r.RequireApproval {
		t.Fatal("a real container write must carry RequireApproval")
	}
	if r.Command[0] != "docker restart 'web'" {
		t.Fatalf("command = %q", r.Command[0])
	}
	if r.Source != proto.SourceAI || r.Tool != "ssh_container_restart" {
		t.Fatalf("labels = %+v", r)
	}
}

// A denied approval comes back as a daemon error (approval_denied) and the
// tool surfaces it as an error, not as a silent success.
func TestContainerWriteSurfacesApprovalDenied(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: proto.OpExec, Host: req.Host, Approval: "denied",
			Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: "the user denied this action"},
		}
	})
	w := containerWriteTool(t, ep, "ssh_container_rm")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := w.Run(ctx, nil, `{"host":"prod","name":"db","backend":"docker","confirm":true,"dry_run":false}`)
	if err == nil {
		t.Fatal("a denied approval must be an error")
	}
	if !strings.Contains(err.Error(), "denied") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "ssh_container_rm") {
		t.Fatalf("error lost the tool name: %v", err)
	}
}

// The four actions build their own command and never carry -f for rm.
func TestContainerWriteActionsBuildCommands(t *testing.T) {
	cases := map[string]string{
		"ssh_container_start":   "docker start 'web'",
		"ssh_container_stop":    "docker stop 'web'",
		"ssh_container_restart": "docker restart 'web'",
		"ssh_container_rm":      "docker rm 'web'",
	}
	for tool, want := range cases {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Action: proto.OpExec, Stdout: "web\n", ExitCode: &code, Approval: "approved"}
		})
		w := containerWriteTool(t, ep, tool)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := w.Run(ctx, nil, `{"host":"prod","name":"web","backend":"podman","confirm":true,"dry_run":false}`); err != nil {
			cancel()
			t.Fatalf("%s: %v", tool, err)
		}
		cancel()
		reqs := requests()
		if len(reqs) != 1 {
			t.Fatalf("%s: requests = %+v", tool, reqs)
		}
		got := strings.Replace(reqs[0].Command[0], "podman ", "docker ", 1)
		if got != want {
			t.Fatalf("%s: command = %q, want %q", tool, got, want)
		}
		if tool == "ssh_container_rm" && strings.Contains(reqs[0].Command[0], " -f") {
			t.Fatalf("rm must not force: %q", reqs[0].Command[0])
		}
		if reqs[0].Tool != tool {
			t.Fatalf("%s: tool label = %q", tool, reqs[0].Tool)
		}
	}
}

// A hostile container reference is refused before any command is built: no
// request leaves the process.
func TestContainerWriteRefusesInjectedName(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent for an invalid name: %+v", req)
		return execOK("")
	})
	w := containerWriteTool(t, ep, "ssh_container_restart")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, name := range []string{"x'; rm -rf / #", "-f", "web; reboot", "$(id)", "a b", ""} {
		args, _ := json.Marshal(map[string]any{"host": "prod", "name": name, "confirm": true, "dry_run": false, "backend": "docker"})
		if _, err := w.Run(ctx, nil, string(args)); err == nil {
			t.Errorf("name %q must be refused", name)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

// The plan reports a missing container instead of pretending it exists.
func TestContainerWritePlanReportsMissingContainer(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(writeListFixture)
	})
	w := containerWriteTool(t, ep, "ssh_container_start")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","name":"ghost","backend":"docker"}`)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["found"] != false {
		t.Fatalf("found = %v", out["found"])
	}
	plan, _ := json.Marshal(out["plan"])
	if !strings.Contains(string(plan), "没有找到") {
		t.Fatalf("plan = %s", plan)
	}
}

// A host with no backend refuses a write instead of pretending to plan one.
func TestContainerWriteWithoutBackend(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("")
	})
	w := containerWriteTool(t, ep, "ssh_container_stop")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := w.Run(ctx, nil, `{"host":"prod","name":"web","confirm":true,"dry_run":false}`); err == nil {
		t.Fatal("a host with no backend must fail")
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("only the probe may run: %+v", reqs)
	}
	if reqs[0].Command[0] != container.ProbeCommand() {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
}

func TestK8sGetTool(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("NAME   READY   STATUS    RESTARTS   AGE\nweb    1/1     Running   0          2d\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshK8sGetCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","resource":"pods"}`)
	if err != nil {
		t.Fatalf("ssh_k8s_get: %v", err)
	}
	if !strings.Contains(text, "web    1/1     Running") {
		t.Fatalf("output = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "kubectl get pods -A" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if reqs[0].Tool != "ssh_k8s_get" || reqs[0].Source != proto.SourceAI {
		t.Fatalf("labels = %+v", reqs[0])
	}
	if reqs[0].RequireApproval {
		t.Fatal("a read-only cluster get must not force approval")
	}
}

func TestK8sGetToolKubeconfigIsAPath(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("ok\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := (&sshK8sGetCallable{ep: ep}).Run(ctx, nil,
		`{"host":"prod","resource":"nodes","kubeconfig":"/root/.kube/config","namespace":"all"}`); err != nil {
		t.Fatalf("ssh_k8s_get: %v", err)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != "kubectl get nodes -A --kubeconfig '/root/.kube/config'" {
		t.Fatalf("requests = %+v", reqs)
	}

	// A kubeconfig *content* is refused before anything is sent.
	before := len(requests())
	content := "apiVersion: v1" + fmt.Sprintf("%c", '\n') + "kind: Config"
	args, _ := json.Marshal(map[string]any{"host": "prod", "resource": "pods", "kubeconfig": content})
	if _, err := (&sshK8sGetCallable{ep: ep}).Run(ctx, nil, string(args)); err == nil {
		t.Fatal("kubeconfig content must be refused")
	}
	if _, err := (&sshK8sGetCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","resource":"secrets"}`); err == nil {
		t.Fatal("secrets must not be readable")
	}
	if got := len(requests()); got != before {
		t.Fatalf("refused calls still sent %d requests", got-before)
	}
}

func TestContainerWriteToolDescriptionsSayWhoApproves(t *testing.T) {
	ep := ipc.Endpoint{}
	for _, c := range containerToolProvider(ep) {
		w, ok := c.(*containerWriteCallable)
		if !ok {
			continue
		}
		d := w.Description()
		for _, want := range []string{"confirm=true", "dry_run=false", "审批"} {
			if !strings.Contains(d, want) {
				t.Errorf("%s description misses %q: %s", w.Name(), want, d)
			}
		}
		// The tool names must not borrow #3's ssh_safe_* prefix.
		if strings.HasPrefix(w.Name(), "ssh_safe_") {
			t.Errorf("tool %q must not use the ssh_safe_ prefix", w.Name())
		}
	}
}
