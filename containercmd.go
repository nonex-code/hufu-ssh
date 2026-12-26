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
	if args[0] == "compose" {
		return cmdContainerCompose(args[1:])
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

// cmdContainerK8s serves the cluster subcommands (#264 item 4):
//
//	hufu-ssh container k8s get <host> <resource> [--namespace NS] [--name N] [--kubeconfig PATH]
//	hufu-ssh container k8s logs <host> <pod> [--namespace NS] [--container C] [--tail 200] [--kubeconfig PATH]
//	hufu-ssh container k8s describe <host> <resource> <name> [--namespace NS] [--kubeconfig PATH]
//	hufu-ssh container k8s scale <host> <resource> <name> --replicas N [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run]
//	hufu-ssh container k8s rollout restart <host> <resource> <name> [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run]
//	hufu-ssh container k8s delete <host> <resource> <name> [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run]
//
// get/logs/describe are read-only; scale/rollout restart/delete are plan-first
// like `safe` and `container start`: without --confirm they print the plan and
// a read-only kubectl get guard, with --confirm they send the verb carrying
// RequireApproval. The kubeconfig is a path only.
func cmdContainerK8s(args []string) int {
	const usage = "usage: hufu-ssh container k8s get|logs|describe|scale|rollout restart|delete <host> ... [--endpoint ADDR]"
	if len(args) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	sub, rest := args[0], args[1:]
	if sub == "rollout" {
		if len(rest) == 0 || rest[0] != "restart" {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container k8s rollout restart <host> <resource> <name> [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run] [--endpoint ADDR]")
		}
		sub, rest = "rollout_restart", rest[1:]
	}
	parse := func(extra map[string]bool) (*flags, bool) {
		spec := map[string]bool{"endpoint": true, "namespace": true, "kubeconfig": true}
		for k, v := range extra {
			spec[k] = v
		}
		f, err := parseFlags(rest, spec)
		if err != nil {
			failResp(proto.OpExec, proto.ErrUsage, err.Error())
			return nil, false
		}
		return f, true
	}
	writeFlags := map[string]bool{"confirm": false, "dry-run": false}
	need := func(f *flags, n int, what string) bool {
		if len(f.pos) != n {
			failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container k8s "+what+" <host> ... [--endpoint ADDR]")
			return false
		}
		return true
	}
	var (
		f        *flags
		cmd      string
		guardCmd string
		tool     string
		action   string
		tail     bool
	)
	switch sub {
	case "get":
		var ok bool
		if f, ok = parse(map[string]bool{"name": true}); !ok {
			return proto.ExitUsage
		}
		if !need(f, 2, "get <resource>") {
			return proto.ExitUsage
		}
		var err error
		if cmd, err = container.K8sGetCommand(f.pos[1], f.str("namespace", ""), f.str("name", ""), f.str("kubeconfig", "")); err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, err.Error())
		}
	case "logs":
		var ok bool
		if f, ok = parse(map[string]bool{"container": true, "tail": true}); !ok {
			return proto.ExitUsage
		}
		if !need(f, 2, "logs <pod>") {
			return proto.ExitUsage
		}
		var err error
		if cmd, err = container.K8sLogsCommand(f.pos[1], f.str("namespace", ""), f.str("container", ""), f.int("tail", 0), f.str("kubeconfig", "")); err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, err.Error())
		}
		tail = true
	case "describe":
		var ok bool
		if f, ok = parse(nil); !ok {
			return proto.ExitUsage
		}
		if !need(f, 3, "describe <resource> <name>") {
			return proto.ExitUsage
		}
		var err error
		if cmd, err = container.K8sDescribeCommand(f.pos[1], f.pos[2], f.str("namespace", ""), f.str("kubeconfig", "")); err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, err.Error())
		}
	case "scale", "rollout_restart", "delete":
		extra := map[string]bool{}
		for k, v := range writeFlags {
			extra[k] = v
		}
		if sub == "scale" {
			extra["replicas"] = true
		}
		var ok bool
		if f, ok = parse(extra); !ok {
			return proto.ExitUsage
		}
		if !need(f, 3, sub+" <resource> <name>") {
			return proto.ExitUsage
		}
		tool = "ssh_k8s_" + sub
		action = sub
		ns, kc, res, name := f.str("namespace", ""), f.str("kubeconfig", ""), f.pos[1], f.pos[2]
		var err error
		switch sub {
		case "scale":
			replicas := f.int("replicas", -1)
			if replicas < 0 {
				return failResp(proto.OpExec, proto.ErrUsage, "scale needs --replicas N (0..1000)")
			}
			cmd, err = container.K8sScaleCommand(res, name, ns, replicas, kc)
		case "rollout_restart":
			cmd, err = container.K8sRolloutRestartCommand(res, name, ns, kc)
		default:
			cmd, err = container.K8sDeleteCommand(res, name, ns, kc)
		}
		if err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, err.Error())
		}
		if guardCmd, err = container.K8sGetCommand(res, ns, name, kc); err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, err.Error())
		}
	default:
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	host := f.pos[0]
	ctx := context.Background()
	if action != "" {
		return cmdK8sWrite(ctx, ep, f, tool, action, host, cmd, guardCmd)
	}
	req := proto.Request{Op: proto.OpExec, Host: host, Source: proto.SourceCLI, Command: []string{cmd}, Tail: tail}
	return emit(callAgent(ctx, ep, req))
}

// cmdK8sWrite is the plan-first CLI path of scale / rollout restart / delete.
func cmdK8sWrite(ctx context.Context, ep ipc.Endpoint, f *flags, tool, action, host, cmd, guardCmd string) int {
	execute := f.bool("confirm") && !f.bool("dry-run")
	if !execute {
		guard := callAgent(ctx, ep, proto.Request{
			Op: proto.OpExec, Host: host, Source: proto.SourceCLI, Tool: tool,
			Command: []string{guardCmd},
		})
		if guard.Error != nil {
			return emit(guard)
		}
		exitCode := 0
		if guard.ExitCode != nil {
			exitCode = *guard.ExitCode
		}
		found := exitCode == 0
		return writeJSONLine(map[string]any{
			"ok":                true,
			"tool":              tool,
			"host":              host,
			"dry_run":           true,
			"plan":              container.K8sWritePlan(action, cmd, true, found),
			"command":           cmd,
			"guard_command":     guardCmd,
			"found":             found,
			"guard_output":      guard.Stdout + guard.Stderr,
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
		"dry_run":           false,
		"plan":              container.K8sWritePlan(action, cmd, false, false),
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
