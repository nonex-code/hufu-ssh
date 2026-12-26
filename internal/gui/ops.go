package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// The ops pane is the window's entry into the #3 platform kernels (issue #14):
// facts, checks, safe actions and runbooks, for the tab's host. It is one more
// mode of the session tab (a 6th button in terminalToolbar), not a window of
// its own, because every kernel acts on one host and a tab already is one host:
// the operator sees prod's facts while looking at the prod terminal, the way
// the container and monitor panes already work.
//
// Every remote call is a single proto.OpExec with source=gui, and a changing one
// carries RequireApproval, so the daemon's approval window and the audit trail
// stay the only path (plan-3 §2). Nothing here re-implements a kernel: the pane
// calls facts.CollectCommand/Parse, checks.RunPack/RunProfile, safeops.Plan and
// runbook.Executor, the same code the CLI runs.

// Sub views of the ops pane.
const (
	opsTabChecks  = "checks"
	opsTabFacts   = "facts"
	opsTabSafe    = "safe"
	opsTabRunbook = "runbook"
)

// opsExecMaxBytes is the byte cap of every ops OpExec: the facts script and a
// safe wrapper's output both stay far below it.
const opsExecMaxBytes = 1 << 20

// opsPane is the 运维 pane of one session tab. It is a pointer on terminalTab
// so the tab stays inside its size budget (perf_test.go), the way containerPane
// carries its hooks.
type opsPane struct {
	open bool
	tab  string
	busy bool
	err  string

	// hooks is the seam a headless test replaces; nil means the daemon.
	hooks *opsHooks

	// gen/safeGen/rbGen drop a late answer: switching away and asking again
	// bumps the counter, so an old job cannot overwrite the newer state.
	gen     int32
	safeGen int32
	rbGen   int32

	// facts is the host's snapshot: collected here or read from the cache.
	// The 巡检 tab and the 事实 tab share it, so one collection feeds both.
	facts          *facts.Facts
	factsAt        time.Time
	factsFromCache bool

	// 巡检 checks
	packs         []string
	profiles      []string
	target        string // the pack or profile to evaluate
	targetProfile bool
	findings      []checks.Finding
	counts        *checks.Counts
	findingsFor   string
	findingsAt    time.Time
	findingsCache bool

	// 安全动作 safe
	safeList []safeops.Name
	safeSel  string
	fields   []opsField
	plan     *safeops.Spec
	// planArgs is the argument fingerprint the plan was built from, so a form
	// edited afterwards cannot be executed against the old plan.
	planArgs     string
	planOut      string
	planErr      string
	awaitConfirm bool
	safeOut      string
	safeApproval string
	safeAt       time.Time

	// Runbook
	runbooks  []runbook.Entry
	rbSel     string
	rb        *runbook.Runbook
	rbPanel   *runbookPanel
	rbDry     bool
	rbConfirm bool
	rbRunning bool
}

// opsField is one argument of a safe wrapper, read from its JSON schema. The
// value the human typed lives here too, so the form is one addressable slice
// and the arguments are built from the same fields the view renders.
type opsField struct {
	name     string
	kind     string
	itemKind string
	desc     string
	enum     []string
	required bool
	value    string
}

// opsResult is what one OpExec answered. It carries exactly the fields
// runbook.StepOutput needs, so the runbook executor and the pane read the same
// answer.
type opsResult struct {
	stdout     string
	stderr     string
	exit       int
	approval   string
	errCode    string
	errMsg     string
	durationMs int64
}

// opsHooks is the seam a headless test replaces: call sends one Request to the
// daemon. Production leaves it nil and opsCall is used.
type opsHooks struct {
	call func(ctx context.Context, req proto.Request) opsResult
}

func newOpsPane() *opsPane {
	return &opsPane{tab: opsTabChecks}
}

// ensureOps returns the tab's pane, creating it on first use.
func (a *App) ensureOps(tb *terminalTab) *opsPane {
	if tb.opsPane == nil {
		tb.opsPane = newOpsPane()
	}
	return tb.opsPane
}

// opsOpen reports whether the tab is showing the ops pane. terminalTab.mode()
// reads it, so a nil pane (a tab that never opened 运维) is simply "not open".
func (tb *terminalTab) opsOpen() bool { return tb.opsPane != nil && tb.opsPane.open }

// closeOps closes the pane. The other panes call it so only one is ever open;
// the container pane cannot yet (its file belongs to another issue), which is
// why mode() checks container before ops.
func (tb *terminalTab) closeOps() {
	if tb.opsPane != nil {
		tb.opsPane.open = false
	}
}

// showOps opens the ops pane and closes the other panes. It reads the local
// catalogues and the host's cached facts; it never talks to the host, so
// opening the pane is free and an offline host still shows its last snapshot.
func (a *App) showOps(tb *terminalTab) {
	a.stopMonitor(tb)
	tb.monitorPane.open = false
	tb.forwardPane.open = false
	tb.filesPane.open = false
	tb.containerPane.open = false
	op := a.ensureOps(tb)
	op.open = true
	op.err = ""
	op.loadLists()
	op.loadCachedFacts(tb.host)
	a.invalidate()
}

// loadLists fills the local catalogues once: the packs and profiles on this
// machine, the safe wrappers and the runbooks. None of it touches a host.
func (p *opsPane) loadLists() {
	if p.packs == nil {
		p.packs = checks.ListPacks()
	}
	if p.profiles == nil {
		p.profiles = checks.ListProfiles()
	}
	if p.safeList == nil {
		p.safeList = safeops.Names()
	}
	if p.runbooks == nil {
		p.runbooks = runbook.List()
	}
}

// loadCachedFacts shows the host's cached snapshot when there is one. A fresh
// collection this session wins over the cache.
func (p *opsPane) loadCachedFacts(host string) {
	if p.facts != nil {
		return
	}
	f, err := facts.Load(host)
	if err != nil {
		return
	}
	p.facts = &f
	p.factsAt = f.CollectedAt
	p.factsFromCache = true
}

