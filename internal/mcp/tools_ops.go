package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// opsToolDefs is the MCP face of the operations platform: one facts snapshot,
// one compliance check, and the runbook list/show/run trio. Everything under
// it is an ordinary ssh_exec with RequireApproval for the steps that change
// the host, so the daemon's policy, approval gate and audit trail still apply.
func opsToolDefs() []tool {
	return []tool{
		{
			Name: "facts_get",
			Description: "Collect (or read from the local cache) one snapshot of a server's operational facts: " +
				"OS, sshd version and effective configuration, sshd_config permissions and `sshd -t` status, " +
				"package version, reboot state, accounts (empty passwords, sudoers NOPASSWD), authorized keys, audit services, " +
				"listening sockets and firewall rules. The snapshot is cached per host on the machine running the agent; " +
				"refresh=true re-collects it over an ordinary exec.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"refresh": map[string]any{"type": "boolean", "description": "Re-collect instead of using the cached snapshot."},
			}, "host"),
		},
		{
			Name: "check_run",
			Description: "Evaluate a policy pack (or a profile of packs) against a server's facts and return findings " +
				"with PASS/FAIL/WARN/SKIP per check, the counts and a verdict. Packs live in ./.hufu/policies, " +
				"~/.hufu-ssh/policies or the packs built into the binary, so adding a check is a file, not a rebuild. " +
				"A missing fact is SKIP, never PASS. Uses the cached facts when present; refresh=true re-collects.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"pack":    str("Pack name, e.g. ssh-baseline or dengbao-l3 (use one of pack or profile)."),
				"profile": str("Profile name: runs every pack the profile lists."),
				"refresh": map[string]any{"type": "boolean", "description": "Re-collect the facts before evaluating."},
			}, "host"),
		},
		{
			Name:        "runbook_list",
			Description: "List the runbooks available on this machine: the ones in ./.hufu/runbooks, ~/.hufu-ssh/runbooks and the built-in ones, with their step count.",
			InputSchema: object(nil),
		},
		{
			Name:        "runbook_show",
			Description: "Show one runbook (id or file path) with its steps: which safe action, which check pack or which facts collection each step is.",
			InputSchema: object(map[string]any{
				"id": str("Runbook id or file path, from runbook_list."),
			}, "id"),
		},
		{
			Name: "runbook_run",
			Description: "Run a runbook against one server. dry_run defaults to true: only the read-only guards run and " +
				"nothing changes. With dry_run=false every changing step is an ordinary exec carrying RequireApproval, " +
				"so a human approves each step. A failing step stops the run; with on_failure=rollback the executed " +
				"steps are undone in LIFO order only when their runtime backup path was echoed, and the rest is " +
				"reported as manual (never executed automatically).",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"runbook": str("Runbook id or file path, from runbook_list."),
				"dry_run": map[string]any{"type": "boolean", "description": "Default true; false executes the changing steps (each one needs approval)."},
			}, "host", "runbook"),
		},
	}
}

// callOpsTool handles the operations tools. handled is false for every other
// name, so the server's dispatch can delegate.
func (s *Server) callOpsTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	switch name {
	case "facts_get":
		return s.opsFactsGet(ctx, raw), nil, true
	case "check_run":
		return s.opsCheckRun(ctx, raw), nil, true
	case "runbook_list":
		entries := runbook.List()
		return textResult(marshal(map[string]any{"ok": true, "runbooks": entries, "count": len(entries)}), false), nil, true
	case "runbook_show":
		return s.opsRunbookShow(raw), nil, true
	case "runbook_run":
		return s.opsRunbookRun(ctx, raw), nil, true
	}
	return nil, nil, false
}

func (s *Server) ensure(ctx context.Context) error {
	if s.cfg.Ensure == nil {
		return nil
	}
	return s.cfg.Ensure(ctx)
}

func ensureError(err error) any {
	return textResult(marshal(map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":    proto.ErrUnlockRequired,
			"message": err.Error(),
		},
	}), true)
}

// collectFacts returns a snapshot, from the cache or by running the collector
// over an ordinary OpExec.
func (s *Server) collectFacts(ctx context.Context, host string, refresh bool) (facts.Facts, any, bool) {
	if !refresh {
		if cached, err := facts.Load(host); err == nil {
			return cached, nil, true
		}
	}
	if err := s.ensure(ctx); err != nil {
		return facts.Facts{}, ensureError(err), false
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpExec,
		Host:      host,
		Source:    proto.SourceMCP,
		Tool:      "facts_get",
		SessionID: s.sid,
		Command:   []string{facts.CollectCommand},
		Timeout:   60,
	})
	if resp.Error != nil {
		return facts.Facts{}, s.render(resp), false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return facts.Facts{}, s.render(resp), false
	}
	snap := facts.Parse(resp.Stdout, time.Now())
	snap.Host = host
	if _, err := facts.Save(host, snap); err != nil {
		// The snapshot is still valid; the cache is best effort.
		_ = err
	}
	return snap, nil, true
}

