package runbook

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// RollbackStatus is what the report says about undoing the steps that already
// changed the host. The value domain is fixed to these four (plan-3 §2.3):
//
//	none     nothing had to be rolled back, or everything that had to be was
//	partial  some steps rolled back automatically, others need a human
//	failed   a rollback script itself failed
//	manual   only manual rollback is left (no runtime backup path was available)
type RollbackStatus string

// Rollback statuses in the report.
const (
	RollbackNone    RollbackStatus = "none"
	RollbackPartial RollbackStatus = "partial"
	RollbackFailed  RollbackStatus = "failed"
	RollbackManual  RollbackStatus = "manual"
)

// Run results.
const (
	ResultOK      = "ok"
	ResultFailed  = "failed"
	ResultBlocked = "blocked"
)

// StepReport.State values.
const (
	StateOK     = "ok"
	StateDryRun = "dry_run"
	StateFailed = "failed"
	// StateRunning is not a report state: it is what Options.OnStep passes
	// for the step that is executing right now.
	StateRunning = "running"
)

// StepReport.RollbackState values ("" means there was nothing to undo).
const (
	RollbackStepDone   = "done"
	RollbackStepFailed = "failed"
	RollbackStepManual = "manual"
)

// StepOutput is what one ExecFunc returned for one script.
type StepOutput struct {
	Stdout       string
	Stderr       string
	ExitCode     int
	Approval     string
	ErrorCode    string
	ErrorMessage string
	DurationMs   int64
}

// ExecFunc runs one script on the host through the daemon. execute=false is
// the read-only path (dry-run guard); execute=true asks for approval. Every
// call is an ordinary proto.OpExec, so policy, approval and audit still apply.
type ExecFunc func(ctx context.Context, host, script string, execute bool, tool, sessionID string) StepOutput

// FactsFunc collects a facts snapshot (one OpExec of facts.CollectCommand).
type FactsFunc func(ctx context.Context, host, tool, sessionID string) (facts.Facts, StepOutput)

// Options are the run-level switches.
type Options struct {
	// DryRun runs only the read-only guards: no real script, no rollback.
	DryRun bool
	// ReportDir, when set, receives <run_id>.json with the whole report.
	ReportDir string
	// Now is a test seam.
	Now func() time.Time
	// OnStep, when set, is called as each step starts (StateRunning) and as
	// it finishes (its StepReport.State), so a front end can show progress
	// while Run is still going. It is called on the goroutine that called
	// Run and never for steps that did not run; a front end with a UI thread
	// must hop to it itself. Nil is the old behaviour: report only.
	OnStep func(index int, state string)
}

// Executor runs runbooks for one host.
type Executor struct {
	Host    string
	RunID   string
	Exec    ExecFunc
	Collect FactsFunc
}

