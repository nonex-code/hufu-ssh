package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func containerCLIResp(t *testing.T, out string) proto.Response {
	t.Helper()
	var resp proto.Response
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	return resp
}

func TestContainerUsageIsOneJSONObject(t *testing.T) {
	for _, args := range [][]string{
		{"container"},
		{"container", "ps"},
		{"container", "logs", "prod"},
		{"container", "images"},
		{"container", "start", "prod"},
		{"container", "rm", "prod"},
		{"container", "k8s"},
		{"container", "k8s", "get", "prod"},
		{"container", "ps", "prod", "--nope"},
		// A read-only flag on a write action and the other way round are
		// usage errors, not silently ignored.
		{"container", "start", "prod", "web", "--tail", "5"},
		{"container", "rm", "prod", "web", "--all"},
		{"container", "ps", "prod", "--confirm"},
		{"container", "logs", "prod", "web", "--dry-run"},
	} {
		code, out := captureStdout(t, func() int { return run(args) })
		resp := containerCLIResp(t, out)
		if code == 0 {
			t.Fatalf("%v must fail, got exit 0", args)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Fatalf("%v response = %+v", args, resp)
		}
	}
}

// ps runs probe + list; the probe picks podman when docker is absent and the
// list command is exactly the one internal/container builds.
func TestContainerPsProbesThenLists(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "have:podman\n", ExitCode: &code}
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "row\tone\n", ExitCode: &code}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "ps", "prod", "--all", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	resp := containerCLIResp(t, out)
	if !resp.OK || resp.Stdout != "row\tone\n" {
		t.Fatalf("response = %+v", resp)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (want probe + list)", reqs)
	}
	if reqs[0].Command[0] != container.ProbeCommand() || reqs[0].Source != proto.SourceCLI {
		t.Fatalf("probe request = %+v", reqs[0])
	}
	want, _ := container.ListCommand(container.BackendPodman, true)
	if reqs[1].Command[0] != want || reqs[1].Source != proto.SourceCLI || reqs[1].Op != proto.OpExec {
		t.Fatalf("list request = %+v, want command %q", reqs[1], want)
	}
}

// An explicit --backend skips the probe entirely.
func TestContainerBackendSkipsProbe(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("3f8a1b2c\tnginx:1.25\t187MB\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "images", "prod", "--backend", "docker", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (no probe expected)", reqs)
	}
	want, _ := container.ImagesCommand(container.BackendDocker)
	if reqs[0].Command[0] != want {
		t.Fatalf("command = %q, want %q", reqs[0].Command[0], want)
	}
}

// No backend at all: no list request is sent, the answer is ok with the hint
// on stderr, and the exit code is 0.
func TestContainerNoBackendIsOk(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler(""))
	code, stdout, stderr := captureRun(t, func() int {
		return run([]string{"container", "ps", "prod", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	resp := containerCLIResp(t, stdout)
	if !resp.OK || resp.Stdout != "" || resp.Error != nil {
		t.Fatalf("response = %+v", resp)
	}
	if resp.ExitCode == nil || *resp.ExitCode != 0 {
		t.Fatalf("exit_code = %v", resp.ExitCode)
	}
	if !strings.Contains(resp.Stderr, "no docker") {
		t.Fatalf("stderr hint missing: %q", resp.Stderr)
	}
	if reqs := requests(); len(reqs) != 1 {
		t.Fatalf("only the probe should run, got %+v", reqs)
	}
}

// kubectl alone is not used for ps in M1 and the hint says so.
func TestContainerKubectlOnlyHint(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "have:kubectl\n", ExitCode: &code}
	})
	code, stdout, _ := captureRun(t, func() int {
		return run([]string{"container", "ps", "prod", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	resp := containerCLIResp(t, stdout)
	if !strings.Contains(resp.Stderr, "kubectl") {
		t.Fatalf("stderr hint = %q", resp.Stderr)
	}
	if reqs := requests(); len(reqs) != 1 {
		t.Fatalf("only the probe should run, got %+v", reqs)
	}
}

func TestContainerLogsEscapesName(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("line one\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "logs", "prod", "x'; rm -rf / #", "--tail", "20", "--backend", "docker", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	want, _ := container.LogsCommand(container.BackendDocker, "x'; rm -rf / #", 20)
	if reqs[0].Command[0] != want {
		t.Fatalf("command = %q, want %q", reqs[0].Command[0], want)
	}
	if !reqs[0].Tail {
		t.Fatal("logs must ask for the tail")
	}
}

// A remote failure keeps the daemon's exit code: a docker command that ran
// and failed gives ExitRemote, not a success.
func TestContainerRemoteFailureExitCode(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code,
			Stderr: "Cannot connect to the Docker daemon"}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "ps", "prod", "--backend", "docker", "--endpoint", ep.Addr})
	})
	if code != proto.ExitRemote {
		t.Fatalf("exit = %d, want ExitRemote (%d)", code, proto.ExitRemote)
	}
	resp := containerCLIResp(t, out)
	if resp.ExitCode == nil || *resp.ExitCode != 1 {
		t.Fatalf("response = %+v", resp)
	}
}

