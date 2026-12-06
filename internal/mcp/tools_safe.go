package mcp

import (
	"context"
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The MCP side of the safe wrappers. The tool list, descriptions, schemas and
// the plan builder come from the ai package, so a caller through this server
// sees exactly what the built-in Copilot sees and the guards cannot drift.
// Execution is an ordinary ssh_exec carrying proto.RequireApproval, so policy,
// approval and audit stay on the daemon's single path. Dry-run executes the
// plan's read-only guards (PlanSafe.Guard) on the host, so the caller sees the
// actual verdicts, not a restatement of the plan.

func safeToolDefs() []tool {
	names := ai.SafeToolNames()
	defs := make([]tool, 0, len(names))
	for _, n := range names {
		schema, err := ai.SafeToolSchema(n.Name)
		if err != nil {
			continue
		}
		defs = append(defs, tool{
			Name:        n.Name,
			Description: n.Description + " 默认 dry-run（在远端执行只读检查）；真正执行必须 confirm=true 且 dry_run=false，会先弹出人工审批。",
			InputSchema: schema,
		})
	}
	return defs
}

func callSafeTool(s *Server, ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	if !ai.SafeBuilder(name) {
		return nil, nil, false
	}
	plan, err := ai.PlanSafe(name, raw)
	if err != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": err.Error()},
		}), true), nil, true
	}
	if plan.Host == "" {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": "host is required"},
		}), true), nil, true
	}

	execute := plan.Confirm && !plan.DryRun
	script := plan.Dry
	switch {
	case execute:
		script = plan.Real
	case plan.Guard != "":
		script = plan.Guard
	}

	if s.cfg.Ensure != nil {
		if err := s.cfg.Ensure(ctx); err != nil {
			return textResult(marshal(map[string]any{
				"ok": false,
				"error": map[string]any{
					"code":    proto.ErrUnlockRequired,
					"message": err.Error(),
				},
			}), true), nil, true
		}
	}

	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:              proto.OpExec,
		Source:          proto.SourceMCP,
		Tool:            name,
		SessionID:       s.sid,
		Host:            plan.Host,
		Command:         []string{script},
		RequireApproval: execute,
	})

	out := map[string]any{
		"tool":              name,
		"dry_run":           !execute,
		"plan":              plan.Plan,
		"output":            resp.Stdout,
		"stderr":            resp.Stderr,
		"backup":            plan.Backup,
		"rollback":          plan.Rollback,
		"approval_required": execute,
		"exit_code":         0,
	}
	if resp.ExitCode != nil {
		out["exit_code"] = *resp.ExitCode
	}
	out["truncated"] = resp.Truncated
	out["duration_ms"] = resp.DurationMs
	if resp.Error != nil {
		out["ok"] = false
		out["error"] = map[string]any{"code": resp.Error.Code, "message": resp.Error.Message}
		if resp.Approval != "" {
			out["approval"] = resp.Approval
		}
	} else {
		out["ok"] = resp.OK
		if resp.Approval != "" {
			out["approval"] = resp.Approval
		}
	}
	return textResult(marshal(out), resp.Error != nil), nil, true
}
