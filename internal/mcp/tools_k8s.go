package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// k8sToolDefs is the rest of the cluster surface (#264 item 4): read-only logs
// and describe plus the three changing verbs. They follow the container write
// rules: plan-first (confirm=true and dry_run=false to run), RequireApproval on
// the real call, kubeconfig as a path only, and the resource allowlists in
// internal/container keep secrets and configmaps out.
func k8sToolDefs() []tool {
	write := func(name, what string, extra map[string]any, required ...string) tool {
		props := map[string]any{
			"host":       str("Server alias from ssh_hosts."),
			"resource":   str("Resource kind, e.g. deployments, statefulsets, pods."),
			"name":       str("The one object name (never a selector or every object)."),
			"namespace":  str("Namespace; empty uses the kubeconfig context's default."),
			"kubeconfig": str("Path to the kubeconfig on the remote host (path only, never content)."),
			"confirm":    map[string]any{"type": "boolean", "description": "Must be true to execute; default false returns the plan."},
			"dry_run":    map[string]any{"type": "boolean", "description": "Default true; confirm=true and dry_run=false executes."},
		}
		for k, v := range extra {
			props[k] = v
		}
		req := append([]string{"host", "resource", "name"}, required...)
		return tool{Name: name, Description: what + " (this changes the cluster). Plan-first: without confirm=true " +
			"and dry_run=false the call returns the plan and runs one read-only kubectl get as the guard and changes " +
			"nothing. The real run is an ordinary exec carrying RequireApproval, so a human approves it and the audit " +
			"trail records the approval.", InputSchema: object(props, req...)}
	}
	return []tool{
		{
			Name: "ssh_k8s_logs",
			Description: "Read the tail of one pod's log (kubectl logs --tail N, read-only, not -f). pod, namespace " +
				"and container are validated as Kubernetes names; kubeconfig is a path string only. Returns the log " +
				"text; when the byte cap is hit the newest lines are kept.",
			InputSchema: object(map[string]any{
				"host":       str("Server alias from ssh_hosts."),
				"pod":        str("Pod name, e.g. web-1."),
				"namespace":  str("Namespace; empty uses the kubeconfig context's default."),
				"container":  str("Container name when the pod has several."),
				"tail":       map[string]any{"type": "integer", "description": "How many lines to read (default 200, at most 5000)."},
				"kubeconfig": str("Path to the kubeconfig on the remote host (path only, never content)."),
			}, "host", "pod"),
		},
		{
			Name: "ssh_k8s_describe",
			Description: "Describe one cluster object (kubectl describe, read-only). resource is limited to the " +
				"read-only kinds; secrets and configmaps are not describable through this tool. kubeconfig is a path " +
				"string only.",
			InputSchema: object(map[string]any{
				"host":       str("Server alias from ssh_hosts."),
				"resource":   str("Read-only resource kind, e.g. pods, deployments, services."),
				"name":       str("Object name."),
				"namespace":  str("Namespace; empty uses the kubeconfig context's default."),
				"kubeconfig": str("Path to the kubeconfig on the remote host (path only, never content)."),
			}, "host", "resource", "name"),
		},
		write("ssh_k8s_scale", "Scale one Deployment/StatefulSet/ReplicaSet (kubectl scale --replicas=N)",
			map[string]any{"replicas": map[string]any{"type": "integer", "description": "Target replica count (0..1000)."}},
			"replicas"),
		write("ssh_k8s_rollout_restart", "Rolling-restart one Deployment/StatefulSet/DaemonSet (kubectl rollout restart)", nil),
		write("ssh_k8s_delete", "Delete one cluster object by name (kubectl delete, never --force/--all/selector; namespaces and nodes are not deletable here)", nil),
	}
}

// containerExecRaw sends one command and returns the daemon response as it is:
// only a transport or policy error is rendered as a failure, so a guard's
// non-zero exit can be read as the answer "not found" instead of an error.
func (s *Server) containerExecRaw(ctx context.Context, tool, host, command string, tail, approval bool) (proto.Response, any, bool) {
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:              proto.OpExec,
		Host:            host,
		Source:          proto.SourceMCP,
		Tool:            tool,
		SessionID:       s.sid,
		Command:         []string{command},
		Tail:            tail,
		MaxBytes:        1 << 20,
		RequireApproval: approval,
	})
	if resp.Error != nil {
		return resp, s.render(resp), false
	}
	return resp, nil, true
}

