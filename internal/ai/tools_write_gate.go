package ai

import (
	"context"
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// The changing AI tools (issue #44 phase 2) are plan-first: a call without
// confirm=true and dry_run=false returns the plan and touches nothing, and the
// real run is an ordinary OpExec carrying RequireApproval, so the daemon's
// approval gate, policy and audit trail stay the single path. Every one of
// them goes through the two helpers below, so the confirm/dry_run rule and the
// global AI participation (ask / allow / deny) cannot drift between tools.

// writePlanNote is the sentence every plan answer ends with.
const writePlanNote = "未执行：真正执行需要 confirm=true 且 dry_run=false，届时会先弹出人工审批。"

// aiWriteExecute combines a tool's confirm/dry_run arguments with the global
// AI participation (opstools.AIParticipation). It returns whether the changing
// command may be sent; an error is a refusal the caller must return as is.
//
//   - deny: refused, dry run or not;
//   - ask: the dry run succeeds (execute=false), a confirm is refused with the
//     note that a human executes it in the window;
//   - allow: execute is confirm=true && dry_run=false.
func aiWriteExecute(tool string, confirm bool, dryRun *bool) (bool, error) {
	dry := dryRun == nil || *dryRun
	execute := confirm && !dry
	dec := opstools.DecideWrite(opstools.AIParticipation(), execute, tool)
	if !dec.Allowed {
		return false, fmt.Errorf("%s: %s", tool, dec.Message)
	}
	return execute, nil
}

// writeRun is one real changing exec: an ordinary OpExec tagged Source=ai,
// carrying RequireApproval=true so the daemon asks a human and records the
// audit trail. Nothing here bypasses policy.
func writeRun(ctx context.Context, ep ipc.Endpoint, tool, host, command, sid string) (containerRun, error) {
	return runContainerCommand(ctx, ep, tool, host, command, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes, RequireApproval: true})
}

// writeResult builds the JSON answer of a plan-first write tool: the plan when
// execute is false (dry_run=true, no approval asked), the real run's answer
// when it is true. extra carries the tool-specific fields; a nil value is left
// out.
func writeResult(tool, host, command string, plan []string, extra map[string]any, execute bool, run containerRun) (string, error) {
	out := map[string]any{
		"ok":      true,
		"tool":    tool,
		"host":    host,
		"dry_run": !execute,
		"plan":    plan,
		"command": command,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	out["approval_required"] = true
	if !execute {
		out["note"] = writePlanNote
		return containerJSON(out)
	}
	out["approval"] = run.Approval
	out["exit_code"] = run.ExitCode
	out["output"] = run.Out
	out["truncated"] = run.Truncated
	out["duration_ms"] = run.DurationMs
	return containerJSON(out)
}

// writeFinish finishes a plan-first write once the caller has built the
// command: a dry run answers the plan and sends nothing, a real run sends the
// command as OpExec + RequireApproval and reports what the daemon answered.
func writeFinish(ctx context.Context, ep ipc.Endpoint, tool, host, command, sid string, plan []string, extra map[string]any, execute bool) (string, error) {
	if !execute {
		return writeResult(tool, host, command, plan, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, ep, tool, host, command, sid)
	if err != nil {
		return "", err
	}
	return writeResult(tool, host, command, plan, extra, true, run)
}

// writeParticipationNote is appended to every changing tool's description: the
// participation gate means "confirm=true and dry_run=false" alone does not
// promise an execution — under ask (the default) it is refused, and under deny
// even the dry run is refused.
const writeParticipationNote = "受 AI 参与程度限制（场景的 ai 声明 / ai.policy.participation；默认 ask 下只允许 dry-run，真跑会被拒绝，需由人在界面执行）。"

// confirmProp / dryRunProp are the two schema properties every write tool
// shares; the wording is the same everywhere so the model learns it once.
func confirmProp() map[string]any {
	return map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划（不改主机）；真跑还受 AI 参与程度限制"}
}

func dryRunProp() map[string]any {
	return map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才真正执行（仍会弹出人工审批）；受 AI 参与程度限制：默认 ask 下只允许 dry-run，真跑会被拒绝"}
}