// opsHooksFor is the seam lookup: the test hooks when set, the daemon
// otherwise.
func (a *App) opsHooksFor(tb *terminalTab) opsHooks {
	h := opsHooks{}
	if tb.opsPane != nil && tb.opsPane.hooks != nil {
		h = *tb.opsPane.hooks
	}
	if h.call == nil {
		h.call = a.opsCall
	}
	return h
}

// opsCall sends one Request with client.Call, the same path the GUI's container
// pane uses, and folds the answer into the shape the pane and the runbook
// executor read.
func (a *App) opsCall(ctx context.Context, req proto.Request) opsResult {
	resp := client.Call(ctx, a.opts.Endpoint, req)
	out := opsResult{
		stdout:     resp.Stdout,
		stderr:     resp.Stderr,
		approval:   resp.Approval,
		durationMs: resp.DurationMs,
	}
	if resp.ExitCode != nil {
		out.exit = *resp.ExitCode
	}
	if resp.Error != nil {
		out.errCode = resp.Error.Code
		out.errMsg = resp.Error.Message
	}
	return out
}

// opsJob runs work off the main thread and applies the result on it. Headless
// (tests) it runs inline, the way the container pane does, so a test finds the
// pane filled when the call returns.
func (a *App) opsJob(work func(), apply func()) {
	if a.window() == nil {
		work()
		apply()
		return
	}
	go func() {
		work()
		a.onMain(apply)
	}()
}

// ── facts ──────────────────────────────────────────────────────────────────

