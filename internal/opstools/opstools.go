// Package opstools is the one implementation of the operations tools the
// repository exposes to a model: facts_get, check_run and the runbook
// list/show/run trio. The MCP server (internal/mcp) and the in-app AI engine
// (internal/ai) both call this package, each supplying its own transport, its
// own traffic label (proto.SourceMCP / proto.SourceAI) and its own session id.
// Everything else — argument validation, the facts cache, pack/profile
// evaluation, the runbook executor wiring, the JSON shape of a success and the
// error codes — lives here so the two faces cannot drift apart.
//
// Every remote step is an ordinary proto.OpExec carrying the caller's Source,
// so the daemon's policy, approval gate and audit trail remain the single
// path. A runbook_run with dryRun=false asks for RequireApproval on every
// changing step; nothing here opens a connection of its own or bypasses policy.
package opstools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// Call sends one proto.Request to the daemon. The MCP server passes
// client.Call; the AI engine passes its gated callAI. This package never dials
// anything itself.
type Call func(ctx context.Context, req proto.Request) proto.Response

// Deps is what one front end supplies for the shared operations tools.
type Deps struct {
	// Call is the transport; every request is built here and sent through it.
	Call Call
	// Source is the traffic label recorded in every request (proto.SourceMCP
	// or proto.SourceAI) so the daemon's policy applies the right rule set.
	Source string
	// SessionID is the caller's session, carried for the audit trail.
	SessionID string
	// Ensure, when set, is called before any request. The MCP server uses it
	// to unlock the vault on demand; the AI engine leaves it nil.
	Ensure func(ctx context.Context) error
	// RunPrefix names the runbook run id ("mcp", "ai", ...).
	RunPrefix string
}

// Result is one answer in the exact JSON shape both front ends print: Value is
// what gets marshalled, IsError is the isError flag of the MCP result, and
// ErrText is the human-readable failure for a caller that returns a Go error
// instead of the JSON body.
type Result struct {
	Value   any
	IsError bool
	ErrText string
}

// Message returns the failure text of an error result ("" otherwise).
func (r Result) Message() string { return r.ErrText }

// Usage builds a usage error result: code proto.ErrUsage, message msg.
func Usage(msg string) Result { return errorResult(proto.ErrUsage, msg) }

// Fail builds an error result with the given code and message. A front end
// that cannot decode its own arguments uses it to answer in the same shape.
func Fail(code, msg string) Result { return errorResult(code, msg) }

func errorResult(code, msg string) Result {
	return Result{
		Value: map[string]any{
			"ok":    false,
			"error": map[string]any{"code": code, "message": msg},
		},
		IsError: true,
		ErrText: msg,
	}
}

// daemonDownNote explains a daemon_unavailable error the way a model can act
// on it. It used to live in the MCP renderer; both faces now share it.
const daemonDownNote = "the hufu-ssh agent stopped or the vault is locked. " +
	"Ask the user to unlock it (hufu-ssh starts the agent on demand). "

// responseResult wraps a whole proto.Response the way the MCP renderer did:
// the response itself is the payload and only an error object sets IsError
// (a non-zero remote exit code is a legitimate result, not a transport error).
func responseResult(resp proto.Response) Result {
	if resp.Error != nil && resp.Error.Code == proto.ErrDaemonDown {
		e := *resp.Error
		e.Message = daemonDownNote + e.Message
		resp.Error = &e
	}
	r := Result{Value: resp, IsError: resp.Error != nil}
	switch {
	case resp.Error != nil:
		r.ErrText = resp.Error.Message
	case resp.ExitCode != nil && *resp.ExitCode != 0:
		r.ErrText = fmt.Sprintf("exit %d: %s", *resp.ExitCode, strings.TrimSpace(resp.Stdout))
	}
	return r
}

// ensure runs the caller's unlock hook, if it has one.
func ensure(ctx context.Context, d Deps) error {
	if d.Ensure == nil {
		return nil
	}
	return d.Ensure(ctx)
}

// collectFacts returns a snapshot from the cache (when refresh is false) or by
// running facts.CollectCommand over an ordinary OpExec.
func collectFacts(ctx context.Context, d Deps, host string, refresh bool) (facts.Facts, Result, bool) {
	if !refresh {
		if cached, err := facts.Load(host); err == nil {
			return cached, Result{}, true
		}
	}
	if err := ensure(ctx, d); err != nil {
		return facts.Facts{}, errorResult(proto.ErrUnlockRequired, err.Error()), false
	}
	resp := d.Call(ctx, proto.Request{
		Op:        proto.OpExec,
		Host:      host,
		Source:    d.Source,
		Tool:      "facts_get",
		SessionID: d.SessionID,
		Command:   []string{facts.CollectCommand},
		Timeout:   60,
	})
	if resp.Error != nil {
		return facts.Facts{}, responseResult(resp), false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return facts.Facts{}, responseResult(resp), false
	}
	snap := facts.Parse(resp.Stdout, time.Now())
	snap.Host = host
	if _, err := facts.Save(host, snap); err != nil {
		// The snapshot is still valid; the cache is best effort.
		_ = err
	}
	return snap, Result{}, true
}

