// Package cluster runs one task over many hosts: the scheduler, the per-row
// matrix and the two tasks a cluster run does — a shell command and a runbook.
//
// It is pure orchestration: it never dials a host itself. The caller hands in
// a Call (client.Call with the endpoint bound) and every request goes out as
// an ordinary proto.OpExec tagged with the cluster task's Source, SessionID
// and a Tool name, so the daemon's shell policy, approval gate and audit trail
// see a cluster run exactly like a hand-run command.
package cluster

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// Task kinds.
const (
	KindCommand = "command"
	KindRunbook = "runbook"
)

// Tool labels the requests of a cluster run carry in the audit trail. The
// runbook steps go out with runbook_step (a runbook's own step tool is folded
// into the summary rather than the wire), everything else says cluster_run.
const (
	ToolCommand     = "cluster_run"
	ToolRunbookStep = "runbook_step"
)

// runbookSummaryLimit caps what a runbook row carries in the matrix (the
// result line and one line per step): a huge runbook must not turn the matrix
// into a megabyte of JSON.
const runbookSummaryLimit = 2048

// Task is what a cluster run executes on every target: one shell command, or
// one runbook.
type Task struct {
	Kind    string // KindCommand | KindRunbook
	Command string // KindCommand: shell line, run by the remote user's shell
	Runbook string // KindRunbook: runbook id or file path (runbook.Resolve)
	DryRun  bool   // KindRunbook: read-only guards only
}

// Options tunes a cluster run.
type Options struct {
	Concurrency  int // 0 = DefaultBatchConcurrency
	FailFast     bool
	BatchSize    int // >0: waves of this many hosts
	PauseBetween time.Duration
	Timeout      time.Duration // per host (0 = none)
	Source       string        // proto.SourceCLI / SourceGUI / SourceAI / SourceMCP
	SessionID    string        // cluster task id, carried on every request (audit trace)
	ReportDir    string        // runbook report dir (optional)
	// RequireApproval asks the daemon to put a human in front of every
	// changing request of this run (a command exec; a runbook step that
	// executes), even when the host and AI approval policies are quiet. It is
	// what a model-driven run (cluster_run) sets so "confirm=true" can never
	// mean "no approval needed"; a human-driven CLI run leaves it false and
	// keeps the host policy. It can never lower the policy.
	RequireApproval bool
	// BeforeHost, when set, is called by one host's worker just before that
	// host's row runs; the release it returns is called when the row is
	// finished, whatever the outcome (ok, failed, skipped or cancelled). The
	// daemon takes the per-host change lock here: one host at a time, per
	// host, so a host that is busy never holds up the other hosts of the run
	// (design #225 K4). An error makes the row failed, or cancelled when the
	// context is done.
	BeforeHost func(ctx context.Context, host string) (release func(), err error)
	// OnRow, when set, is called as each host's row is finished (see
	// BatchOptions.OnRow): the daemon publishes the row while the run goes on.
	OnRow func(row BatchResult)
}

// Call sends one proto.Request to the daemon (client.Call with the endpoint
// bound). A daemon that is down or locked answers with a Response carrying an
// Error, so Call never needs a second error channel.
type Call func(ctx context.Context, req proto.Request) proto.Response

// Run executes t on every target and returns one row per host, in selection
// order. The scheduling — concurrency, fail-fast, rolling batches and the
// pause between them — is RunTasks, the same runner `exec --hosts`
// uses, so the two matrices agree on every status.
//
// Run does not Ensure the agent or unlock the vault: the Call the caller hands
// in already knows its endpoint, and a locked agent answers with its own error
// row per host.
//
// A task that cannot run at all (an empty command, an unknown kind, a runbook
// that does not resolve) is not an early error: every target gets a failed row
// carrying the reason, so the matrix has the same shape as any other run and
// the caller reports the mistake per host rather than as an empty result.
func Run(ctx context.Context, targets []string, t Task, call Call, opts Options) BatchReport {
	batchOpts := BatchOptions{
		Concurrency:  opts.Concurrency,
		FailFast:     opts.FailFast,
		BatchSize:    opts.BatchSize,
		PauseBetween: opts.PauseBetween,
		OnRow:        opts.OnRow,
	}

	// Resolve the task once, before any host runs: a bad runbook reference or
	// an empty command is the same for every target.
	var (
		rb     runbook.Runbook
		reason string
	)
	switch t.Kind {
	case KindCommand:
		if strings.TrimSpace(t.Command) == "" {
			reason = "cluster run: the command is empty"
		}
	case KindRunbook:
		resolved, err := runbook.Resolve(t.Runbook)
		if err != nil {
			reason = err.Error()
		} else {
			rb = resolved
		}
	default:
		reason = fmt.Sprintf("cluster run: unknown task kind %q (want %q or %q)", t.Kind, KindCommand, KindRunbook)
	}
	if reason != "" {
		report, _ := RunTasks(ctx, targets, batchOpts, func(_ context.Context, host string) BatchResult {
			return BatchResult{Host: host, Status: BatchFailed, Error: reason}
		})
		return report
	}

	// The audit trace of a runbook is per host (one run per host), so the
	// session id carries the host beside the task id; a plain command run is
	// one session.
	base := strings.TrimSpace(opts.SessionID)
	if base == "" {
		base = "cluster"
	}

	task := func(hctx context.Context, host string) BatchResult {
		// The per-host hook runs BEFORE the timeout is armed: a host that has
		// to wait for its change lock must not spend its own budget while it
		// waits (design #225). One host holds one lock, so there is no
		// hold-and-wait and no ordering to arrange.
		if opts.BeforeHost != nil {
			release, err := opts.BeforeHost(hctx, host)
			if err != nil {
				status := BatchFailed
				if hctx.Err() != nil {
					status = BatchCancelled
				}
				return BatchResult{Host: host, Status: status, Error: err.Error()}
			}
			if release != nil {
				defer release()
			}
		}
		// opts.Timeout is a per-host budget: one slow host must not cut the
		// others short, so the deadline is put on this host's context (it
		// bounds the command, or the whole runbook that runs on the host).
		if opts.Timeout > 0 {
			var cancel context.CancelFunc
			hctx, cancel = context.WithTimeout(hctx, opts.Timeout)
			defer cancel()
		}
		if t.Kind == KindRunbook {
			return runRunbook(hctx, host, rb, t, call, opts, base)
		}
		return runCommand(hctx, host, t, call, opts)
	}

	report, _ := RunTasks(ctx, targets, batchOpts, task)
	return report
}

