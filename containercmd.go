package main

import (
	"context"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// cmdContainer serves the container commands (issue #12):
//
//	hufu-ssh container ps <host> [--all] [--backend docker|podman]
//	hufu-ssh container logs <host> <name> [--tail 200] [--backend ...]
//	hufu-ssh container images <host> [--backend ...]
//	hufu-ssh container start|stop|restart|rm <host> <name> [--backend ...] [--confirm] [--dry-run]
//	hufu-ssh container k8s get <host> <resource> [--namespace NS] [--name N] [--kubeconfig PATH]
//
// Everything is an ordinary proto.OpExec, so policy, approval and the audit
// trail apply exactly as they do to `hufu-ssh exec`. The read-only replies are
// the same one JSON object on stdout, with the remote command's raw text in
// stdout (the tab separated --format output, not a list this side re-encoded).
// The changing actions are plan-first like `hufu-ssh safe`: without --confirm
// they print the plan and run only a read-only guard; with --confirm the
// request carries RequireApproval and a human approves it (a denied approval
// exits 5).
func cmdContainer(args []string) int {
	if len(args) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh container ps|logs|images|start|stop|restart|rm|k8s <host> ... [--endpoint ADDR]")
	}
	if args[0] == "k8s" {
		return cmdContainerK8s(args[1:])
	}
	action := args[0]
	// Each action accepts only its own flags: a read-only flag on a write
	// action (or the other way round) is a usage error, not silently ignored.
	var spec map[string]bool
	switch action {
	case "ps":
		spec = map[string]bool{"all": false, "endpoint": true, "backend": true}
	case "logs":
		spec = map[string]bool{"tail": true, "endpoint": true, "backend": true}
	case "images":
		spec = map[string]bool{"endpoint": true, "backend": true}
	case "start", "stop", "restart", "rm":
		spec = map[string]bool{"endpoint": true, "backend": true, "confirm": false, "dry-run": false}
	default:
		return failResp(proto.OpExec, proto.ErrUsage,
			"unknown container action "+action+"; want ps, logs, images, start, stop, restart, rm or k8s")
	}
	f, err := parseFlags(args[1:], spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	switch action {
	case "ps", "images":
		if len(f.pos) != 1 {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container "+action+" <host> [--backend docker|podman] [--endpoint ADDR]")
		}
	case "logs":
		if len(f.pos) != 2 {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container logs <host> <name> [--tail 200] [--backend docker|podman] [--endpoint ADDR]")
		}
	case "start", "stop", "restart", "rm":
		if len(f.pos) != 2 {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container "+action+" <host> <name> [--backend docker|podman] [--confirm] [--dry-run] [--endpoint ADDR]")
		}
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	host := f.pos[0]
	ctx := context.Background()

	switch action {
	case "start", "stop", "restart", "rm":
		return cmdContainerWrite(ctx, ep, f, action, host, f.pos[1])
	}

	backend, probe, errResp, ok := containerResolveBackend(ctx, ep, host, f.str("backend", ""))
	if !ok {
		return emit(errResp)
	}
	if backend == "" {
		// No docker/podman on the host: nothing is sent, and the answer is a
		// plain ok with the hint on stderr, so the exit code is still 0.
		return emit(containerNoBackendResponse(host, probe))
	}

	var cmd string
	switch action {
	case "ps":
		cmd, err = container.ListCommand(backend, f.bool("all"))
	case "logs":
		cmd, err = container.LogsCommand(backend, f.pos[1], f.int("tail", 0))
	default:
		cmd, err = container.ImagesCommand(backend)
	}
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUnsupported, err.Error())
	}
	req := proto.Request{
		Op:      proto.OpExec,
		Host:    host,
		Source:  proto.SourceCLI,
		Command: []string{cmd},
	}
	if action == "logs" {
		// Keep the end of the log when the byte cap is hit.
		req.Tail = true
	}
	return emit(callAgent(ctx, ep, req))
}

