package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// containerWriteToolDefs is the M2 half of the container tools: the four
// changing actions (plan-first: a call without confirm=true and dry_run=false
// only returns the plan and runs a read-only guard) and ssh_k8s_get. The real
// run is an ordinary OpExec with RequireApproval, so the daemon's approval gate
// and audit trail stay the single path — no new proto Op, no change to the
// gate. The names are ssh_container_*: ssh_safe_* belongs to internal/safeops.
func containerWriteToolDefs() []tool {
	write := func(name, what string) tool {
		return tool{
			Name: name,
			Description: what + " (this changes the host). Plan-first: without confirm=true and dry_run=false " +
				"the call returns the plan and runs one read-only check (does the container exist, what state is " +
				"it in) and changes nothing. The real run is an ordinary exec carrying RequireApproval, so a human " +
				"is asked to approve it and the audit trail records the approval. The container name or id is " +
				"validated (letters, digits, '_', '.', '-', no leading '-') before any command is built.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"name":    str("Container name or id."),
				"backend": str("Container backend: docker | podman | auto (default auto)."),
				"confirm": map[string]any{"type": "boolean", "description": "Must be true to execute; default false returns the plan."},
				"dry_run": map[string]any{"type": "boolean", "description": "Default true; confirm=true and dry_run=false executes."},
			}, "host", "name"),
		}
	}
	return []tool{
		write("ssh_container_start", "Start a stopped container (docker start)"),
		write("ssh_container_stop", "Stop a running container (docker stop)"),
		write("ssh_container_restart", "Restart a container (docker restart)"),
		write("ssh_container_rm", "Remove a stopped container (docker rm, never -f: a running container is refused by the runtime)"),
		{
			Name: "ssh_k8s_get",
			Description: "Read cluster resources with kubectl get (read-only; every namespace with -A by default). " +
				"resource is limited to read-only kinds (pods, services, nodes, deployments, statefulsets, daemonsets, " +
				"jobs, cronjobs, namespaces, events, replicasets); secrets and configmaps are not readable through " +
				"this tool. kubeconfig is a path string only — hufu-ssh never reads, stores, caches or uploads a " +
				"kubeconfig's content; the remote kubectl opens its own file, and an empty path leaves the choice to " +
				"the remote environment (~/.kube/config or $KUBECONFIG). Returns kubectl's output text.",
			InputSchema: object(map[string]any{
				"host":       str("Server alias from ssh_hosts."),
				"resource":   str("Read-only resource kind, e.g. pods, services, nodes (aliases like pod, svc, deploy are accepted)."),
				"namespace":  str("Namespace; empty or all means every namespace (-A)."),
				"name":       str("One object name (optional)."),
				"kubeconfig": str("Path to the kubeconfig on the remote host (path only, never content)."),
			}, "host", "resource"),
		},
	}
}

func containerExitCode(resp proto.Response) int {
	if resp.ExitCode != nil {
		return *resp.ExitCode
	}
	return 0
}

// containerExecApproved is containerExec for a changing command: it carries
// RequireApproval so a human approves it before it runs, and the daemon's own
// answer (approval denied, blocked, unavailable) is rendered with its code.
func (s *Server) containerExecApproved(ctx context.Context, tool, host, command string) (proto.Response, any, bool) {
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:              proto.OpExec,
		Host:            host,
		Source:          proto.SourceMCP,
		Tool:            tool,
		SessionID:       s.sid,
		Command:         []string{command},
		MaxBytes:        1 << 20,
		RequireApproval: true,
	})
	if resp.Error != nil {
		return resp, s.render(resp), false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return resp, s.render(resp), false
	}
	return resp, nil, true
}

// containerWrite serves ssh_container_start/stop/restart/rm.
func (s *Server) containerWrite(ctx context.Context, tool, action string, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Name    string `json:"name"`
		Backend string `json:"backend"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Name) == "" {
		return usageResult("host and name are required")
	}
	if err := container.ValidateRef(a.Name); err != nil {
		return usageResult(err.Error())
	}
	b, probe, errResult, ok := s.containerPick(ctx, tool, a.Host, a.Backend)
	if !ok {
		return errResult
	}
	if b == "" {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUnsupported, "message": containerNoBackendNote(probe)},
		}), true)
	}
	cmd, err := container.WriteCommand(b, action, a.Name)
	if err != nil {
		return usageResult(err.Error())
	}
	dryRun := a.DryRun == nil || *a.DryRun
	if !(a.Confirm && !dryRun) {
		guardCmd, gerr := container.ListCommand(b, true)
		if gerr != nil {
			return usageResult(gerr.Error())
		}
		resp, errResult, ok := s.containerExec(ctx, tool, a.Host, guardCmd, false)
		if !ok {
			return errResult
		}
		list, perr := container.ParseList(b, resp.Stdout)
		if perr != nil {
			return containerInternalError(perr.Error())
		}
		target, found := container.Find(list, a.Name)
		return textResult(marshal(map[string]any{
			"ok":                true,
			"tool":              tool,
			"host":              a.Host,
			"backend":           string(b),
			"name":              a.Name,
			"dry_run":           true,
			"plan":              container.WritePlan(action, cmd, true, found, target),
			"command":           cmd,
			"found":             found,
			"state":             target.State,
			"status":            target.Status,
			"guard_output":      resp.Stdout,
			"approval_required": true,
			"note":              "not executed: pass confirm=true and dry_run=false to run it; the daemon will ask a human to approve.",
		}), false)
	}
	resp, errResult, ok := s.containerExecApproved(ctx, tool, a.Host, cmd)
	if !ok {
		return errResult
	}
	return textResult(marshal(map[string]any{
		"ok":                true,
		"tool":              tool,
		"host":              a.Host,
		"backend":           string(b),
		"name":              a.Name,
		"dry_run":           false,
		"plan":              container.WritePlan(action, cmd, false, false, container.Container{}),
		"command":           cmd,
		"approval":          resp.Approval,
		"approval_required": true,
		"exit_code":         containerExitCode(resp),
		"output":            resp.Stdout,
		"truncated":         resp.Truncated,
		"duration_ms":       resp.DurationMs,
	}), false)
}

// k8sGet serves ssh_k8s_get: one read-only kubectl get, no approval.
func (s *Server) k8sGet(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Namespace  string `json:"namespace"`
		Name       string `json:"name"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	cmd, err := container.K8sGetCommand(a.Resource, a.Namespace, a.Name, a.Kubeconfig)
	if err != nil {
		return usageResult(err.Error())
	}
	resp, errResult, ok := s.containerExec(ctx, "ssh_k8s_get", a.Host, cmd, false)
	if !ok {
		return errResult
	}
	return textResult(resp.Stdout, false)
}
