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
		{"container", "start", "prod", "web"},
		{"container", "ps", "prod", "--nope"},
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
