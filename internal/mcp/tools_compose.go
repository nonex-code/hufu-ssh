package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// composeToolDefs is the MCP side of docker-compose (#264 item 2): the project
// list and the six verbs. ls/ps/logs are read-only; up/down/restart are
// plan-first (confirm=true and dry_run=false to run) with RequireApproval on
// the real call, like every other changing tool here.
func composeToolDefs() []tool {
	read := func(name, what string, extra map[string]any, required ...string) tool {
		props := map[string]any{
			"host":    str("Server alias from ssh_hosts."),
			"backend": str("Container backend: docker | podman | auto (default auto)."),
			"dir":     str("Directory to run compose in (optional except for up)."),
		}
		for k, v := range extra {
			props[k] = v
		}
		return tool{Name: name, Description: what + " (read-only). Returns the command's text output.",
			InputSchema: object(props, required...)}
	}
	write := func(name, what string, extra map[string]any) tool {
		props := map[string]any{
			"host":    str("Server alias from ssh_hosts."),
			"backend": str("Container backend: docker | podman | auto (default auto)."),
			"project": str("Compose project name (the NAME column of compose ls): lower case letters, digits, '-' and '_'."),
			"dir":     str("Project directory holding the compose file (required for up, optional otherwise)."),
			"confirm": map[string]any{"type": "boolean", "description": "Must be true to execute; default false returns the plan."},
			"dry_run": map[string]any{"type": "boolean", "description": "Default true; confirm=true and dry_run=false executes."},
		}
		for k, v := range extra {
			props[k] = v
		}
		return tool{Name: name, Description: what + " (this changes the host). Plan-first: without confirm=true and " +
			"dry_run=false the call returns the plan after one read-only compose ls guard and changes nothing. The real " +
			"run is an ordinary exec carrying RequireApproval, so a human approves it and the audit trail records the " +
			"approval. Both `docker compose` and the standalone `docker-compose` are tried.", InputSchema: object(props, "host", "project")}
	}
	return []tool{
		read("ssh_compose_ls", "List the docker-compose projects on a server (docker compose ls, falling back to docker-compose ls)",
			nil, "host"),
		read("ssh_compose_ps", "List the containers of one compose project (compose ps -a)",
			map[string]any{"project": str("Compose project name.")}, "host", "project"),
		read("ssh_compose_logs", "Read the last N lines of a compose project's logs (compose logs --tail N, not -f)",
			map[string]any{
				"project": str("Compose project name."),
				"tail":    map[string]any{"type": "integer", "description": "How many lines to read (default 200, at most 5000)."},
			}, "host", "project"),
		write("ssh_compose_up", "Start a compose project in the background (compose up -d)", nil),
		write("ssh_compose_down", "Stop and remove a compose project's containers and network (compose down, never -v: volumes are kept)", nil),
		write("ssh_compose_restart", "Restart a compose project's containers (compose restart)", nil),
	}
}

func composeIsWrite(action string) bool {
	for _, a := range container.ComposeWriteActions {
		if a == action {
			return true
		}
	}
	return false
}

// composeTool serves the six ssh_compose_* tools.
func (s *Server) composeTool(ctx context.Context, name, action string, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		Project string `json:"project"`
		Dir     string `json:"dir"`
		Tail    int    `json:"tail"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	b, probe, errResult, ok := s.containerPick(ctx, name, a.Host, a.Backend)
	if !ok {
		return errResult
	}
	if b == "" {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUnsupported, "message": containerNoBackendNote(probe)},
		}), true)
	}
	cmd, err := container.ComposeCommand(b, action, a.Project, a.Dir, a.Tail)
	if err != nil {
		return usageResult(err.Error())
	}
	if !composeIsWrite(action) {
		tail := action == "logs"
		resp, errResult, ok := s.containerExec(ctx, name, a.Host, cmd, tail)
		if !ok {
			return errResult
		}
		return textResult(resp.Stdout, false)
	}
	dryRun := a.DryRun == nil || *a.DryRun
	if !(a.Confirm && !dryRun) {
		guardCmd, gerr := container.ComposeLSCommand(b)
		if gerr != nil {
			return usageResult(gerr.Error())
		}
		guard, errResult, ok := s.containerExecRaw(ctx, name, a.Host, guardCmd, false, false)
		if !ok {
			return errResult
		}
		found := container.ComposeProjectListed(guard.Stdout, a.Project)
		return textResult(marshal(map[string]any{
			"ok":                true,
			"tool":              name,
			"host":              a.Host,
			"backend":           string(b),
			"project":           a.Project,
			"dir":               a.Dir,
			"dry_run":           true,
			"plan":              container.ComposePlan(action, cmd, true, found),
			"command":           cmd,
			"found":             found,
			"guard_output":      guard.Stdout,
			"approval_required": true,
			"note":              "not executed: pass confirm=true and dry_run=false to run it; the daemon will ask a human to approve.",
		}), false)
	}
	resp, errResult, ok := s.containerExecApproved(ctx, name, a.Host, cmd)
	if !ok {
		return errResult
	}
	return textResult(marshal(map[string]any{
		"ok":                true,
		"tool":              name,
		"host":              a.Host,
		"backend":           string(b),
		"project":           a.Project,
		"dir":               a.Dir,
		"dry_run":           false,
		"plan":              container.ComposePlan(action, cmd, false, false),
		"command":           cmd,
		"approval":          resp.Approval,
		"approval_required": true,
		"exit_code":         containerExitCode(resp),
		"output":            resp.Stdout,
		"truncated":         resp.Truncated,
		"duration_ms":       resp.DurationMs,
	}), false)
}