// FactsGet answers facts_get: one cached or freshly collected snapshot.
func FactsGet(ctx context.Context, d Deps, host string, refresh bool) Result {
	if strings.TrimSpace(host) == "" {
		return Usage("host is required")
	}
	cached := false
	var snap facts.Facts
	if !refresh {
		if c, err := facts.Load(host); err == nil {
			snap, cached = c, true
		}
	}
	if !cached {
		got, res, ok := collectFacts(ctx, d, host, true)
		if !ok {
			return res
		}
		snap = got
	}
	return Result{Value: map[string]any{
		"ok":           true,
		"host":         host,
		"cached":       cached,
		"facts":        snap,
		"collected_at": snap.CollectedAt,
	}}
}

// CheckArgs are the arguments of check_run: one pack or one profile.
type CheckArgs struct {
	Host    string
	Pack    string
	Profile string
	Refresh bool
}

// CheckRun answers check_run: load one pack or profile, evaluate it against the
// host's facts and return the findings with their counts and verdict.
func CheckRun(ctx context.Context, d Deps, a CheckArgs) Result {
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	switch {
	case a.Pack == "" && a.Profile == "":
		return Usage("one of pack or profile is required")
	case a.Pack != "" && a.Profile != "":
		return Usage("pack and profile are mutually exclusive")
	}
	snap, res, ok := collectFacts(ctx, d, a.Host, a.Refresh)
	if !ok {
		return res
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
		return errorResult(proto.ErrConfig, err.Error())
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
	return Result{Value: out}
}

// RunbookList answers runbook_list: every runbook on this machine.
func RunbookList() Result {
	entries := runbook.List()
	return Result{Value: map[string]any{"ok": true, "runbooks": entries, "count": len(entries)}}
}

// RunbookShow answers runbook_show: one runbook with its steps.
func RunbookShow(id string) Result {
	if strings.TrimSpace(id) == "" {
		return Usage("id is required")
	}
	rb, err := runbook.Resolve(id)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	return Result{Value: map[string]any{"ok": true, "runbook": rb}}
}

// RunbookRun answers runbook_run. dryRun is decided by the caller: the MCP
// tool defaults dry_run to true and the AI tool additionally requires
// confirm=true, but once here every changing step runs as an ordinary OpExec
// carrying RequireApproval, so a human still approves each one.
func RunbookRun(ctx context.Context, d Deps, host, runbookRef string, dryRun bool) Result {
	if strings.TrimSpace(host) == "" || strings.TrimSpace(runbookRef) == "" {
		return Usage("host and runbook are required")
	}
	rb, err := runbook.Resolve(runbookRef)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	// The runbook's ai declaration (step-level overriding the runbook-level
	// one, fused with the global setting) decides how far the AI may go:
	// deny refuses the call outright, ask allows only the dry run, allow keeps
	// the old behaviour — and every changing step still asks a human through
	// RequireApproval below.
	mode := runbook.AIMode(rb, participationFor(d))
	if dec := DecideWrite(mode, !dryRun, "runbook "+rb.ID); !dec.Allowed {
		return Result{
			Value: map[string]any{
				"ok":      false,
				"runbook": rb.ID,
				"ai": map[string]any{
					"declared": rb.AI,
					"mode":     dec.Mode,
					"global":   participationFor(d),
					"execute":  !dryRun,
				},
				"error": map[string]any{"code": dec.Code, "message": dec.Message},
			},
			IsError: true,
			ErrText: dec.Message,
		}
	}
	prefix := d.RunPrefix
	if prefix == "" {
		prefix = "ops"
	}
	runID := fmt.Sprintf("%s-%s-%s", prefix, rb.ID, time.Now().UTC().Format("20060102-150405"))
	exec := func(ctx context.Context, host, script string, execute bool, tool, sessionID string) runbook.StepOutput {
		if err := ensure(ctx, d); err != nil {
			return runbook.StepOutput{ErrorCode: proto.ErrUnlockRequired, ErrorMessage: err.Error()}
		}
		resp := d.Call(ctx, proto.Request{
			Op:              proto.OpExec,
			Host:            host,
			Source:          d.Source,
			Tool:            tool,
			SessionID:       sessionID,
			Command:         []string{script},
			RequireApproval: execute,
		})
		return stepOutput(resp)
	}
	collect := func(ctx context.Context, host, tool, sessionID string) (facts.Facts, runbook.StepOutput) {
		if err := ensure(ctx, d); err != nil {
			return facts.Facts{}, runbook.StepOutput{ErrorCode: proto.ErrUnlockRequired, ErrorMessage: err.Error()}
		}
		resp := d.Call(ctx, proto.Request{
			Op:        proto.OpExec,
			Host:      host,
			Source:    d.Source,
			Tool:      tool,
			SessionID: sessionID,
			Command:   []string{facts.CollectCommand},
			Timeout:   60,
		})
		out := stepOutput(resp)
		if out.ErrorCode != "" || out.ExitCode != 0 {
			return facts.Facts{}, out
		}
		snap := facts.Parse(resp.Stdout, time.Now())
		snap.Host = host
		return snap, out
	}
	ex := &runbook.Executor{Host: host, RunID: runID, Exec: exec, Collect: collect}
	rep := ex.Run(ctx, rb, runbook.Options{DryRun: dryRun})
	res := Result{Value: rep, IsError: rep.Result != runbook.ResultOK, ErrText: rep.Error}
	if res.IsError && res.ErrText == "" {
		res.ErrText = fmt.Sprintf("runbook %s finished with result %s", rb.ID, rep.Result)
	}
	return res
}

// stepOutput turns one proto.Response into what the runbook executor records.
func stepOutput(resp proto.Response) runbook.StepOutput {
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