// cmdContainerWrite is the plan-first CLI path of start/stop/restart/rm. The
// plan carries the read-only guard's verdict; --confirm (without --dry-run)
// sends the real command with RequireApproval, so the daemon's gate asks a
// human and the audit trail records the decision.
func cmdContainerWrite(ctx context.Context, ep ipc.Endpoint, f *flags, action, host, name string) int {
	if err := container.ValidateRef(name); err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	tool := "ssh_container_" + action
	backend, probe, errResp, ok := containerResolveBackend(ctx, ep, host, f.str("backend", ""))
	if !ok {
		return emit(errResp)
	}
	if backend == "" {
		return failResp(proto.OpExec, proto.ErrUnsupported, containerNoBackendHint(host, probe))
	}
	cmd, err := container.WriteCommand(backend, action, name)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	execute := f.bool("confirm") && !f.bool("dry-run")
	if !execute {
		guardCmd, gerr := container.ListCommand(backend, true)
		if gerr != nil {
			return failResp(proto.OpExec, proto.ErrUnsupported, gerr.Error())
		}
		guard := callAgent(ctx, ep, proto.Request{
			Op: proto.OpExec, Host: host, Source: proto.SourceCLI, Tool: tool,
			Command: []string{guardCmd},
		})
		if guard.Error != nil {
			return emit(guard)
		}
		if guard.ExitCode != nil && *guard.ExitCode != 0 {
			return emit(guard)
		}
		list, perr := container.ParseList(backend, guard.Stdout)
		if perr != nil {
			return failResp(proto.OpExec, proto.ErrRemote, perr.Error())
		}
		target, found := container.Find(list, name)
		return writeJSONLine(map[string]any{
			"ok":                true,
			"tool":              tool,
			"host":              host,
			"backend":           string(backend),
			"name":              name,
			"dry_run":           true,
			"plan":              container.WritePlan(action, cmd, true, found, target),
			"command":           cmd,
			"found":             found,
			"state":             target.State,
			"status":            target.Status,
			"guard_output":      guard.Stdout,
			"approval_required": true,
			"note":              "未执行：加 --confirm 才会真正执行；届时会先弹出人工审批。",
		})
	}
	resp := callAgent(ctx, ep, proto.Request{
		Op:              proto.OpExec,
		Host:            host,
		Source:          proto.SourceCLI,
		Tool:            tool,
		Command:         []string{cmd},
		RequireApproval: true,
	})
	if resp.Error != nil {
		// A policy block, a denied approval or a missing agent keeps the
		// standard envelope and its exit code (5 for blocked/denied).
		return emit(resp)
	}
	exitCode := 0
	if resp.ExitCode != nil {
		exitCode = *resp.ExitCode
	}
	if code := writeJSONLine(map[string]any{
		"ok":                true,
		"tool":              tool,
		"host":              host,
		"backend":           string(backend),
		"name":              name,
		"dry_run":           false,
		"plan":              container.WritePlan(action, cmd, false, false, container.Container{}),
		"command":           cmd,
		"approval":          resp.Approval,
		"approval_required": true,
		"exit_code":         exitCode,
		"output":            resp.Stdout,
		"stderr":            resp.Stderr,
		"duration_ms":       resp.DurationMs,
	}); code != proto.ExitOK {
		return code
	}
	if exitCode != 0 {
		return proto.ExitRemote
	}
	return proto.ExitOK
}

// cmdContainerK8s serves `hufu-ssh container k8s get <host> <resource>`: one
// read-only kubectl get. The kubeconfig is a path only; the remote kubectl
// opens its own file.
func cmdContainerK8s(args []string) int {
	const usage = "usage: hufu-ssh container k8s get <host> <resource> [--namespace NS] [--name N] [--kubeconfig PATH] [--endpoint ADDR]"
	if len(args) == 0 || args[0] != "get" {
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	f, err := parseFlags(args[1:], map[string]bool{
		"endpoint": true, "namespace": true, "name": true, "kubeconfig": true,
	})
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 2 {
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	cmd, err := container.K8sGetCommand(f.pos[1], f.str("namespace", ""), f.str("name", ""), f.str("kubeconfig", ""))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	return emit(callAgent(context.Background(), ep, proto.Request{
		Op:      proto.OpExec,
		Host:    f.pos[0],
		Source:  proto.SourceCLI,
		Command: []string{cmd},
	}))
}

// containerResolveBackend returns the backend to use: --backend when given,
// else the first of docker then podman found by one probe. A backend of ""
// with ok true means the probe found none to list with.
func containerResolveBackend(ctx context.Context, ep ipc.Endpoint, host, want string) (container.Backend, container.ProbeResult, proto.Response, bool) {
	if w := strings.TrimSpace(want); w != "" && !strings.EqualFold(w, "auto") {
		b, err := container.ParseBackend(w)
		if err != nil {
			return "", container.ProbeResult{}, proto.Response{
				OK: false, Action: proto.OpExec, Host: host,
				Error: &proto.Error{Code: proto.ErrUsage, Message: err.Error()},
			}, false
		}
		return b, container.ProbeResult{}, proto.Response{}, true
	}
	resp := callAgent(ctx, ep, proto.Request{
		Op:      proto.OpExec,
		Host:    host,
		Source:  proto.SourceCLI,
		Command: []string{container.ProbeCommand()},
	})
	if resp.Error != nil {
		return "", container.ProbeResult{}, resp, false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return "", container.ProbeResult{}, resp, false
	}
	probe := container.ParseProbe(resp.Stdout)
	if b, ok := probe.Pick(); ok {
		return b, probe, proto.Response{}, true
	}
	return "", probe, proto.Response{}, true
}

// containerNoBackendHint is the one-line reason a container command has no
// backend to run on.
func containerNoBackendHint(host string, probe container.ProbeResult) string {
	if probe.Available[container.BackendKubectl] {
		return "kubectl was found on " + host +
			"; container commands read docker and podman (use `container k8s get` for the cluster)"
	}
	return "no docker / podman / kubectl found on " + host +
		"; install one on the host or pass --backend with a supported runtime"
}

// containerNoBackendResponse is the "nothing to list with" answer: ok true,
// empty stdout, the hint on stderr (proto.Response keeps them apart), exit 0.
func containerNoBackendResponse(host string, probe container.ProbeResult) proto.Response {
	zero := 0
	return proto.Response{
		OK:       true,
		Action:   proto.OpExec,
		Host:     host,
		ExitCode: &zero,
		Stderr:   containerNoBackendHint(host, probe) + "\n",
	}
}