// collectFacts runs facts.CollectCommand over one OpExec, parses the answer and
// caches it under ~/.hufu-ssh/facts/<host>.json, so the 巡检 tab can be rerun
// offline later.
func (a *App) collectFacts(tb *terminalTab) {
	op := a.ensureOps(tb)
	if op.busy {
		return
	}
	op.busy = true
	op.err = ""
	op.gen++
	gen := op.gen
	host := tb.host
	hooks := a.opsHooksFor(tb)
	a.invalidate()

	var snap facts.Facts
	var errMsg string
	work := func() {
		res := hooks.call(context.Background(), proto.Request{
			Op: proto.OpExec, Source: proto.SourceGUI, Tool: "ops_facts",
			Host: host, Command: []string{facts.CollectCommand},
			Timeout: 60, MaxBytes: opsExecMaxBytes,
		})
		if res.errCode != "" {
			errMsg = res.errMsg
			return
		}
		if res.exit != 0 {
			errMsg = fmt.Sprintf("exit %d: %s", res.exit, firstLine(res.stderr, res.stdout))
			return
		}
		snap = facts.Parse(res.stdout, time.Now())
		snap.Host = host
		_, _ = facts.Save(host, snap)
	}
	apply := func() {
		if op.gen != gen {
			return
		}
		op.busy = false
		if errMsg != "" {
			op.err = errMsg
			a.invalidate()
			return
		}
		op.facts = &snap
		op.factsAt = snap.CollectedAt
		op.factsFromCache = false
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// firstLine is the shortest useful text of a failed command: stderr when it has
// anything, stdout otherwise.
func firstLine(stderr, stdout string) string {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
	}
	if i := strings.IndexByte(msg, '\n'); i > 0 {
		msg = msg[:i]
	}
	return msg
}

// opsFactRows is the 事实 tab's key/value table: the fields an operator reads
// first, with a dash where the host did not answer. Every label goes through
// tr; the values are the snapshot's own text.
func opsFactRows(f facts.Facts) [][2]string {
	dash := func(s string) string {
		if strings.TrimSpace(s) == "" {
			return "—"
		}
		return s
	}
	rows := [][2]string{
		{tr("系统"), dash(strings.TrimSpace(f.OS.ID + " " + f.OS.VersionID))},
		{tr("内核"), dash(strings.TrimSpace(f.OS.Kernel + " " + f.OS.Arch))},
		{tr("sshd 版本"), dash(f.SSHd.Version)},
		{tr("sshd 配置检查"), opsConfigTestText(f.SSHd.ConfigTestRC)},
		{tr("重启需求"), opsYesNo(f.Reboot.Required)},
		{tr("空密码账号"), opsNamesText(f.Users.EmptyPassword)},
		{tr("免密 sudo"), opsNamesText(f.Users.SudoNopasswd)},
		{tr("监听端口"), opsListText(f.Net.Listening, 4)},
		{tr("防火墙"), opsListText(f.Net.Firewall, 2)},
		{tr("审计与 NTP"), opsAuditText(f.Audit)},
	}
	if len(f.Unsupported) > 0 {
		rows = append(rows, [2]string{tr("未支持"), strings.Join(f.Unsupported, "; ")})
	}
	return rows
}

// opsConfigTestText is the sshd -t verdict. -1 means the host did not report
// one, which is not the same as a passing config.
func opsConfigTestText(rc int) string {
	switch {
	case rc < 0:
		return "—"
	case rc == 0:
		return tr("通过")
	}
	return fmt.Sprintf(tr("失败（rc=%d）"), rc)
}

func opsYesNo(b bool) string {
	if b {
		return tr("需要")
	}
	return tr("不需要")
}

// opsNamesText lists the accounts a users fact found. A nil slice is "could not
// read" (that is a SKIP for the pack, #17 D-7) and must not read as "none".
func opsNamesText(names []string) string {
	if names == nil {
		return "—"
	}
	if len(names) == 0 {
		return tr("没有")
	}
	shown := names
	if len(shown) > 5 {
		shown = shown[:5]
	}
	out := fmt.Sprintf(tr("%d 个：%s"), len(names), strings.Join(shown, ", "))
	if len(names) > len(shown) {
		out += " …"
	}
	return out
}

// opsListText joins a list fact and caps what it shows, so a host with fifty
// listening sockets does not push the rest of the table off the pane.
func opsListText(items []string, max int) string {
	if len(items) == 0 {
		return "—"
	}
	shown := items
	if max > 0 && len(shown) > max {
		shown = shown[:max]
	}
	out := strings.Join(shown, " · ")
	if len(items) > len(shown) {
		out += fmt.Sprintf(tr(" … 共 %d 条"), len(items))
	}
	return out
}

// opsAuditText is the audit/NTP row: which audit services answered and whether
// NTP says it is synchronised.
func opsAuditText(a facts.AuditFact) string {
	var parts []string
	if len(a.Services) > 0 {
		names := make([]string, 0, len(a.Services))
		for n := range a.Services {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			parts = append(parts, n+"="+a.Services[n])
		}
	}
	if a.NTPSynchronized != nil {
		if *a.NTPSynchronized {
			parts = append(parts, tr("NTP 已同步"))
		} else {
			parts = append(parts, tr("NTP 未同步"))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

// ── checks ─────────────────────────────────────────────────────────────────

// opsEvaluate runs the selected pack or profile against one snapshot. It is
// purely local, which is what makes the offline rerun (cached facts) work.
func opsEvaluate(target string, isProfile bool, snap facts.Facts) ([]checks.Finding, *checks.Counts, error) {
	var (
		findings []checks.Finding
		err      error
	)
	if isProfile {
		p, e := checks.LoadProfile(target)
		if e != nil {
			return nil, nil, e
		}
		findings, err = checks.RunProfile(p, snap)
	} else {
		p, e := checks.LoadPack(target)
		if e != nil {
			return nil, nil, e
		}
		findings = checks.RunPack(p, snap)
	}
	if err != nil {
		return nil, nil, err
	}
	counts := checks.Count(findings)
	return findings, &counts, nil
}

// opsSelectTarget picks the pack or profile to evaluate.
func (a *App) opsSelectTarget(tb *terminalTab, name string, profile bool) {
	op := a.ensureOps(tb)
	if op.target == name && op.targetProfile == profile {
		return
	}
	op.target = name
	op.targetProfile = profile
	op.findings = nil
	op.counts = nil
	op.findingsFor = ""
	op.err = ""
	a.invalidate()
}

// runChecks evaluates the selected pack or profile. collect=false is the
// offline rerun against the snapshot the pane already has or the cached file;
// collect=true collects first, so one click goes from host to findings.
func (a *App) runChecks(tb *terminalTab, collect bool) {
	op := a.ensureOps(tb)
	if op.busy {
		return
	}
	if op.target == "" {
		op.err = tr("先选择一个策略包或配置档")
		a.invalidate()
		return
	}
	op.busy = true
	op.err = ""
	op.gen++
	gen := op.gen
	host := tb.host
	target, profile := op.target, op.targetProfile
	hooks := a.opsHooksFor(tb)
	// The pane's snapshot is read here, on the main thread, so the background
	// half never touches the pane.
	var (
		paneFacts *facts.Facts
		paneAt    time.Time
		paneCache bool
	)
	if op.facts != nil {
		f := *op.facts
		paneFacts, paneAt, paneCache = &f, op.factsAt, op.factsFromCache
	}
	a.invalidate()

	var (
		snap    facts.Facts
		fromCac bool
		finding []checks.Finding
		counts  *checks.Counts
		errMsg  string
		at      time.Time
	)
	work := func() {
		switch {
		case collect:
			res := hooks.call(context.Background(), proto.Request{
				Op: proto.OpExec, Source: proto.SourceGUI, Tool: "ops_facts",
				Host: host, Command: []string{facts.CollectCommand},
				Timeout: 60, MaxBytes: opsExecMaxBytes,
			})
			if res.errCode != "" {
				errMsg = res.errMsg
				return
			}
			if res.exit != 0 {
				errMsg = fmt.Sprintf("exit %d: %s", res.exit, firstLine(res.stderr, res.stdout))
				return
			}
			at = time.Now()
			snap = facts.Parse(res.stdout, at)
			snap.Host = host
			_, _ = facts.Save(host, snap)
		case paneFacts != nil:
			snap, fromCac, at = *paneFacts, paneCache, paneAt
		default:
			// No snapshot in the pane yet: the cached file is what makes the
			// rerun work with the host unreachable.
			f, err := facts.Load(host)
			if err != nil {
				errMsg = tr("还没有这台主机的事实缓存：先采集一次")
				return
			}
			snap, fromCac, at = f, true, f.CollectedAt
		}
		f, c, err := opsEvaluate(target, profile, snap)
		if err != nil {
			errMsg = err.Error()
			return
		}
		finding, counts = f, c
	}
	apply := func() {
		if op.gen != gen {
			return
		}
		op.busy = false
		if errMsg != "" {
			op.err = errMsg
			a.invalidate()
			return
		}
		op.facts = &snap
		op.factsAt = at
		op.factsFromCache = fromCac
		op.findings = finding
		op.counts = counts
		op.findingsFor = target
		op.findingsAt = time.Now()
		op.findingsCache = fromCac
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// opsResultColor is the verdict colour of one finding: green pass, red fail,
// amber warn, muted skip.
func opsResultColor(res checks.Result, t *ui.Theme) ui.Color {
	switch res {
	case checks.Pass:
		return t.Success
	case checks.Fail:
		return t.Danger
	case checks.Warn:
		return t.Warning
	}
	return t.TextMuted
}

// opsCountsText is the one-line summary of a pack run.
func opsCountsText(c checks.Counts) string {
	return fmt.Sprintf(tr("通过 %d / 失败 %d / 警告 %d / 跳过 %d"), c.Pass, c.Fail, c.Warn, c.Skip)
}

// ── safe actions ───────────────────────────────────────────────────────────

// opsFieldRank pins the three arguments the pane owns first, then names the
// rest alphabetically, so the form never reorders between opens.
func opsFieldRank(name string) int {
	switch name {
	case "host":
		return 0
	case "confirm":
		return 1
	case "dry_run":
		return 2
	}
	return 3
}

// opsFields lists the properties of one safe tool's JSON schema in a stable
// order, with the type, the description and whether the tool requires it.
func opsFields(schema map[string]any) []opsField {
	props, _ := schema["properties"].(map[string]any)
	required := map[string]bool{}
	switch r := schema["required"].(type) {
	case []string:
		for _, n := range r {
			required[n] = true
		}
	case []any:
		for _, v := range r {
			if s, ok := v.(string); ok {
				required[s] = true
			}
		}
	}
	out := make([]opsField, 0, len(props))
	for name, raw := range props {
		f := opsField{name: name, kind: "string", required: required[name]}
		if m, ok := raw.(map[string]any); ok {
			if t, ok := m["type"].(string); ok && t != "" {
				f.kind = t
			}
			if d, ok := m["description"].(string); ok {
				f.desc = d
			}
			if items, ok := m["items"].(map[string]any); ok {
				if t, ok := items["type"].(string); ok {
					f.itemKind = t
				}
			}
			switch e := m["enum"].(type) {
			case []any:
				for _, v := range e {
					if s, ok := v.(string); ok {
						f.enum = append(f.enum, s)
					}
				}
			case []string:
				f.enum = append(f.enum, e...)
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := opsFieldRank(out[i].name), opsFieldRank(out[j].name)
		if ri != rj {
			return ri < rj
		}
		return out[i].name < out[j].name
	})
	return out
}

// opsEditableFields drops the three arguments the pane owns: the host is the
// tab's, and confirm/dry_run are the plan-first switches the buttons drive. A
// form that let a human type confirm=true by hand would defeat the point.
func opsEditableFields(schema map[string]any) []opsField {
	all := opsFields(schema)
	out := make([]opsField, 0, len(all))
	for _, f := range all {
		if opsFieldRank(f.name) < 3 {
			continue
		}
		out = append(out, f)
	}
	return out
}

// opsFieldValue converts one text field to the JSON type its schema names, so
// the pane sends the same shape an AI or MCP caller sends.
func opsFieldValue(f opsField, raw string) (any, error) {
	switch f.kind {
	case "boolean":
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		}
		return nil, fmt.Errorf("want true or false")
	case "integer":
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("want an integer")
		}
		return n, nil
	case "number":
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, fmt.Errorf("want a number")
		}
		return n, nil
	case "array":
		return opsArrayValue(strings.TrimSpace(raw))
	}
	return raw, nil
}

// opsArrayValue reads an array argument two ways: as JSON when the field starts
// with a bracket (an operator pasting a real array), otherwise as a list
// separated by commas, semicolons or newlines.
func opsArrayValue(raw string) ([]string, error) {
	if strings.HasPrefix(raw, "[") {
		var out []string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("bad JSON array")
		}
		return out, nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// opsPlanArgs builds the JSON arguments safeops.Plan reads: the pane's field
// values plus the host and the intent (a plan is always confirm=false,
// dry_run=true, a real run the opposite). An empty field is left out so the
// tool's own default applies.
func opsPlanArgs(fields []opsField, host string, confirm, dryRun bool) (json.RawMessage, error) {
	m := map[string]any{"host": host, "confirm": confirm, "dry_run": dryRun}
	for _, f := range fields {
		raw := strings.TrimSpace(f.value)
		if raw == "" {
			continue
		}
		v, err := opsFieldValue(f, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		m[f.name] = v
	}
	return json.Marshal(m)
}

// opsSafeSpec is Plan for one intent: the same arguments the CLI and the AI
// engine send.
func opsSafeSpec(op *opsPane, host string, confirm, dryRun bool) (*safeops.Spec, error) {
	raw, err := opsPlanArgs(op.fields, host, confirm, dryRun)
	if err != nil {
		return nil, err
	}
	return safeops.Plan(op.safeSel, raw)
}

// opsGuardScript is the read-only script of a plan: the wrappers' Guard when
// they have one, their Dry script otherwise. It mirrors runbook.runSafeStep.
func opsGuardScript(spec *safeops.Spec) string {
	if spec == nil {
		return ""
	}
	if spec.Guard != "" {
		return safeops.LinuxGuard + spec.Guard
	}
	return spec.Dry
}

// opsRealScript is the changing script a confirmed run sends.
func opsRealScript(spec *safeops.Spec) string {
	if spec == nil || spec.Real == "" {
		return ""
	}
	return safeops.LinuxGuard + spec.Real
}

// opsSelectSafe picks one safe wrapper and loads its schema fields. A job in
// flight (the guard of a plan) keeps running against the tool it started
// with, so a second click while busy is ignored rather than racing it.
func (a *App) opsSelectSafe(tb *terminalTab, name string) {
	op := a.ensureOps(tb)
	if op.busy || op.safeSel == name {
		return
	}
	op.safeSel = name
	op.fields = nil
	op.planArgs = ""
	op.plan = nil
	op.planOut = ""
	op.planErr = ""
	op.awaitConfirm = false
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	op.err = ""
	schema, err := safeops.Schema(name)
	if err != nil {
		op.err = err.Error()
		a.invalidate()
		return
	}
	op.fields = opsEditableFields(schema)
	a.invalidate()
}

// opsArgsKey fingerprints the arguments a plan was built from (the plan-first
// intent, so a form edit is what changes it).
func opsArgsKey(fields []opsField, host string, confirm, dryRun bool) string {
	raw, err := opsPlanArgs(fields, host, confirm, dryRun)
	if err != nil {
		return "err:" + err.Error()
	}
	return string(raw)
}

// opsSafeDropStalePlan forgets a plan the form no longer matches: after an edit
// the plan lines and the guard verdict describe arguments that are no longer
// there, so the human plans again instead of running a different script than
// the one they read. (review S1)
func (a *App) opsSafeDropStalePlan(tb *terminalTab) {
	op := tb.opsPane
	if op == nil || op.plan == nil {
		return
	}
	if opsArgsKey(op.fields, tb.host, false, true) == op.planArgs {
		return
	}
	op.plan = nil
	op.planArgs = ""
	op.planOut = ""
	op.planErr = ""
	op.awaitConfirm = false
}

// opsSafePlan builds the plan locally and then runs the read-only guard on the
// host, so the human sees what would change and that the guards pass before
// anything is confirmed. Nothing here changes the host.
func (a *App) opsSafePlan(tb *terminalTab) {
	op := a.ensureOps(tb)
	if op.safeSel == "" {
		op.err = tr("先选择一个安全动作")
		a.invalidate()
		return
	}
	if op.busy {
		return
	}
	spec, err := opsSafeSpec(op, tb.host, false, true)
	if err != nil {
		op.plan = nil
		op.planArgs = ""
		op.planOut = ""
		op.planErr = ""
		op.awaitConfirm = false
		op.err = err.Error()
		a.invalidate()
		return
	}
	// The tool and the argument fingerprint are taken here, on the main thread:
	// the guard runs on a goroutine and must not read the pane (review B1).
	tool, argsKey := op.safeSel, opsArgsKey(op.fields, tb.host, false, true)
	op.plan = spec
	op.planArgs = argsKey
	op.planOut = ""
	op.planErr = ""
	op.awaitConfirm = false
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	op.err = ""
	op.safeGen++
	gen := op.safeGen
	host := tb.host
	hooks := a.opsHooksFor(tb)
	script := opsGuardScript(spec)
	a.invalidate()
	if script == "" {
		return
	}
	op.busy = true
	var out, fail string
	work := func() {
		res := hooks.call(context.Background(), proto.Request{
			Op: proto.OpExec, Source: proto.SourceGUI, Tool: tool,
			Host: host, Command: []string{script}, MaxBytes: opsExecMaxBytes,
		})
		switch {
		case res.errCode != "":
			fail = res.errMsg
		case res.exit != 0:
			fail = fmt.Sprintf("exit %d: %s", res.exit, firstLine(res.stderr, res.stdout))
			out = strings.TrimSpace(res.stdout)
		default:
			out = res.stdout
		}
	}
	apply := func() {
		if op.safeGen != gen {
			return
		}
		op.busy = false
		if fail != "" {
			op.planOut = out
			op.planErr = fail
		} else {
			op.planOut = out
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// opsSafeAskReal arms the in-pane confirmation for the real run. Nothing is
// sent until 确认.
func (a *App) opsSafeAskReal(tb *terminalTab) {
	op := a.ensureOps(tb)
	if opsRealScript(op.plan) == "" {
		op.err = tr("先生成 Plan")
		a.invalidate()
		return
	}
	op.awaitConfirm = true
	a.invalidate()
}

// opsSafeExecute sends the real script with RequireApproval, so the daemon's
// approval window asks the human once more and the audit trail records it.
func (a *App) opsSafeExecute(tb *terminalTab) {
	op := a.ensureOps(tb)
	op.awaitConfirm = false
	if op.safeSel == "" {
		return
	}
	// A plan built from other arguments is not a plan for this form any more.
	if op.plan == nil || opsArgsKey(op.fields, tb.host, false, true) != op.planArgs {
		op.err = tr("参数已改，请重新 Plan")
		a.invalidate()
		return
	}
	spec, err := opsSafeSpec(op, tb.host, true, false)
	if err != nil {
		op.err = err.Error()
		a.invalidate()
		return
	}
	script := opsRealScript(spec)
	if script == "" {
		op.err = tr("这个动作没有可执行的脚本")
		a.invalidate()
		return
	}
	op.safeGen++
	gen := op.safeGen
	op.busy = true
	op.err = ""
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	host := tb.host
	tool := op.safeSel
	hooks := a.opsHooksFor(tb)
	a.invalidate()

	var res opsResult
	var fail string
	work := func() {
		res = hooks.call(context.Background(), proto.Request{
			Op: proto.OpExec, Source: proto.SourceGUI, Tool: tool,
			Host: host, Command: []string{script},
			MaxBytes: opsExecMaxBytes, RequireApproval: true,
		})
		switch {
		case res.errCode != "":
			fail = res.errMsg
		case res.exit != 0:
			fail = fmt.Sprintf("exit %d: %s", res.exit, firstLine(res.stderr, res.stdout))
		}
	}
	apply := func() {
		if op.safeGen != gen {
			return
		}
		op.busy = false
		op.safeOut = strings.TrimSpace(res.stdout)
		op.safeApproval = res.approval
		op.safeAt = time.Now()
		if fail != "" {
			op.err = fail
		} else {
			op.err = ""
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// ── runbooks ───────────────────────────────────────────────────────────────

// opsRunbookLine is one preview line: index, kind, target and the step's name.
func opsRunbookLine(i int, s runbook.Step) string {
	kind := s.Kind()
	target := s.Safe
	switch kind {
	case runbook.KindCheck:
		target = s.Check
	case runbook.KindFacts:
		target = strings.Join(s.Facts, ", ")
	}
	name := strings.TrimSpace(s.Name)
	switch {
	case name != "" && target != "":
		return fmt.Sprintf("%d · %s · %s — %s", i+1, runbookStepKindLabel(kind), target, name)
	case name != "":
		return fmt.Sprintf("%d · %s", i+1, name)
	case target != "":
		return fmt.Sprintf("%d · %s · %s", i+1, runbookStepKindLabel(kind), target)
	}
	return fmt.Sprintf("%d · %s", i+1, runbookStepKindLabel(kind))
}

// opsRunbookSkeleton is the report a run starts from: every step known up front
// with no state yet, so the panel's cards exist and the live states OnStep
// pushes have somewhere to land. setReport on the finished report replaces it.
func opsRunbookSkeleton(rb runbook.Runbook, host string, dry bool) runbook.Report {
	rep := runbook.Report{Host: host, Runbook: rb.ID, Title: rb.Title, DryRun: dry, Rollback: runbook.RollbackNone}
	for i, s := range rb.Steps {
		rep.Steps = append(rep.Steps, runbook.StepReport{
			Index: i, Name: s.Name, Kind: s.Kind(), Safe: s.Safe, Check: s.Check, DryRun: dry,
		})
	}
	return rep
}

// opsSelectRunbook picks one runbook and loads it for the preview.
func (a *App) opsSelectRunbook(tb *terminalTab, id string) {
	op := a.ensureOps(tb)
	if op.rbSel == id && op.rb != nil {
		return
	}
	op.rbSel = id
	op.rb = nil
	op.rbPanel = nil
	op.rbConfirm = false
	op.rbRunning = false
	op.err = ""
	op.rbGen++
	rb, err := runbook.LoadByName(id)
	if err != nil {
		op.err = err.Error()
		a.invalidate()
		return
	}
	op.rb = &rb
	a.invalidate()
}

// opsRunbookAskReal arms the confirmation for a real run: a runbook changes the
// host, so the human says yes in the pane before it starts, and every changing
// step then carries RequireApproval anyway.
func (a *App) opsRunbookAskReal(tb *terminalTab) {
	op := a.ensureOps(tb)
	if op.rb == nil {
		op.err = tr("先选择一个 runbook")
		a.invalidate()
		return
	}
	op.rbConfirm = true
	a.invalidate()
}

// opsRunbookCancel confirms nothing: the armed real run is dropped.
func (a *App) opsRunbookCancel(tb *terminalTab) {
	op := a.ensureOps(tb)
	op.rbConfirm = false
	a.invalidate()
}

// opsRunner wires runbook.Executor to the daemon: every step is one OpExec with
// source=gui, the run id as the audit session, and RequireApproval for the
// steps that change something — the same shape the CLI's run command sends.
func (a *App) opsRunner(tb *terminalTab, rb runbook.Runbook) *runbook.Executor {
	hooks := a.opsHooksFor(tb)
	host := tb.host
	runID := fmt.Sprintf("run-%s-%s", rb.ID, time.Now().UTC().Format("20060102-150405"))
	exec := func(ctx context.Context, h, script string, execute bool, tool, sessionID string) runbook.StepOutput {
		res := hooks.call(ctx, proto.Request{
			Op: proto.OpExec, Source: proto.SourceGUI, Tool: tool,
			Host: h, SessionID: sessionID, Command: []string{script},
			MaxBytes: opsExecMaxBytes, RequireApproval: execute,
		})
		return runbook.StepOutput{
			Stdout: res.stdout, Stderr: res.stderr, ExitCode: res.exit,
			Approval: res.approval, ErrorCode: res.errCode, ErrorMessage: res.errMsg,
			DurationMs: res.durationMs,
		}
	}
	collect := func(ctx context.Context, h, tool, sessionID string) (facts.Facts, runbook.StepOutput) {
		res := hooks.call(ctx, proto.Request{
			Op: proto.OpExec, Source: proto.SourceGUI, Tool: tool,
			Host: h, SessionID: sessionID, Command: []string{facts.CollectCommand},
			Timeout: 60, MaxBytes: opsExecMaxBytes,
		})
		out := runbook.StepOutput{
			Stdout: res.stdout, Stderr: res.stderr, ExitCode: res.exit,
			Approval: res.approval, ErrorCode: res.errCode, ErrorMessage: res.errMsg,
			DurationMs: res.durationMs,
		}
		if out.ErrorCode != "" || out.ExitCode != 0 {
			return facts.Facts{}, out
		}
		snap := facts.Parse(res.stdout, time.Now())
		snap.Host = h
		return snap, out
	}
	return &runbook.Executor{Host: host, RunID: runID, Exec: exec, Collect: collect}
}

// opsRunbookStart runs the selected runbook, dry (read-only guards) or for
// real. The panel shows the skeleton with live per-step states while the run is
// going and the finished report once it is over.
func (a *App) opsRunbookStart(tb *terminalTab, dry bool) {
	op := a.ensureOps(tb)
	if op.rbRunning {
		return
	}
	if op.rb == nil {
		op.err = tr("先选择一个 runbook")
		a.invalidate()
		return
	}
	rb := *op.rb
	op.rbConfirm = false
	op.rbRunning = true
	op.rbDry = dry
	op.err = ""
	op.rbGen++
	gen := op.rbGen
	if op.rbPanel == nil {
		op.rbPanel = newRunbookPanel()
	}
	panel := op.rbPanel
	panel.setReport(opsRunbookSkeleton(rb, tb.host, dry))
	ex := a.opsRunner(tb, rb)
	a.invalidate()

	var rep runbook.Report
	work := func() {
		rep = ex.Run(context.Background(), rb, runbook.Options{
			DryRun: dry,
			OnStep: func(index int, state string) {
				a.onMain(func() {
					if op.rbGen != gen {
						return
					}
					panel.setStepState(index, state)
					a.invalidate()
				})
			},
		})
	}
	apply := func() {
		if op.rbGen != gen {
			return
		}
		op.rbRunning = false
		panel.setReport(rep)
		if rep.Error != "" && len(rep.Steps) == 0 {
			op.err = rep.Error
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// ── view ───────────────────────────────────────────────────────────────────

// The pane draws itself out of cards: every section is a rounded, bordered box
// on the pane's own background, the same card the runbook steps and the AI tool
// cards use, so the four tabs read alike at 1200×900 and at 900×600.
func opsCard(c *ui.Context, t *ui.Theme, title string, fn func()) {
	ui.Column(c).FillWidth().Background(t.SurfaceHover).Border(1, t.Border).
		Radius(radiusCard).Padding(gapMid).Gap(gapSmall).Children(func() {
		if title != "" {
			section(c, t, title)
		}
		fn()
	})
}

// opsTint is a pale wash of one role colour: the badge backgrounds.
func opsTint(col ui.Color, t *ui.Theme) ui.Color { return col.Mix(t.Background, 0.84) }

// opsButton is one text button of the pane. ButtonBase paints only its children
// and .Label() is the accessible name, so the label has to be a Text child
// through buttonText (issue #30: without it every button here was an empty box).
func opsButton(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	buttonText(c, el, label, t.Text)
	if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	if el.Clicked() {
		on()
	}
}

// opsPrimary is opsButton for the action its tab exists for (run the checks,
// build the plan, start the run): the accent background makes it the one thing
// the eye finds first.
func opsPrimary(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Accent)
	buttonText(c, el, label, t.AccentText)
	if el.Hovered() {
		el.Background(t.AccentHover)
	}
	if el.Clicked() {
		on()
	}
}

// opsChip is a selectable label (a pack, a profile, a safe wrapper, a runbook):
// the chosen one carries the accent border and a pressed background.
func opsChip(c *ui.Context, t *ui.Theme, key, label string, active bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(10, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	color := t.TextMuted
	if active {
		el.Background(t.SurfacePressed).BorderColor(t.Accent)
		color = t.Text
	} else if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	buttonText(c, el, label, color)
	if el.Clicked() && !active {
		on()
	}
}

// opsBadge is the coloured verdict pill of one finding: the word on a wash of
// its own colour, so the table scans by colour before it reads.
func opsBadge(c *ui.Context, t *ui.Theme, text string, col ui.Color) {
	ui.Row(c).Width(opsResultW).Height(20).Radius(6).
		Background(opsTint(col, t)).AlignItems(ui.Center).Justify(ui.Center).
		Children(func() {
			ui.Text(c, text).FontSize(fontMicro).Bold().TextColor(col)
		})
}

// opsEmpty is a tab with nothing in it yet: one sentence and what to press.
func opsEmpty(c *ui.Context, t *ui.Theme, title, hint string) {
	opsCard(c, t, "", func() {
		ui.Text(c, title).FontSize(fontBody)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// opsChips lays a set of chips out in a wrapping row: sixteen safe wrappers or
// five runbook titles do not fit on one line of a 900 pixel window.
func opsChips(c *ui.Context, fn func()) {
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(fn)
}

func (a *App) opsView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	if op == nil {
		return
	}
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("运维 · ")+tb.host).FontSize(fontCard).Bold()
			if op.busy {
				ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			opsButton(c, t, "ops:facts:collect", tr("采集事实"), func() { a.collectFacts(tb) })
		})
		a.opsTabBar(c, t, tb)
		if op.err != "" {
			ui.Text(c, op.err).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
			switch op.tab {
			case opsTabFacts:
				a.opsFactsView(c, t, tb)
			case opsTabSafe:
				a.opsSafeView(c, t, tb)
			case opsTabRunbook:
				a.opsRunbookView(c, t, tb)
			default:
				a.opsChecksView(c, t, tb)
			}
		})
	})
}

// opsTabRows is the sub view list, in the order the segmented control shows.
var opsTabRows = []struct {
	key   string
	label string
}{
	{opsTabChecks, "巡检"},
	{opsTabFacts, "事实"},
	{opsTabSafe, "安全动作"},
	{opsTabRunbook, "Runbook"},
}

func (a *App) opsTabBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	sel := 0
	labels := make([]string, len(opsTabRows))
	for i, tab := range opsTabRows {
		labels[i] = tr(tab.label)
		if op.tab == tab.key {
			sel = i
		}
	}
	if ui.Segmented(c.Key("ops:tab"), &sel, labels...).Changed() {
		op.tab = opsTabRows[sel].key
		op.err = ""
	}
}

// ── 巡检 view ──────────────────────────────────────────────────────────────

func (a *App) opsChecksView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	opsCard(c, t, tr("策略包"), func() {
		opsChips(c, func() {
			for _, name := range op.packs {
				name := name
				opsChip(c, t, "ops:pack:"+name, name, op.target == name && !op.targetProfile, func() {
					a.opsSelectTarget(tb, name, false)
				})
			}
			for _, name := range op.profiles {
				name := name
				opsChip(c, t, "ops:profile:"+name, tr("配置档")+" "+name, op.target == name && op.targetProfile, func() {
					a.opsSelectTarget(tb, name, true)
				})
			}
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:chk:run", tr("采集并巡检"), func() { a.runChecks(tb, true) })
			opsButton(c, t, "ops:chk:cached", tr("用缓存事实评估"), func() { a.runChecks(tb, false) })
			if op.findingsFor != "" {
				ui.Text(c, tr("策略：")+op.findingsFor).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
	})
	if op.counts == nil {
		ui.Text(c, tr("选择策略包或配置档，然后运行巡检；用缓存事实评估不连接主机。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	summary := opsCountsText(*op.counts)
	if op.findingsCache {
		summary += " · " + tr("基于缓存事实")
	}
	opsCard(c, t, summary, func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("结果")).Width(opsResultW).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, tr("检查项")).Width(opsCheckIDW).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, tr("标题")).Width(opsCheckTitleW).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, tr("证据")).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		for _, f := range op.findings {
			f := f
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				opsBadge(c, t, string(f.Result), opsResultColor(f.Result, t))
				ui.Text(c, f.ID).Width(opsCheckIDW).Font(mono).FontSize(fontSmall).SingleLine()
				ui.Text(c, f.Title).Width(opsCheckTitleW).FontSize(fontSmall).SingleLine()
				ui.Text(c, f.Evidence).Grow(1).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
		}
	})
}

// Column widths of the findings table: they leave the evidence column room at
// 900 pixels.
const (
	opsResultW     = 56
	opsCheckIDW    = 220
	opsCheckTitleW = 200
	opsFactKeyW    = 130
)

// ── 事实 view ──────────────────────────────────────────────────────────────

func (a *App) opsFactsView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	if op.facts == nil {
		opsEmpty(c, t, tr("还没有这台主机的事实快照"),
			tr("点『采集事实』跑一次只读采集：系统、sshd、重启需求、账号、监听端口与防火墙。"))
		return
	}
	meta := fmt.Sprintf(tr("采集于 %s"), op.factsAt.Format("2006-01-02 15:04:05"))
	if op.factsFromCache {
		meta += " · " + tr("来自缓存")
	}
	opsCard(c, t, meta, func() {
		for _, row := range opsFactRows(*op.facts) {
			ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row[0]).Width(opsFactKeyW).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
				ui.Text(c, row[1]).Grow(1).FontSize(fontSmall).SingleLine()
			})
		}
	})
}

// ── 安全动作 view ──────────────────────────────────────────────────────────

func (a *App) opsSafeView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	// A form edited after Plan invalidates the plan it was built from.
	a.opsSafeDropStalePlan(tb)
	if len(op.safeList) == 0 {
		ui.Text(c, tr("没有可用的安全动作")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, "", func() {
		opsChips(c, func() {
			for _, n := range op.safeList {
				name := n.Name
				opsChip(c, t, "ops:safe:"+name, name, op.safeSel == name, func() {
					a.opsSelectSafe(tb, name)
				})
			}
		})
	})
	if op.safeSel == "" {
		ui.Text(c, tr("先选一个安全动作：它先生成 Plan 并跑只读 guard，确认后才会改主机。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	desc, _ := safeops.Describe(op.safeSel)
	opsCard(c, t, op.safeSel, func() {
		if desc != "" {
			ui.Text(c, desc).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		for i := range op.fields {
			f := &op.fields[i]
			label := f.name
			if f.required {
				label += " *"
			}
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).Width(opsFieldLabelW).Font(mono).FontSize(fontSmall).
					TextColor(t.TextMuted).SingleLine()
				switch {
				case f.kind == "boolean":
					text := tr("否")
					if strings.TrimSpace(f.value) == "true" {
						text = tr("是")
					}
					idx := i
					opsChip(c, t, "ops:safe:bool:"+f.name, text, strings.TrimSpace(f.value) == "true", func() {
						if op.fields[idx].value == "true" {
							op.fields[idx].value = "false"
						} else {
							op.fields[idx].value = "true"
						}
					})
				case len(f.enum) > 0:
					idx := i
					opsChips(c, func() {
						for _, v := range f.enum {
							v := v
							opsChip(c, t, "ops:safe:enum:"+f.name+":"+v, v, strings.TrimSpace(f.value) == v, func() {
								op.fields[idx].value = v
							})
						}
					})
				default:
					ui.TextInput(c.Key("ops:safe:f:"+f.name), &f.value).
						Placeholder(f.desc).Grow(1)
				}
			})
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:safe:plan", tr("Plan（只读 guard）"), func() { a.opsSafePlan(tb) })
			if opsRealScript(op.plan) != "" && !op.awaitConfirm {
				opsButton(c, t, "ops:safe:ask", tr("准备执行"), func() { a.opsSafeAskReal(tb) })
			}
		})
	})
	a.opsSafePlanView(c, t, tb)
}

// Column width of the safe form's label column.
const opsFieldLabelW = 120

func (a *App) opsSafePlanView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	if op.plan != nil {
		opsCard(c, t, tr("计划"), func() {
			if len(op.plan.Plan) == 0 {
				ui.Text(c, tr("（没有计划说明）")).FontSize(fontMicro).TextColor(t.TextMuted)
			}
			for _, line := range op.plan.Plan {
				ui.Text(c, "· "+line).FontSize(fontSmall).SingleLine()
			}
			if op.plan.Backup != "" {
				ui.Text(c, tr("备份")+": "+op.plan.Backup).FontSize(fontMicro).TextColor(t.TextMuted)
			}
			if op.plan.Rollback != "" {
				ui.Text(c, tr("回滚")+": "+op.plan.Rollback).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
	}
	if op.planErr != "" || strings.TrimSpace(op.planOut) != "" {
		opsCard(c, t, tr("只读 guard"), func() {
			if op.planErr != "" {
				ui.Text(c, op.planErr).FontSize(fontSmall).TextColor(t.Danger)
				return
			}
			for _, line := range opsLines(op.planOut, 12) {
				ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
			}
		})
	}
	if op.awaitConfirm {
		ui.Column(c).FillWidth().Background(opsTint(t.Warning, t)).Border(1, t.Warning).
			Radius(radiusCard).Padding(gapMid).Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("确认执行：")+op.safeSel).FontSize(fontSmall).TextColor(t.Warning).Bold()
				ui.Spacer(c)
				opsPrimary(c, t, "ops:safe:confirm:yes", tr("确认"), func() { a.opsSafeExecute(tb) })
				opsButton(c, t, "ops:safe:confirm:no", tr("取消"), func() {
					op.awaitConfirm = false
				})
			})
		})
	}
	if op.safeAt.IsZero() && op.safeOut == "" && op.safeApproval == "" {
		return
	}
	opsCard(c, t, tr("执行结果"), func() {
		if op.safeApproval != "" {
			ui.Text(c, tr("审批")+": "+op.safeApproval).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(op.safeOut) == "" {
			ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		for _, line := range opsLines(op.safeOut, 12) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
		}
	})
}

// opsLines splits an output block into its first max lines, so a chatty command
// cannot push the rest of the pane away.
func opsLines(out string, max int) []string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = append(lines[:max], fmt.Sprintf(tr("… 其余 %d 行"), len(lines)-max))
	}
	return lines
}

// ── Runbook view ───────────────────────────────────────────────────────────

func (a *App) opsRunbookView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	op := tb.opsPane
	if len(op.runbooks) == 0 {
		ui.Text(c, tr("没有可用的 runbook")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, "", func() {
		opsChips(c, func() {
			for _, e := range op.runbooks {
				e := e
				label := e.ID
				if e.Title != "" {
					label += " · " + e.Title
				}
				opsChip(c, t, "ops:rb:"+e.ID, label, op.rbSel == e.ID, func() {
					a.opsSelectRunbook(tb, e.ID)
				})
			}
		})
	})
	if op.rb == nil {
		ui.Text(c, tr("选一个 runbook 预览它的步骤，先跑 dry-run（只跑只读 guard）再决定是否真跑。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, op.rbSel, func() {
		if op.rb.Description != "" {
			ui.Text(c, op.rb.Description).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		// The preview lists the steps until a run exists: after that the
		// report cards say the same thing with each step's state.
		if op.rbPanel == nil {
			for i, s := range op.rb.Steps {
				ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).SingleLine()
			}
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:rb:dry", tr("dry-run"), func() { a.opsRunbookStart(tb, true) })
			opsButton(c, t, "ops:rb:real", tr("真实运行"), func() { a.opsRunbookAskReal(tb) })
		})
	})
	if op.rbConfirm {
		ui.Column(c).FillWidth().Background(opsTint(t.Warning, t)).Border(1, t.Warning).
			Radius(radiusCard).Padding(gapMid).Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("确认真实运行：")+op.rbSel).FontSize(fontSmall).TextColor(t.Warning).Bold()
				ui.Spacer(c)
				opsPrimary(c, t, "ops:rb:confirm:yes", tr("确认"), func() { a.opsRunbookStart(tb, false) })
				opsButton(c, t, "ops:rb:confirm:no", tr("取消"), func() { a.opsRunbookCancel(tb) })
			})
		})
	}
	if op.rbPanel == nil {
		ui.Text(c, tr("还没有 runbook 运行记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	op.rbPanel.view(c, t, "ops:rb")
}
