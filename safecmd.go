package main

import (
	"context"
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// cmdSafe serves the safe-wrapper CLI:
//
//	hufu-ssh safe list
//	hufu-ssh safe <name> --host H --args '{...}' [--confirm] [--dry-run] [--endpoint ADDR]
//
// The plan comes from internal/safeops, the same builder the AI engine, the
// MCP server and a runbook step use. Execution is an ordinary OpExec carrying
// RequireApproval, so policy, approval and audit stay on the daemon's single
// path; a policy block or a denied approval exits 5 (proto.ExitBlocked).
func cmdSafe(args []string) int {
	if len(args) > 0 && args[0] == "list" {
		names := safeops.Names()
		return writeJSONLine(map[string]any{
			"ok":    true,
			"tools": names,
			"count": len(names),
		})
	}
	spec := map[string]bool{"endpoint": true, "host": true, "args": true, "confirm": false, "dry-run": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) == 0 || len(f.pos) > 2 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh safe <name> --host H --args '{...}' [--confirm] [--endpoint ADDR]  (or: hufu-ssh safe list)")
	}
	name := f.pos[0]
	if !safeops.Known(name) {
		return failResp(proto.OpExec, proto.ErrUsage, "unknown safe tool "+name+" (run \"hufu-ssh safe list\")")
	}
	host := f.str("host", "")
	if host == "" && len(f.pos) == 2 {
		host = f.pos[1]
	}

	// The tool's arguments are the same JSON the AI engine and MCP send; the
	// CLI flags only fill in host/confirm/dry_run on top of it.
	rawArgs := map[string]any{}
	if s := f.str("args", ""); s != "" {
		if err := json.Unmarshal([]byte(s), &rawArgs); err != nil {
			return failResp(proto.OpExec, proto.ErrUsage, "--args must be a JSON object: "+err.Error())
		}
	}
	if host != "" {
		rawArgs["host"] = host
	}
	if f.bool("confirm") {
		// --confirm is the shorthand for "confirm=true and dry_run=false",
		// which is the pair every builder requires before it hands out Real.
		rawArgs["confirm"] = true
		if !f.bool("dry-run") {
			rawArgs["dry_run"] = false
		}
	}
	if f.bool("dry-run") {
		rawArgs["dry_run"] = true
	}
	if _, ok := rawArgs["host"]; !ok || rawArgs["host"] == "" {
		return failResp(proto.OpExec, proto.ErrUsage, "host is required (--host H)")
	}
	argsJSON, err := json.Marshal(rawArgs)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	plan, err := safeops.Plan(name, argsJSON)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, name+": "+err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}

	execute := plan.Confirm && !plan.DryRun
	script := plan.Dry
	switch {
	case execute:
		script = safeops.LinuxGuard + plan.Real
	case plan.Guard != "":
		// Dry-run runs the read-only guard on the host so the caller sees the
		// guards' real verdicts, not a restatement of the plan.
		script = safeops.LinuxGuard + plan.Guard
	}
	resp := callAgent(context.Background(), ep, proto.Request{
		Op:              proto.OpExec,
		Host:            plan.Host,
		Source:          proto.SourceCLI,
		Tool:            name,
		Command:         []string{script},
		RequireApproval: execute,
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
	writeJSONLine(map[string]any{
		"ok":                true,
		"tool":              name,
		"host":              plan.Host,
		"dry_run":           !execute,
		"plan":              plan.Plan,
		"output":            resp.Stdout,
		"stderr":            resp.Stderr,
		"backup":            plan.Backup,
		"rollback":          plan.Rollback,
		"exit_code":         exitCode,
		"approval_required": execute,
		"approval":          resp.Approval,
		"duration_ms":       resp.DurationMs,
	})
	if exitCode != 0 {
		return proto.ExitRemote
	}
	return proto.ExitOK
}