// runCommand runs the shell line on one host through OpExec. The response
// mapping is ExecTask — the one `exec --hosts` uses — so a non-zero
// remote exit code is a failed row and a transport or policy error keeps its
// code and message.
func runCommand(ctx context.Context, host string, t Task, call Call, opts Options) BatchResult {
	perHost := func(ctx context.Context, _ string) proto.Response {
		return call(ctx, proto.Request{
			Op:              proto.OpExec,
			Host:            host,
			Source:          opts.Source,
			Tool:            ToolCommand,
			SessionID:       opts.SessionID,
			Command:         []string{t.Command},
			Timeout:         requestTimeout(ctx),
			RequireApproval: opts.RequireApproval,
		})
	}
	return ExecTask(perHost)(ctx, host)
}

// requestTimeout turns the host's remaining deadline into the daemon's own
// Timeout (whole seconds, rounded up).
//
// The daemon's handleExec only honours req.Timeout, and it runs each request on
// context.Background(): a client context that expires stops us waiting but
// leaves the remote command running (and a runbook step's script too). So the
// per-host budget has to travel to the daemon, exactly as `exec --hosts
// --timeout S` already does. Without a deadline there is nothing to send (0
// keeps the daemon's own default).
func requestTimeout(ctx context.Context) int {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		// Already expired: ask the daemon to stop the command at once rather
		// than letting it run unbounded.
		return 1
	}
	secs := int(math.Ceil(remaining.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return secs
}

// runRunbook runs one runbook against one host through runbook.Executor, the
// same kernel `hufu-ssh run` and the window use:
//
//   - every safe/check/facts step becomes an OpExec tagged with the cluster's
//     Source and the per-host SessionID (base + "-" + host), Tool runbook_step
//     for the step scripts and the runbook's own tool name for a facts
//     collection;
//   - a real step carries RequireApproval (execute), exactly as runcmd.go does,
//     so a human approves every changing step; a dry-run guard does not;
//   - the row is failed when the report's Result is failed or blocked, ok
//     otherwise; its Error is the report's error and its Stdout is the short
//     summary (the result line plus one line per step).
func runRunbook(ctx context.Context, host string, rb runbook.Runbook, t Task, call Call, opts Options, base string) BatchResult {
	session := base + "-" + host
	runID := runIDFor(base, rb.ID, host)
	exec := func(ctx context.Context, host, script string, execute bool, _ string, _ string) runbook.StepOutput {
		resp := call(ctx, proto.Request{
			Op:              proto.OpExec,
			Host:            host,
			Source:          opts.Source,
			Tool:            ToolRunbookStep,
			SessionID:       session,
			Command:         []string{script},
			RequireApproval: execute || opts.RequireApproval,
			// The daemon stops a step that runs past the host's remaining
			// budget: a client context alone would leave the remote script
			// running (see requestTimeout).
			Timeout: requestTimeout(ctx),
		})
		return stepOutput(resp)
	}
	collect := func(ctx context.Context, host, tool, _ string) (facts.Facts, runbook.StepOutput) {
		resp := call(ctx, proto.Request{
			Op:        proto.OpExec,
			Host:      host,
			Source:    opts.Source,
			Tool:      tool,
			SessionID: session,
			Command:   []string{facts.CollectCommand},
			Timeout:   requestTimeout(ctx),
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
	rep := ex.Run(ctx, rb, runbook.Options{DryRun: t.DryRun, ReportDir: opts.ReportDir})
	status := BatchOK
	switch rep.Result {
	case runbook.ResultFailed, runbook.ResultBlocked:
		status = BatchFailed
	}
	return BatchResult{
		Host:   host,
		Status: status,
		Stdout: runbookRowSummary(rep),
		Error:  rep.Error,
	}
}

// stepOutput is the runbook kernel's view of one daemon response.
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

// runbookRowSummary is what a runbook row shows in the matrix: the run's
// result line, then one line per step ("#i name state", numbered from 1 as a
// reader counts them), cut to runbookSummaryLimit bytes on a rune boundary.
func runbookRowSummary(rep runbook.Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "结果：%s\n", rep.Result)
	for _, st := range rep.Steps {
		name := strings.TrimSpace(st.Name)
		if name == "" {
			name = st.Kind
		}
		fmt.Fprintf(&b, "#%d %s %s\n", st.Index+1, name, st.State)
	}
	s := strings.TrimRight(b.String(), "\n")
	if len(s) <= runbookSummaryLimit {
		return s
	}
	cut := runbookSummaryLimit - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// runIDFor names one host's runbook run: the cluster task id, the runbook id
// and the host, with anything that is not a letter, a digit, '.', '_' or '-'
// turned into '-'. A runbook writes <run_id>.json into ReportDir, and a host
// alias such as deploy@10.0.0.5:22 must not turn into a path (or, on Windows,
// a file name holding a ':').
func runIDFor(base, runbookID, host string) string {
	raw := base + "-" + runbookID + "-" + host
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}
