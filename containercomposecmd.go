package main

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// cmdContainerCompose serves the docker-compose subcommands (#264 item 2):
//
//	hufu-ssh container compose ls <host> [--backend docker|podman] [--dir D]
//	hufu-ssh container compose ps <host> <project> [--dir D] [--backend ...]
//	hufu-ssh container compose logs <host> <project> [--tail 200] [--dir D] [--backend ...]
//	hufu-ssh container compose up <host> <project> --dir D [--confirm] [--dry-run]
//	hufu-ssh container compose down <host> <project> [--dir D] [--confirm] [--dry-run]
//	hufu-ssh container compose restart <host> <project> [--dir D] [--confirm] [--dry-run]
//
// ls/ps/logs are read-only; up/down/restart are plan-first like `safe` and
// `container start`: without --confirm they print the plan and a read-only
// compose ls guard; --confirm sends the verb with RequireApproval, so a human
// approves it and a denied approval keeps the daemon's envelope and exits 5.
func cmdContainerCompose(args []string) int {
	const usage = "usage: hufu-ssh container compose ls|ps|logs|up|down|restart <host> [project] [--dir D] [--tail N] [--confirm] [--dry-run] [--backend docker|podman] [--endpoint ADDR]"
	if len(args) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls", "ps", "logs", "up", "down", "restart":
	default:
		return failResp(proto.OpExec, proto.ErrUsage, usage)
	}
	spec := map[string]bool{"endpoint": true, "backend": true, "dir": true}
	if sub == "logs" {
		spec["tail"] = true
	}
	write := sub == "up" || sub == "down" || sub == "restart"
	if write {
		spec["confirm"] = false
		spec["dry-run"] = false
	}
	f, err := parseFlags(rest, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	wantPos, what := 2, "<project>"
	if sub == "ls" {
		wantPos, what = 1, ""
	}
	if len(f.pos) != wantPos {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh container compose "+sub+" <host> "+what+" [--endpoint ADDR]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	host := f.pos[0]
	project := ""
	if len(f.pos) > 1 {
		project = f.pos[1]
	}
	dir := f.str("dir", "")
	// The arguments are validated before any request: a bad project name or a
	// compose up without a directory never reaches the host.
	if _, err := container.ComposeCommand(container.BackendDocker, sub, project, dir, f.int("tail", 0)); err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	ctx := context.Background()
	backend, probe, errResp, ok := containerResolveBackend(ctx, ep, host, f.str("backend", ""))
	if !ok {
		return emit(errResp)
	}
	if backend == "" {
		return emit(containerNoBackendResponse(host, probe))
	}
	cmd, err := container.ComposeCommand(backend, sub, project, dir, f.int("tail", 0))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if !write {
		req := proto.Request{Op: proto.OpExec, Host: host, Source: proto.SourceCLI, Command: []string{cmd}}
		if sub == "logs" {
			req.Tail = true
		}
		return emit(callAgent(ctx, ep, req))
	}
	return cmdComposeWrite(ctx, ep, f, sub, host, project, backend, cmd)
}

// cmdComposeWrite is the plan-first CLI path of compose up/down/restart.
func cmdComposeWrite(ctx context.Context, ep ipc.Endpoint, f *flags, action, host, project string, backend container.Backend, cmd string) int {
	tool := "ssh_compose_" + action
	execute := f.bool("confirm") && !f.bool("dry-run")
	if !execute {
		guardCmd, gerr := container.ComposeLSCommand(backend)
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
		found := container.ComposeProjectListed(guard.Stdout, project)
		return writeJSONLine(map[string]any{
			"ok":                true,
			"tool":              tool,
			"host":              host,
			"backend":           string(backend),
			"project":           project,
			"dir":               f.str("dir", ""),
			"dry_run":           true,
			"plan":              container.ComposePlan(action, cmd, true, found),
			"command":           cmd,
			"found":             found,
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
		"project":           project,
		"dir":               f.str("dir", ""),
		"dry_run":           false,
		"plan":              container.ComposePlan(action, cmd, false, false),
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