// k8sTool serves ssh_k8s_logs, ssh_k8s_describe and the three changing verbs.
func (s *Server) k8sTool(ctx context.Context, name string, raw json.RawMessage) any {
	switch name {
	case "ssh_k8s_logs":
		return s.k8sLogs(ctx, raw)
	case "ssh_k8s_describe":
		return s.k8sDescribe(ctx, raw)
	case "ssh_k8s_scale":
		return s.k8sWrite(ctx, name, "scale", raw)
	case "ssh_k8s_rollout_restart":
		return s.k8sWrite(ctx, name, "rollout_restart", raw)
	case "ssh_k8s_delete":
		return s.k8sWrite(ctx, name, "delete", raw)
	}
	return usageResult("unknown cluster tool " + name)
}

func (s *Server) k8sLogs(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host       string `json:"host"`
		Pod        string `json:"pod"`
		Namespace  string `json:"namespace"`
		Container  string `json:"container"`
		Tail       int    `json:"tail"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	cmd, err := container.K8sLogsCommand(a.Pod, a.Namespace, a.Container, a.Tail, a.Kubeconfig)
	if err != nil {
		return usageResult(err.Error())
	}
	// Tail keeps the newest lines when the byte cap is hit.
	resp, errResult, ok := s.containerExec(ctx, "ssh_k8s_logs", a.Host, cmd, true)
	if !ok {
		return errResult
	}
	return textResult(resp.Stdout, false)
}

func (s *Server) k8sDescribe(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	cmd, err := container.K8sDescribeCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	if err != nil {
		return usageResult(err.Error())
	}
	resp, errResult, ok := s.containerExec(ctx, "ssh_k8s_describe", a.Host, cmd, false)
	if !ok {
		return errResult
	}
	return textResult(resp.Stdout, false)
}

func (s *Server) k8sWrite(ctx context.Context, tool, action string, raw json.RawMessage) any {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Kubeconfig string `json:"kubeconfig"`
		Replicas   int    `json:"replicas"`
		Confirm    bool   `json:"confirm"`
		DryRun     *bool  `json:"dry_run"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	var (
		cmd string
		err error
	)
	switch action {
	case "scale":
		cmd, err = container.K8sScaleCommand(a.Resource, a.Name, a.Namespace, a.Replicas, a.Kubeconfig)
	case "rollout_restart":
		cmd, err = container.K8sRolloutRestartCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	default:
		cmd, err = container.K8sDeleteCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	}
	if err != nil {
		return usageResult(err.Error())
	}
	guardCmd, err := container.K8sGetCommand(a.Resource, a.Namespace, a.Name, a.Kubeconfig)
	if err != nil {
		return usageResult(err.Error())
	}
	dryRun := a.DryRun == nil || *a.DryRun
	if !(a.Confirm && !dryRun) {
		guard, errResult, ok := s.containerExecRaw(ctx, tool, a.Host, guardCmd, false, false)
		if !ok {
			return errResult
		}
		found := containerExitCode(guard) == 0
		return textResult(marshal(map[string]any{
			"ok":                true,
			"tool":              tool,
			"host":              a.Host,
			"resource":          a.Resource,
			"name":              a.Name,
			"namespace":         a.Namespace,
			"dry_run":           true,
			"plan":              container.K8sWritePlan(action, cmd, true, found),
			"command":           cmd,
			"guard_command":     guardCmd,
			"found":             found,
			"guard_output":      guard.Stdout + guard.Stderr,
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
		"resource":          a.Resource,
		"name":              a.Name,
		"namespace":         a.Namespace,
		"dry_run":           false,
		"plan":              container.K8sWritePlan(action, cmd, false, false),
		"command":           cmd,
		"approval":          resp.Approval,
		"approval_required": true,
		"exit_code":         containerExitCode(resp),
		"output":            resp.Stdout,
		"truncated":         resp.Truncated,
		"duration_ms":       resp.DurationMs,
	}), false)
}
