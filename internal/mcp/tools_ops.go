package mcp

import (
	"context"
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// opsToolDefs is the MCP face of the operations platform: one facts snapshot,
// one compliance check, and the runbook list/show/run trio. The behaviour
// lives in internal/opstools, shared with the in-app AI engine; this file only
// declares the tools and decodes their arguments. Everything under it is an
// ordinary ssh_exec with RequireApproval for the steps that change the host,
// so the daemon's policy, approval gate and audit trail still apply.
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
				"reported as manual (never executed automatically). " +
				"The AI participation gate also applies (the runbook's own ai declaration and its steps' ai, else " +
				"ai.policy.participation; default ask): under ask or deny a dry_run=false call is refused (blocked) and " +
				"a human runs it in the window; this MCP process must be explicitly allowed to execute changes.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"runbook": str("Runbook id or file path, from runbook_list."),
				"dry_run": map[string]any{"type": "boolean", "description": "Default true; false executes the changing steps (each one needs approval)."},
			}, "host", "runbook"),
		},
	}
}

// opsDeps is this server's side of the shared operations tools: the MCP
// transport, the mcp traffic label and this session's id.
func (s *Server) opsDeps() opstools.Deps {
	return opstools.Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			return client.Call(ctx, s.cfg.Endpoint, req)
		},
		Source:    proto.SourceMCP,
		SessionID: s.sid,
		Ensure:    s.ensure,
		RunPrefix: "mcp",
	}
}

// opsResult renders a shared result in the MCP text-result shape.
func opsResult(r opstools.Result) any {
	return textResult(marshal(r.Value), r.IsError)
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
		return opsResult(opstools.RunbookList()), nil, true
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

func (s *Server) opsFactsGet(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Refresh bool   `json:"refresh"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return opsResult(opstools.Usage(rerr.Message))
	}
	return opsResult(opstools.FactsGet(ctx, s.opsDeps(), a.Host, a.Refresh))
}

func (s *Server) opsCheckRun(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Pack    string `json:"pack"`
		Profile string `json:"profile"`
		Refresh bool   `json:"refresh"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return opsResult(opstools.Usage(rerr.Message))
	}
	return opsResult(opstools.CheckRun(ctx, s.opsDeps(), opstools.CheckArgs{
		Host: a.Host, Pack: a.Pack, Profile: a.Profile, Refresh: a.Refresh,
	}))
}

func (s *Server) opsRunbookShow(raw json.RawMessage) any {
	var a struct {
		ID string `json:"id"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return opsResult(opstools.Usage(rerr.Message))
	}
	return opsResult(opstools.RunbookShow(a.ID))
}

func (s *Server) opsRunbookRun(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Runbook string `json:"runbook"`
		DryRun  *bool  `json:"dry_run"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return opsResult(opstools.Usage(rerr.Message))
	}
	// An MCP client is not a human sitting at the approval dialog: dry_run is
	// the default so a model has to say explicitly that it wants changes, and
	// even then every changing step still waits for a human approval.
	dryRun := true
	if a.DryRun != nil {
		dryRun = *a.DryRun
	}
	return opsResult(opstools.RunbookRun(ctx, s.opsDeps(), a.Host, a.Runbook, dryRun))
}