func (s *Server) opsFactsGet(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Refresh bool   `json:"refresh"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	cached := false
	var snap facts.Facts
	if !a.Refresh {
		if c, err := facts.Load(a.Host); err == nil {
			snap, cached = c, true
		}
	}
	if !cached {
		got, errResult, ok := s.collectFacts(ctx, a.Host, true)
		if !ok {
			return errResult
		}
		snap = got
	}
	return textResult(marshal(map[string]any{
		"ok":           true,
		"host":         a.Host,
		"cached":       cached,
		"facts":        snap,
		"collected_at": snap.CollectedAt,
	}), false)
}

func (s *Server) opsCheckRun(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Pack    string `json:"pack"`
		Profile string `json:"profile"`
		Refresh bool   `json:"refresh"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	switch {
	case a.Pack == "" && a.Profile == "":
		return usageResult("one of pack or profile is required")
	case a.Pack != "" && a.Profile != "":
		return usageResult("pack and profile are mutually exclusive")
	}
	snap, errResult, ok := s.collectFacts(ctx, a.Host, a.Refresh)
	if !ok {
		return errResult
	}
	var (
		findings []checks.Finding
		ran      []string
		err      error
	)
	if a.Pack != "" {
		var p checks.Pack
		p, err = checks.LoadPack(a.Pack)
		if err == nil {
			findings = checks.RunPack(p, snap)
			ran = append(ran, p.ID)
		}
	} else {
		var p checks.Profile
		p, err = checks.LoadProfile(a.Profile)
		if err == nil {
			findings, err = checks.RunProfile(p, snap)
			ran = append(ran, p.Packs...)
		}
	}
	if err != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrConfig, "message": err.Error()},
		}), true)
	}
	counts := checks.Count(findings)
	verdict := "pass"
	if counts.Fail > 0 {
		verdict = "fail"
	}
	out := map[string]any{
		"ok":                 true,
		"host":               a.Host,
		"packs":              ran,
		"verdict":            verdict,
		"counts":             counts,
		"findings":           findings,
		"facts_collected_at": snap.CollectedAt,
	}
	if a.Pack != "" {
		out["pack"] = a.Pack
	} else {
		out["profile"] = a.Profile
	}
	return textResult(marshal(out), false)
}

func (s *Server) opsRunbookShow(raw json.RawMessage) any {
	var a struct {
		ID string `json:"id"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if strings.TrimSpace(a.ID) == "" {
		return usageResult("id is required")
	}
	rb, err := runbook.Resolve(a.ID)
	if err != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrConfig, "message": err.Error()},
		}), true)
	}
	return textResult(marshal(map[string]any{"ok": true, "runbook": rb}), false)
}

func (s *Server) opsRunbookRun(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Runbook string `json:"runbook"`
		DryRun  *bool  `json:"dry_run"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Runbook) == "" {
		return usageResult("host and runbook are required")
	}
	// An MCP client is not a human sitting at the approval dialog: dry_run is
	// the default so a model has to say explicitly that it wants changes, and
	// even then every changing step still waits for a human approval.
	dryRun := true
	if a.DryRun != nil {
		dryRun = *a.DryRun
	}
	rb, err := runbook.Resolve(a.Runbook)
	if err != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrConfig, "message": err.Error()},
		}), true)
	}
	runID := fmt.Sprintf("mcp-%s-%s", rb.ID, time.Now().UTC().Format("20060102-150405"))
	exec := func(ctx context.Context, host, script string, execute bool, tool, sessionID string) runbook.StepOutput {
		if err := s.ensure(ctx); err != nil {
			return runbook.StepOutput{ErrorCode: proto.ErrUnlockRequired, ErrorMessage: err.Error()}
		}
		resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
			Op:              proto.OpExec,
			Host:            host,
			Source:          proto.SourceMCP,
			Tool:            tool,
			SessionID:       sessionID,
			Command:         []string{script},
			RequireApproval: execute,
		})
		return opStepOutput(resp)
	}
	collect := func(ctx context.Context, host, tool, sessionID string) (facts.Facts, runbook.StepOutput) {
		if err := s.ensure(ctx); err != nil {
			return facts.Facts{}, runbook.StepOutput{ErrorCode: proto.ErrUnlockRequired, ErrorMessage: err.Error()}
		}
		resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
			Op:        proto.OpExec,
			Host:      host,
			Source:    proto.SourceMCP,
			Tool:      tool,
			SessionID: sessionID,
			Command:   []string{facts.CollectCommand},
			Timeout:   60,
		})
		out := opStepOutput(resp)
		if out.ErrorCode != "" || out.ExitCode != 0 {
			return facts.Facts{}, out
		}
		snap := facts.Parse(resp.Stdout, time.Now())
		snap.Host = host
		return snap, out
	}
	ex := &runbook.Executor{Host: a.Host, RunID: runID, Exec: exec, Collect: collect}
	rep := ex.Run(ctx, rb, runbook.Options{DryRun: dryRun})
	return textResult(marshal(rep), rep.Result != runbook.ResultOK)
}

func opStepOutput(resp proto.Response) runbook.StepOutput {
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