// Report is the whole run, one JSON object.
type Report struct {
	RunID      string         `json:"run_id"`
	Host       string         `json:"host"`
	Runbook    string         `json:"runbook"`
	Title      string         `json:"title,omitempty"`
	DryRun     bool           `json:"dry_run"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt time.Time      `json:"finished_at"`
	Result     string         `json:"result"`
	Rollback   RollbackStatus `json:"rollback"`
	// Semantic is true when every step was understood by the kernel (safe,
	// check, facts). Batch 1 has no exec step, so it is always true; the field
	// is what a future blind exec step would have to set to false.
	Semantic   bool         `json:"semantic"`
	Steps      []StepReport `json:"steps"`
	Error      string       `json:"error,omitempty"`
	ReportPath string       `json:"report_path,omitempty"`
}

// StepReport is one step's outcome.
type StepReport struct {
	Index         int              `json:"index"`
	Name          string           `json:"name,omitempty"`
	Kind          string           `json:"kind"`
	Safe          string           `json:"safe,omitempty"`
	Check         string           `json:"check,omitempty"`
	Plan          []string         `json:"plan,omitempty"`
	DryRun        bool             `json:"dry_run"`
	Output        string           `json:"output,omitempty"`
	Backup        string           `json:"backup,omitempty"`
	BackupPath    string           `json:"backup_path,omitempty"`
	Rollback      string           `json:"rollback,omitempty"`
	RollbackState string           `json:"rollback_state,omitempty"`
	ExitCode      int              `json:"exit_code"`
	DurationMs    int64            `json:"duration_ms,omitempty"`
	Findings      []checks.Finding `json:"findings,omitempty"`
	Counts        *checks.Counts   `json:"counts,omitempty"`
	Err           string           `json:"err,omitempty"`
	State         string           `json:"state"`
}

// frame is one executed safe step that changed (or would have changed) the
// host, kept so a failure can undo it.
type frame struct {
	stepIndex  int
	safe       string
	args       json.RawMessage
	spec       *safeops.Spec
	backupPath string
}

// Run executes a runbook step by step. A failing step stops the run; with
// on_failure=rollback the executed steps are undone in LIFO order, but only
// the ones whose backup path could be read from the step's own output. The
// rest is reported as manual and is never executed automatically.
func (e *Executor) Run(ctx context.Context, r Runbook, opts Options) Report {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	rep := Report{
		RunID: e.RunID, Host: e.Host, Runbook: r.ID, Title: r.Title,
		DryRun: opts.DryRun, StartedAt: now(), Semantic: true, Rollback: RollbackNone,
	}
	if err := Validate(r); err != nil {
		rep.Result = ResultFailed
		rep.Error = err.Error()
		rep.FinishedAt = now()
		return rep
	}
	if e.Exec == nil {
		rep.Result = ResultFailed
		rep.Error = "no executor configured"
		rep.FinishedAt = now()
		return rep
	}

	var (
		stack   []frame
		manual  []frame
		stopped bool
		blocked bool
	)
	for i, step := range r.Steps {
		if opts.OnStep != nil {
			opts.OnStep(i, StateRunning)
		}
		sr, fr, stop, blk := e.runStep(ctx, step, i, opts.DryRun)
		if opts.OnStep != nil {
			opts.OnStep(i, sr.State)
		}
		rep.Steps = append(rep.Steps, sr)
		if blk {
			blocked = true
		}
		if stop {
			stopped = true
			break
		}
		if fr != nil {
			if fr.backupPath != "" {
				stack = append(stack, *fr)
			} else {
				manual = append(manual, *fr)
			}
		}
	}

	if stopped && !opts.DryRun && !blocked && r.OnFailure == OnFailureRollback {
		rep.Rollback = e.rollback(ctx, stack, manual, &rep)
	}
	switch {
	case blocked:
		rep.Result = ResultBlocked
	case stopped:
		rep.Result = ResultFailed
	default:
		rep.Result = ResultOK
	}
	rep.FinishedAt = now()
	if opts.ReportDir != "" {
		if p, err := writeReport(opts.ReportDir, rep); err == nil {
			rep.ReportPath = p
		} else {
			rep.Error = appendErr(rep.Error, "report: "+err.Error())
		}
	}
	return rep
}

func (e *Executor) runStep(ctx context.Context, step Step, index int, dryRun bool) (StepReport, *frame, bool, bool) {
	sr := StepReport{Index: index, Name: step.Name, Kind: step.Kind(), DryRun: dryRun}
	switch step.Kind() {
	case KindSafe:
		return e.runSafeStep(ctx, step, index, dryRun)
	case KindCheck:
		sr.Check = step.Check
		snap, out := e.collect(ctx, "runbook_check")
		if code, msg, stop, blk := e.stepFailed(sr, out); stop {
			sr.Err = code + ": " + msg
			if code == "" {
				sr.Err = msg
			}
			sr.State = StateFailed
			return sr, nil, true, blk
		}
		pack, err := checks.LoadPack(step.Check)
		if err != nil {
			sr.State = StateFailed
			sr.Err = err.Error()
			return sr, nil, true, false
		}
		findings := checks.RunPack(pack, snap)
		counts := checks.Count(findings)
		sr.Findings = findings
		sr.Counts = &counts
		sr.Output = fmt.Sprintf("pack %s: %d pass, %d fail, %d warn, %d skip", pack.ID, counts.Pass, counts.Fail, counts.Warn, counts.Skip)
		if counts.Fail > 0 {
			sr.State = StateFailed
			sr.Err = fmt.Sprintf("%d check(s) failed", counts.Fail)
			return sr, nil, true, false
		}
		sr.State = StateOK
		return sr, nil, false, false
	case KindFacts:
		// One collection gathers every section (facts.CollectCommand is a
		// single round trip); Step.Facts is declarative metadata that says
		// which sections the step cares about, so a reviewer can read the
		// intent without running the script.
		snap, out := e.collect(ctx, "runbook_facts")
		if code, msg, stop, blk := e.stepFailed(sr, out); stop {
			sr.Err = msg
			if code != "" {
				sr.Err = code + ": " + msg
			}
			sr.State = StateFailed
			return sr, nil, true, blk
		}
		sr.Output = fmt.Sprintf("facts collected: os=%s %s, %d unsupported section(s)", snap.OS.ID, snap.OS.VersionID, len(snap.Unsupported))
		sr.State = StateOK
		return sr, nil, false, false
	default:
		sr.State = StateFailed
		sr.Err = "unsupported step kind"
		return sr, nil, true, false
	}
}

// PlanStep plans one safe step the way a run executes it: the step's args plus
// the run's host and the dry_run/confirm pair (mergeStepArgs), through
// safeops.Plan. runSafeStep and the window's step preview both call this, so a
// preview cannot drift from what is sent to the daemon.
func PlanStep(s Step, host string, dryRun bool) (*safeops.Spec, error) {
	spec, _, err := planStep(s, host, dryRun)
	return spec, err
}

// planStep is PlanStep plus the merged args the rollback frame needs.
func planStep(s Step, host string, dryRun bool) (*safeops.Spec, json.RawMessage, error) {
	merged, err := mergeStepArgs(s.Args, host, dryRun)
	if err != nil {
		return nil, nil, err
	}
	spec, err := safeops.Plan(s.Safe, merged)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.Safe, err)
	}
	return spec, merged, nil
}

// StepExecute reports whether a planned safe step asks the host to change
// anything: confirm=true and dry_run=false. Every other combination is the
// read-only path.
func StepExecute(spec *safeops.Spec) bool {
	return spec.Confirm && !spec.DryRun
}

// StepScript is the one script runSafeStep hands the daemon for a planned safe
// step: the real script behind the Linux guard when the step executes, the
// read-only guard for a dry run, the plan echo otherwise.
func StepScript(spec *safeops.Spec) string {
	script := spec.Dry
	switch {
	case StepExecute(spec):
		script = safeops.LinuxGuard + spec.Real
	case spec.Guard != "":
		script = safeops.LinuxGuard + spec.Guard
	}
	return script
}

func (e *Executor) runSafeStep(ctx context.Context, step Step, index int, dryRun bool) (StepReport, *frame, bool, bool) {
	sr := StepReport{Index: index, Name: step.Name, Kind: KindSafe, Safe: step.Safe, DryRun: dryRun}
	spec, merged, err := planStep(step, e.Host, dryRun)
	if err != nil {
		sr.State = StateFailed
		sr.Err = err.Error()
		return sr, nil, true, false
	}
	sr.Plan = spec.Plan
	sr.Backup = spec.Backup
	sr.Rollback = spec.Rollback
	execute := StepExecute(spec)
	script := StepScript(spec)
	start := time.Now()
	out := e.Exec(ctx, e.Host, script, execute, step.Safe, e.RunID)
	sr.DurationMs = out.DurationMs
	if sr.DurationMs == 0 {
		sr.DurationMs = time.Since(start).Milliseconds()
	}
	sr.Output = out.Stdout
	sr.ExitCode = out.ExitCode
	if out.ErrorCode != "" {
		sr.State = StateFailed
		sr.Err = out.ErrorCode + ": " + out.ErrorMessage
		return sr, nil, true, isBlockedCode(out.ErrorCode)
	}
	if out.ExitCode != 0 {
		sr.State = StateFailed
		sr.Err = fmt.Sprintf("exit code %d", out.ExitCode)
		return sr, nil, true, false
	}
	if !execute {
		sr.State = StateDryRun
		return sr, nil, false, false
	}
	sr.State = StateOK
	fr := &frame{stepIndex: index, safe: step.Safe, args: merged, spec: spec}
	if bp := scrapeBackupPath(out.Stdout); bp != "" {
		sr.BackupPath = bp
		fr.backupPath = bp
	}
	return sr, fr, false, false
}

// stepFailed classifies a collector failure: a daemon error (blocked, denied
// approval, ...) or a non-zero exit code both stop the run.
func (e *Executor) stepFailed(sr StepReport, out StepOutput) (code, msg string, stop, blk bool) {
	if out.ErrorCode != "" {
		return out.ErrorCode, out.ErrorMessage, true, isBlockedCode(out.ErrorCode)
	}
	if out.ExitCode != 0 {
		return "", fmt.Sprintf("exit code %d", out.ExitCode), true, false
	}
	return "", "", false, false
}

func (e *Executor) collect(ctx context.Context, tool string) (facts.Facts, StepOutput) {
	if e.Collect == nil {
		return facts.Facts{}, StepOutput{ErrorCode: proto.ErrInternal, ErrorMessage: "no facts collector configured"}
	}
	return e.Collect(ctx, e.Host, tool, e.RunID)
}

// mergeStepArgs gives the step the run's host and the run-level intent: with
// --dry-run every step is a guard-only dry run, without it every step asks to
// execute (and therefore asks for approval).
func mergeStepArgs(raw json.RawMessage, host string, dryRun bool) (json.RawMessage, error) {
	m := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("args must be a JSON object: %w", err)
		}
	}
	m["host"] = host
	if dryRun {
		m["dry_run"] = true
		m["confirm"] = false
	} else {
		m["dry_run"] = false
		m["confirm"] = true
	}
	return json.Marshal(m)
}

// rollback undoes the executed steps in LIFO order. Only a step whose backup
// path was echoed at run time can be undone automatically: Spec.Rollback is
// prose with a <timestamp> placeholder and cannot be run as a script.
func (e *Executor) rollback(ctx context.Context, stack, manual []frame, rep *Report) RollbackStatus {
	succeeded, failed := 0, 0
	for i := len(stack) - 1; i >= 0; i-- {
		fr := stack[i]
		script, ok := rollbackScript(fr.spec, fr.args, fr.backupPath)
		if !ok {
			setRollbackState(rep, fr.stepIndex, RollbackStepManual)
			manual = append(manual, fr)
			continue
		}
		out := e.Exec(ctx, e.Host, script, true, fr.safe, e.RunID)
		if out.ErrorCode != "" || out.ExitCode != 0 {
			failed++
			setRollbackState(rep, fr.stepIndex, RollbackStepFailed)
			continue
		}
		succeeded++
		setRollbackState(rep, fr.stepIndex, RollbackStepDone)
	}
	for _, fr := range manual {
		setRollbackState(rep, fr.stepIndex, RollbackStepManual)
	}
	switch {
	case failed > 0:
		return RollbackFailed
	case succeeded > 0 && len(manual) > 0:
		return RollbackPartial
	case len(manual) > 0:
		return RollbackManual
	default:
		return RollbackNone
	}
}

// rollbackScript builds the undo command for a step whose runtime backup path
// is known. ok=false means this tool has no automatic undo and a human has to
// follow StepReport.Rollback.
func rollbackScript(spec *safeops.Spec, args json.RawMessage, backupPath string) (string, bool) {
	switch spec.Tool {
	case "ssh_safe_write", "ssh_safe_config_set":
		var a struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(args, &a); err != nil || a.Path == "" {
			return "", false
		}
		return "cp -a -- " + shellQuote(backupPath) + " " + shellQuote(a.Path), true
	case "ssh_safe_cron":
		return "crontab " + shellQuote(backupPath), true
	}
	return "", false
}

func setRollbackState(rep *Report, stepIndex int, state string) {
	for i := range rep.Steps {
		if rep.Steps[i].Index == stepIndex {
			rep.Steps[i].RollbackState = state
			return
		}
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// backupLineRe matches a bare absolute path (optionally "backup: <path>") on
// its own line: ssh_safe_write, ssh_safe_config_set and ssh_safe_cron echo the
// real backup path at the end of their real script, which is what makes an
// automatic rollback possible at all.
var backupLineRe = regexp.MustCompile(`(?m)^(?:backup:\s*)?(/[^\s]+)\s*$`)

func scrapeBackupPath(stdout string) string {
	m := backupLineRe.FindAllStringSubmatch(stdout, -1)
	if len(m) == 0 {
		return ""
	}
	return strings.TrimSpace(m[len(m)-1][1])
}

func isBlockedCode(code string) bool {
	switch code {
	case proto.ErrBlocked, proto.ErrPathDenied, proto.ErrElevDenied,
		proto.ErrApprovalDenied, proto.ErrApprovalUnavailable, proto.ErrApprovalTimeout:
		return true
	}
	return false
}

func writeReport(dir string, rep Report) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The run id can come from a local runbook file, so it is reduced to a
	// bare file name here: a report must never be written outside dir.
	name := filepath.Base(strings.TrimSpace(strings.ReplaceAll(rep.RunID, "\\", "/")))
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "run"
	}
	p := filepath.Join(dir, name+".json")
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, append(b, '\n'), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

func appendErr(have, add string) string {
	if have == "" {
		return add
	}
	return have + "; " + add
}
