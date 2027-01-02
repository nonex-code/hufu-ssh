package main

import (
	"context"
	"fmt"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// cmdRun serves:
//
//	hufu-ssh run list
//	hufu-ssh run <host> <file|id> [--dry-run] [--report DIR] [--endpoint ADDR]
//
// Every step of the runbook becomes one ordinary proto.OpExec, so the shell
// policy, the approval gate and the audit trail see the steps exactly like a
// hand-run command; the session id is the run id, so the whole runbook is one
// trace in the audit log. --dry-run runs only the read-only guards.
func cmdRun(args []string) int {
	if len(args) > 0 && args[0] == "list" {
		entries := runbook.List()
		return writeJSONLine(map[string]any{"ok": true, "runbooks": entries, "count": len(entries)})
	}
	spec := map[string]bool{"endpoint": true, "dry-run": false, "report": true}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 2 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh run <host> <file|id> [--dry-run] [--report DIR] [--endpoint ADDR]")
	}
	host, ref := f.pos[0], f.pos[1]
	rb, err := runbook.Resolve(ref)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}

	runID := fmt.Sprintf("run-%s-%s", rb.ID, time.Now().UTC().Format("20060102-150405"))
	// On a network endpoint the runbook runs on the server as a job (#115); the
	// report printed and the exit code are the same as the local path's.
	if ep.Network == ipc.NetworkTLS {
		args := map[string]any{
			"host": host, "runbook": ref, "run_id": runID,
			"dry_run": f.bool("dry-run"), "report_dir": f.str("report", ""),
		}
		rep, jobResp, status := runbookRunJob(context.Background(), ep, host, runID, args)
		switch status {
		case jobStatusDone:
			if code := writeJSONLine(rep); code != proto.ExitOK {
				return code
			}
			return runbookExit(rep)
		case jobStatusError:
			return emit(jobResp)
		}
		// jobStatusUnsupported: a server without jobs; run it from here.
	}
	exec := func(ctx context.Context, host, script string, execute bool, tool, sessionID string) runbook.StepOutput {
		resp := callAgent(ctx, ep, proto.Request{
			Op:              proto.OpExec,
			Host:            host,
			Source:          proto.SourceCLI,
			Tool:            tool,
			SessionID:       sessionID,
			Command:         []string{script},
			RequireApproval: execute,
		})
		return stepOutputFrom(resp)
	}
	collect := func(ctx context.Context, host, tool, sessionID string) (facts.Facts, runbook.StepOutput) {
		resp := callAgent(ctx, ep, proto.Request{
			Op:        proto.OpExec,
			Host:      host,
			Source:    proto.SourceCLI,
			Tool:      tool,
			SessionID: sessionID,
			Command:   []string{facts.CollectCommand},
			Timeout:   60,
		})
		out := stepOutputFrom(resp)
		if out.ErrorCode != "" || out.ExitCode != 0 {
			return facts.Facts{}, out
		}
		snap := facts.Parse(resp.Stdout, time.Now())
		snap.Host = host
		return snap, out
	}
	ex := &runbook.Executor{Host: host, RunID: runID, Exec: exec, Collect: collect}
	rep := ex.Run(context.Background(), rb, runbook.Options{
		DryRun:    f.bool("dry-run"),
		ReportDir: f.str("report", ""),
	})
	if rep.Error != "" && len(rep.Steps) == 0 {
		// Validation failed before anything ran: answer with the standard
		// error envelope instead of an empty report.
		return failResp(proto.OpExec, proto.ErrConfig, rep.Error)
	}
	if code := writeJSONLine(rep); code != proto.ExitOK {
		return code
	}
	return runbookExit(rep)
}

// runbookExit turns a finished runbook report into the process exit code: a
// blocked run exits 5, any other failure 3.
func runbookExit(rep runbook.Report) int {
	switch rep.Result {
	case runbook.ResultBlocked:
		return proto.ExitBlocked
	case runbook.ResultFailed:
		return proto.ExitRemote
	}
	return proto.ExitOK
}

func stepOutputFrom(resp proto.Response) runbook.StepOutput {
	out := runbook.StepOutput{
		Stdout:     resp.Stdout,
		Stderr:     resp.Stderr,
		Approval:   resp.Approval,
		DurationMs: resp.DurationMs,
	}
	if resp.ExitCode != nil {
		out.ExitCode = *resp.ExitCode
	}
	if resp.Error != nil {
		out.ErrorCode = resp.Error.Code
		out.ErrorMessage = resp.Error.Message
	}
	return out
}