func TestContainerUnknownBackendIsUsage(t *testing.T) {
	ep, _ := safeCLIDaemon(t, okHandler(""))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "ps", "prod", "--backend", "nerdctl", "--endpoint", ep.Addr})
	})
	if code == 0 {
		t.Fatal("an unknown backend must fail")
	}
	resp := containerCLIResp(t, out)
	if resp.Error == nil || resp.Error.Code != proto.ErrUsage {
		t.Fatalf("response = %+v", resp)
	}
}

// --backend kubectl is a valid backend name but has no M1 command: it is an
// unsupported error, not a silently different command.
func TestContainerKubectlBackendUnsupported(t *testing.T) {
	ep, _ := safeCLIDaemon(t, okHandler(""))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "ps", "prod", "--backend", "kubectl", "--endpoint", ep.Addr})
	})
	if code == 0 {
		t.Fatal("--backend kubectl must fail in M1")
	}
	resp := containerCLIResp(t, out)
	if resp.Error == nil || resp.Error.Code != proto.ErrUnsupported {
		t.Fatalf("response = %+v", resp)
	}
}

const cliWriteListFixture = "3f8a1b2c9d0e\tweb\tdocker.io/nginx:1.25\tUp 2 hours\t0.0.0.0:80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n"

// Without --confirm a write action is a plan: one read-only guard list, no
// approval asked and the changing command never sent.
func TestContainerWriteCLIDryRunIsPlanOnly(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "have:docker\n", ExitCode: &code}
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: cliWriteListFixture, ExitCode: &code}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "restart", "prod", "web", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got["dry_run"] != true || got["found"] != true || got["command"] != "docker restart 'web'" {
		t.Fatalf("result = %v", got)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v (probe + guard list)", reqs)
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("a plan must not force an approval: %+v", r)
		}
		if strings.Contains(strings.Join(r.Command, " "), "restart") {
			t.Fatalf("the changing command ran on a plan: %+v", r)
		}
	}
}

// --confirm sends the real command with RequireApproval.
func TestContainerWriteCLIConfirmCarriesRequireApproval(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "web\n", ExitCode: &code, Approval: "approved"}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "start", "prod", "web", "--backend", "docker", "--confirm", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got["dry_run"] != false || got["approval"] != "approved" || got["command"] != "docker start 'web'" {
		t.Fatalf("result = %v", got)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	r := reqs[0]
	if !r.RequireApproval {
		t.Fatal("--confirm must send RequireApproval so a human approves it")
	}
	if r.Command[0] != "docker start 'web'" {
		t.Fatalf("command = %q", r.Command[0])
	}
	if r.Source != proto.SourceCLI {
		t.Fatalf("source = %q", r.Source)
	}
}

// --confirm with --dry-run stays a plan.
func TestContainerWriteCLIConfirmDryRunStaysPlan(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: cliWriteListFixture, ExitCode: &code}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "rm", "prod", "web", "--backend", "docker", "--confirm", "--dry-run", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("out = %s", out)
	}
	for _, r := range requests() {
		if r.RequireApproval || strings.Contains(strings.Join(r.Command, " "), " rm ") {
			t.Fatalf("--confirm --dry-run must stay a plan: %+v", r)
		}
	}
}

// A denied approval keeps the daemon's envelope and exits 5.
func TestContainerWriteCLIApprovalDeniedExits5(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: false, Action: req.Op, Host: req.Host, Approval: "denied",
			Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: "the user denied this action"},
		}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "restart", "prod", "web", "--backend", "docker", "--confirm", "--endpoint", ep.Addr})
	})
	if code != proto.ExitBlocked {
		t.Fatalf("exit = %d, want ExitBlocked (%d); out = %s", code, proto.ExitBlocked, out)
	}
	resp := containerCLIResp(t, out)
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied {
		t.Fatalf("response = %+v", resp)
	}
}

// The container name is validated before any request: nothing is sent.
func TestContainerWriteCLIRefusesInjectedName(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent for an invalid name: %+v", req)
		return okHandler("")(req)
	})
	for _, name := range []string{"x'; rm -rf / #", "-f", "web; reboot", "$(id)"} {
		code, out := captureStdout(t, func() int {
			return run([]string{"container", "rm", "prod", name, "--confirm", "--endpoint", ep.Addr})
		})
		resp := containerCLIResp(t, out)
		if code == 0 || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Fatalf("name %q: exit=%d response=%+v", name, code, resp)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestContainerK8sGetCLI(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("NAME   READY   STATUS\nweb    1/1     Running\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "get", "prod", "pods", "--kubeconfig", "/root/.kube/config", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	resp := containerCLIResp(t, out)
	if !resp.OK || !strings.Contains(resp.Stdout, "web    1/1     Running") {
		t.Fatalf("response = %+v", resp)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Command[0] != "kubectl get pods -A --kubeconfig '/root/.kube/config'" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
	if reqs[0].Source != proto.SourceCLI || reqs[0].RequireApproval {
		t.Fatalf("request = %+v", reqs[0])
	}
}

func TestContainerK8sGetCLIRefusesSecretsAndContent(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler(""))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "get", "prod", "secrets", "--endpoint", ep.Addr})
	})
	resp := containerCLIResp(t, out)
	if code == 0 || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
		t.Fatalf("secrets: exit=%d response=%+v", code, resp)
	}
	code, out = captureStdout(t, func() int {
		return run([]string{"container", "k8s", "get", "prod", "pods", "--kubeconfig", "apiVersion: v1", "--endpoint", ep.Addr})
	})
	resp = containerCLIResp(t, out)
	if code == 0 || resp.Error == nil {
		t.Fatalf("kubeconfig content: exit=%d response=%+v", code, resp)
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestContainerK8sLogsCLI(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("line one\nline two\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "logs", "prod", "web-1", "--namespace", "default", "--container", "app", "--tail", "50", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	resp := containerCLIResp(t, out)
	if !resp.OK || resp.Stdout != "line one\nline two\n" {
		t.Fatalf("response = %+v", resp)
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

func TestContainerK8sDescribeCLI(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("Name: web-1\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "describe", "prod", "pods", "web-1", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if resp := containerCLIResp(t, out); !resp.OK || !strings.Contains(resp.Stdout, "web-1") {
		t.Fatalf("response = %+v", resp)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != "kubectl describe pods 'web-1'" {
		t.Fatalf("requests = %+v", reqs)
	}
}

// Without --confirm a cluster verb is a plan: one read-only guard get, no
// approval, the verb never sent.
func TestContainerK8sScaleCLIDryRun(t *testing.T) {
	ep, requests := safeCLIDaemon(t, okHandler("NAME   READY\nweb    2/2\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "scale", "prod", "deployments", "web", "--replicas", "3", "--namespace", "default", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got["dry_run"] != true || got["found"] != true || got["command"] != "kubectl scale deployments/web --replicas=3 -n 'default'" {
		t.Fatalf("result = %v", got)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].RequireApproval {
		t.Fatalf("requests = %+v (the guard only)", reqs)
	}
	if reqs[0].Command[0] != "kubectl get deployments -n 'default' 'web'" {
		t.Fatalf("guard command = %q", reqs[0].Command[0])
	}
}

func TestContainerK8sRolloutRestartCLIConfirm(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Stdout: "deployment.apps/web restarted\n", ExitCode: &code, Approval: "approved"}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"container", "k8s", "rollout", "restart", "prod", "deployments", "web", "--confirm", "--endpoint", ep.Addr})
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
	if reqs[0].Command[0] != "kubectl rollout restart deployments/web" {
		t.Fatalf("command = %q", reqs[0].Command[0])
	}
}

func TestContainerK8sDeleteRefusesDangerousTargets(t *testing.T) {
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return okHandler("")(req)
	})
	for _, args := range [][]string{
		{"container", "k8s", "delete", "prod", "namespaces", "prod", "--confirm"},
		{"container", "k8s", "delete", "prod", "nodes", "node-1", "--confirm"},
		{"container", "k8s", "delete", "prod", "secrets", "s", "--confirm"},
		{"container", "k8s", "delete", "prod", "pods", "web;id", "--confirm"},
		{"container", "k8s", "scale", "prod", "deployments", "web", "--confirm"},
		{"container", "k8s", "scale", "prod", "pods", "web", "--replicas", "2", "--confirm"},
		{"container", "k8s", "logs", "prod", "web", "--confirm"},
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
