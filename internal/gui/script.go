package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// The 脚本 pane of a session tab: pick one script of the library (a policy
// pack, a profile or a runbook) or 直接做 (any pack/profile or a single safe
// action), run it on this tab's host and read the result on the same screen.
// 脚本库 is maintenance only and lives in a window of its own (ops.go); every
// host call starts here, on the tab whose host the human is looking at.
//
// Every remote call is a single proto.OpExec with source=gui, and a changing
// one carries RequireApproval, so the daemon's approval window and the audit
// trail stay the only path (plan-3 §2). Nothing here re-implements a kernel:
// the pane calls facts.CollectCommand/Parse, checks.RunPack/RunProfile,
// safeops.Plan and runbook.Executor, the same code the CLI runs.

// opsExecMaxBytes is the byte cap of every script OpExec: the facts script and
// a safe wrapper's output both stay far below it.
const opsExecMaxBytes = 1 << 20

// scriptPane is the 脚本 pane of one session tab: a pointer on terminalTab so
// a tab that never opens it pays nothing (perf_test.go).
type scriptPane struct {
	open bool
	st   *scriptState
}

// state returns the pane's state, allocating it on first use.
func (sp *scriptPane) state() *scriptState {
	if sp.st == nil {
		sp.st = &scriptState{foldPass: true}
	}
	return sp.st
}

// scriptState is everything one session's 脚本 pane shows: the catalogue it
// picks from, the selected script (or 直接做 target), the facts snapshot, the
// findings, the safe-action flow and the runbook run. The tab's host is fixed
// when the pane opens.
type scriptState struct {
	host string
	// serverID is the server the tab this pane sits in belongs to
	// (workspace.go: tabServer): the pane's requests and its host status travel
	// on that server, not on whatever server is in front by the time a job's
	// request goes out.
	serverID string
	busy     bool
	err      string
	// errFor says which block of the pane the error belongs to (one of the
	// scriptErr* constants): the line is drawn beside the button that set it,
	// never in a fixed line at the top of the pane.
	errFor string

	// hooks is the seam a headless test replaces; nil means the daemon.
	hooks *opsHooks

	// gen/safeGen/rbGen drop a late answer: asking again bumps the counter, so
	// an old job cannot overwrite the newer state.
	gen     int32
	safeGen int32
	rbGen   int32

	// the local script catalogue (packs, profiles, runbooks)
	opsCatalogue

	// The picker and 直接做 panels, and the 查看事实 block.
	pickOpen   bool
	pickCat    string
	pickQuery  string
	directOpen bool
	showFacts  bool

	// The chosen item: kind is one of opsSceneKindPack, opsSceneKindProfile,
	// opsSceneKindRunbook or "safe"; sel is its id.
	kind string
	sel  string

	// facts is the host's snapshot: collected here or read from the cache.
	facts          *facts.Facts
	factsAt        time.Time
	factsFromCache bool

	// 巡检 checks
	target        string // the pack or profile to evaluate
	targetProfile bool
	findings      []checks.Finding
	counts        *checks.Counts
	findingsFor   string
	findingsAt    time.Time
	findingsCache bool

	// result presentation: which filter is on, whether passes are folded away
	// (default yes) and which rows have 详情 open.
	checksFilter string
	foldPass     bool
	checksOpen   map[string]bool

	// fixFor is the finding whose 一键整改 panel is open under its own row
	// (its id, "" for none) and fixKind the remedy it shows ("safe" or
	// "runbook"). One row at a time: the form of a remediation is drawn under
	// the finding that asked for it, never at the top of the scroll.
	fixFor  string
	fixKind string

	// the safe flow's folds and the last 体检一次 comparison.
	detailPlan     bool
	detailPrecheck bool
	expandResult   bool
	recheck        *opsRecheck
	recheckBase    map[string]checks.Result

	// exportMsg is the path/result of the last export.
	exportMsg string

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
	guardDone    bool
	awaitConfirm bool
	safeOut      string
	safeApproval string
	safeAt       time.Time

	// Runbook
	rbSel     string
	rb        *runbook.Runbook
	rbPanel   *runbookPanel
	rbDry     bool
	rbConfirm bool
	rbRunning bool
	rbDetail  bool
	rbDone    bool
	rbDoneDry bool
}

// scriptState returns the pane state of tb when the pane exists, filling in
// the tab's host.
func (a *App) scriptState(tb *terminalTab) *scriptState {
	if tb == nil || tb.scriptPane == nil {
		return nil
	}
	st := tb.scriptPane.state()
	if st.host == "" {
		st.host = tb.host
	}
	st.serverID = a.tabServer(tb)
	// The tab's server's user runbooks ride in the catalogue (cached; see
	// opsCatalogue.load).
	st.opsCatalogue.userRunbooks = a.cachedUserRunbooksFor(a.tabServer(tb))
	return st
}

// closeScript closes the 脚本 pane when this tab has one: every other pane's
// show function calls it, so opening 文件 / 转发 / 详情 / 容器 / 系统 / 终端
// leaves 脚本 behind instead of keeping two panes open at once.
func (tb *terminalTab) closeScript() {
	if tb.scriptPane != nil {
		tb.scriptPane.open = false
	}
}

// showScript opens the 脚本 pane and closes the other panes.
func (a *App) showScript(tb *terminalTab) {
	if tb == nil || tb.isLocal() {
		return
	}
	a.stopMonitor(tb)
	tb.monitorPane.open = false
	tb.forwardPane.open = false
	tb.filesPane.open = false
	tb.containerPane.open = false
	tb.closeSystem()
	if tb.scriptPane == nil {
		tb.scriptPane = &scriptPane{}
	}
	tb.scriptPane.open = true
	st := tb.scriptPane.state()
	st.host = tb.host
	st.load()
	st.loadSafeList()
	a.invalidate()
}

// loadSafeList fills the safe wrapper list once.
func (st *scriptState) loadSafeList() {
	if st.safeList == nil {
		st.safeList = safeops.Names()
	}
}

// scriptHooks is the seam lookup: the test hooks when set, the daemon
// otherwise.
func (a *App) scriptHooks(st *scriptState) opsHooks {
	h := opsHooks{}
	if st != nil && st.hooks != nil {
		h = *st.hooks
	}
	if h.call == nil {
		serverID := a.curServerID()
		if st != nil && st.serverID != "" {
			serverID = st.serverID
		}
		h.call = func(ctx context.Context, req proto.Request) opsResult {
			return a.opsCallOn(ctx, serverID, req)
		}
	}
	return h
}

// opsCall sends one Request on the current server's mux connection.
func (a *App) opsCall(ctx context.Context, req proto.Request) opsResult {
	return a.opsCallOn(ctx, a.curServerID(), req)
}

// opsCallOn sends one Request on one server's mux connection (callOn), the same
// path the GUI's container pane uses, and folds the answer into the shape the
// pane and the runbook executor read. The server is the tab's own: a job
// started there keeps talking to that server after the window switched to
// another one.
func (a *App) opsCallOn(ctx context.Context, serverID string, req proto.Request) opsResult {
	resp := callOn(ctx, a.serverClientFor(serverID), req)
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

// ── selecting a script or a 直接做 target ───────────────────────────────────

// scriptChoose selects one script of the library (a pack, a profile or a
// runbook) or one 直接做 target ("safe" plus a wrapper id). Selecting never
// sends anything: it only loads the flow for that item.
func (a *App) scriptChoose(tb *terminalTab, kind, id string) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if st.busy || st.rbRunning {
		return
	}
	st.pickOpen = false
	st.directOpen = false
	st.fixFor, st.fixKind = "", ""
	st.err = ""
	switch kind {
	case opsSceneKindPack:
		st.kind, st.sel = kind, id
		a.scriptSelectTarget(tb, id, false)
	case opsSceneKindProfile:
		st.kind, st.sel = kind, id
		a.scriptSelectTarget(tb, id, true)
	case opsSceneKindRunbook:
		st.kind, st.sel = kind, id
		a.scriptSelectRunbook(tb, id)
	case "safe":
		st.kind, st.sel = kind, id
		a.scriptSelectSafe(tb, id)
	}
	a.invalidate()
}

// scriptSelectTarget picks the pack or profile to evaluate.
func (a *App) scriptSelectTarget(tb *terminalTab, name string, profile bool) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if st.target == name && st.targetProfile == profile {
		return
	}
	st.target = name
	st.targetProfile = profile
	st.findings = nil
	st.counts = nil
	st.findingsFor = ""
	// Another script: the remedy of an older finding has nothing to sit under.
	st.fixFor, st.fixKind = "", ""
	st.err = ""
	st.recheck = nil
	st.recheckBase = nil
	a.invalidate()
}

// scriptSelectRunbook picks one runbook and loads it for the preview.
func (a *App) scriptSelectRunbook(tb *terminalTab, id string) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if st.rbSel == id && st.rb != nil {
		return
	}
	a.scriptRunbookReset(tb, id)
	st.err = ""
	rb, err := a.runbookByID(id)
	if err != nil {
		st.fail(scriptErrRunbook, fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error()))
		a.invalidate()
		return
	}
	st.rb = rb
	a.invalidate()
}

// scriptSelectSafe picks one safe wrapper and loads its schema fields. A job
// in flight (the guard of a plan) keeps running against the tool it started
// with, so a second click while busy is ignored rather than racing it.
func (a *App) scriptSelectSafe(tb *terminalTab, name string) {
	st := a.scriptState(tb)
	if st == nil || st.busy || st.safeSel == name {
		return
	}
	st.safeSel = name
	st.fields = nil
	st.planArgs = ""
	st.plan = nil
	st.planOut = ""
	st.planErr = ""
	st.guardDone = false
	st.awaitConfirm = false
	st.safeOut = ""
	st.safeApproval = ""
	st.safeAt = time.Time{}
	st.detailPlan = false
	st.detailPrecheck = false
	st.expandResult = false
	st.recheck = nil
	st.err = ""
	schema, err := safeops.Schema(name)
	if err != nil {
		st.fail(scriptErrSafe, fmt.Sprintf(tr("这个安全动作不可用：%s"), err.Error()))
		a.invalidate()
		return
	}
	st.fields = opsEditableFields(schema)
	a.invalidate()
}

// scriptDefaultTarget is the pack a checkup runs when nothing is picked:
// ssh-baseline, or the first pack when it is not installed.
func (st *scriptState) defaultTarget() string {
	if slices.Contains(st.packs, "ssh-baseline") {
		return "ssh-baseline"
	}
	if len(st.packs) > 0 {
		return st.packs[0]
	}
	return ""
}

// ── running a script: collect, evaluate, show ──────────────────────────────

// scriptCheckup is 运行脚本 for an assessment script: one click collects the
// facts and runs the selected pack or profile (the default pack when nothing
// is picked yet).
func (a *App) scriptCheckup(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" || st.busy {
		return
	}
	if st.target == "" {
		a.scriptSelectTarget(tb, st.defaultTarget(), false)
	}
	if st.target == "" {
		st.fail(scriptErrChecks, tr("没有可用的策略包：先把一个策略包放进 ~/.hufu-ssh/policies"))
		a.invalidate()
		return
	}
	a.scriptRunChecks(tb, true)
}

// scriptRecheck reruns the same pack with a fresh collection and marks what
// changed since the run before it.
func (a *App) scriptRecheck(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" || st.busy {
		return
	}
	if st.target == "" {
		a.scriptSelectTarget(tb, st.defaultTarget(), false)
	}
	if st.target == "" {
		st.fail(scriptErrChecks, tr("还没有可复检的策略包：先体检一次"))
		a.invalidate()
		return
	}
	base := make(map[string]checks.Result, len(st.findings))
	for _, f := range st.findings {
		base[f.ID] = f.Result
	}
	st.recheckBase = base
	st.recheck = nil
	a.scriptRunChecks(tb, true)
}

// scriptCollectFacts runs facts.CollectCommand over one OpExec, parses the
// answer and caches it under ~/.hufu-ssh/facts/<host>.json, so the checks can
// be rerun offline later. It is read-only: no approval, no sudo.
func (a *App) scriptCollectFacts(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.busy || st.host == "" {
		return
	}
	st.busy = true
	st.err = ""
	st.gen++
	gen := st.gen
	host := st.host
	hooks := a.scriptHooks(st)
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
		if st.gen != gen {
			return
		}
		st.busy = false
		if errMsg != "" {
			st.fail(scriptErrFacts, tr("采集事实失败：")+errMsg)
			a.invalidate()
			return
		}
		st.facts = &snap
		st.factsAt = snap.CollectedAt
		st.factsFromCache = false
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// scriptRunChecks evaluates the selected pack or profile. collect=false is the
// offline rerun against the snapshot the pane already has or the cached file;
// collect=true collects first, so one click goes from host to findings.
func (a *App) scriptRunChecks(tb *terminalTab, collect bool) {
	st := a.scriptState(tb)
	if st == nil || st.busy || st.host == "" {
		return
	}
	if st.target == "" {
		st.fail(scriptErrChecks, tr("先选择一个脚本（策略包或配置档）"))
		a.invalidate()
		return
	}
	st.busy = true
	st.err = ""
	st.gen++
	gen := st.gen
	host := st.host
	target, profile := st.target, st.targetProfile
	hooks := a.scriptHooks(st)
	// The pane's snapshot is read here, on the main thread, so the background
	// half never touches the pane state.
	var (
		paneFacts *facts.Facts
		paneAt    time.Time
		paneCache bool
	)
	if st.facts != nil {
		f := *st.facts
		paneFacts, paneAt, paneCache = &f, st.factsAt, st.factsFromCache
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
		if st.gen != gen {
			return
		}
		st.busy = false
		if errMsg != "" {
			st.fail(scriptErrChecks, tr("采集事实失败：")+errMsg)
			a.invalidate()
			return
		}
		st.facts = &snap
		st.factsAt = at
		st.factsFromCache = fromCac
		st.findings = finding
		st.counts = counts
		st.findingsFor = target
		st.findingsAt = time.Now()
		st.findingsCache = fromCac
		store := a.opsStoreFor(a.tabServer(tb))
		store.recordConclusion(host, target, profile, *counts, finding, st.findingsAt, !fromCac)
		if _, ok := st.sceneByID(target); ok {
			store.setSceneRun(host, target, opsSceneRun{At: st.findingsAt, Verdict: opsCheckVerdict(*counts)})
		}
		if st.recheckBase != nil {
			st.recheck = opsDiffRecheck(st.recheckBase, finding, *counts, target, st.findingsAt)
			st.recheckBase = nil
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// scriptExportReport writes the current conclusion as Markdown under
// ~/.hufu-ssh/exports and shows where it went.
func (a *App) scriptExportReport(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" {
		return
	}
	path, err := opsWriteExport("ops-report-"+st.host+"-"+time.Now().Format("20060102-150405")+".md", a.scriptReportMarkdown(st))
	if err != nil {
		st.exportMsg = tr("导出失败：") + err.Error()
	} else {
		st.exportMsg = tr("已导出报告：") + path
	}
	a.invalidate()
}

// scriptExportFacts writes the facts snapshot as JSON under
// ~/.hufu-ssh/exports.
func (a *App) scriptExportFacts(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" || st.facts == nil {
		return
	}
	b, err := json.MarshalIndent(*st.facts, "", "  ")
	if err != nil {
		st.exportMsg = tr("导出失败：") + err.Error()
		a.invalidate()
		return
	}
	b = append(b, '\n')
	path, err := opsWriteExport("ops-facts-"+st.host+"-"+time.Now().Format("20060102-150405")+".json", string(b))
	if err != nil {
		st.exportMsg = tr("导出失败：") + err.Error()
	} else {
		st.exportMsg = tr("已导出快照：") + path
	}
	a.invalidate()
}

// scriptToggleCheckDetail opens or closes one finding's 详情 (the raw
// condition string).
func (a *App) scriptToggleCheckDetail(tb *terminalTab, id string) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if st.checksOpen == nil {
		st.checksOpen = map[string]bool{}
	}
	st.checksOpen[id] = !st.checksOpen[id]
	a.invalidate()
}

// scriptSetChecksFilter switches the finding list's result filter ("" / fail /
// warn / skip).
func (a *App) scriptSetChecksFilter(tb *terminalTab, f string) {
	st := a.scriptState(tb)
	if st == nil || st.checksFilter == f {
		return
	}
	st.checksFilter = f
	a.invalidate()
}

// scriptRemediate is the 一键整改 link of one finding: it selects the action
// or runbook that fixes it and opens its form / preview in the panel under
// that very finding row, one row at a time (scriptCheckRow). Selecting never
// sends anything, and the checks list stays on screen: the remedy is shown
// where it was asked for, not at the top of the scroll (#507 P1-2⑥).
func (a *App) scriptRemediate(tb *terminalTab, f checks.Finding) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	s, ok := a.opsSuggestionFor(&st.opsCatalogue, f)
	if !ok {
		return
	}
	if st.fixFor == f.ID {
		// A second press folds the panel again.
		st.fixFor, st.fixKind = "", ""
		a.invalidate()
		return
	}
	st.fixFor, st.fixKind = f.ID, s.Kind
	// The remedy is picked without touching st.kind: the pane stays on the
	// assessment script whose finding was clicked.
	switch s.Kind {
	case "safe":
		a.scriptSelectSafe(tb, s.Target)
	case opsSceneKindRunbook:
		a.scriptSelectRunbook(tb, s.Target)
	case opsSceneKindProfile:
		a.scriptSelectTarget(tb, s.Target, true)
	default:
		a.scriptSelectTarget(tb, s.Target, false)
	}
	a.invalidate()
}

// ── safe actions ───────────────────────────────────────────────────────────

// opsSafeSpec is Plan for one intent: the same arguments the CLI and the AI
// engine send.
func opsSafeSpec(st *scriptState, host string, confirm, dryRun bool) (*safeops.Spec, error) {
	raw, err := opsPlanArgs(st.fields, host, confirm, dryRun)
	if err != nil {
		return nil, err
	}
	return safeops.Plan(st.safeSel, raw)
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

// opsArgsKey fingerprints the arguments a plan was built from (the plan-first
// intent, so a form edit is what changes it).
func opsArgsKey(fields []opsField, host string, confirm, dryRun bool) string {
	raw, err := opsPlanArgs(fields, host, confirm, dryRun)
	if err != nil {
		return "err:" + err.Error()
	}
	return string(raw)
}

// scriptSafeDropStalePlan forgets a plan the form no longer matches: after an
// edit the plan lines and the guard verdict describe arguments that are no
// longer there, so the human plans again instead of running a different script
// than the one they read. (review S1)
func (a *App) scriptSafeDropStalePlan(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.plan == nil {
		return
	}
	if opsArgsKey(st.fields, st.host, false, true) == st.planArgs {
		return
	}
	st.plan = nil
	st.planArgs = ""
	st.planOut = ""
	st.planErr = ""
	st.guardDone = false
	st.awaitConfirm = false
}

// scriptSafePlan builds the plan locally and then runs the read-only guard on
// the host, so the human sees what would change and that the guards pass
// before anything is confirmed. Nothing here changes the host.
func (a *App) scriptSafePlan(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" {
		return
	}
	if st.safeSel == "" {
		st.fail(scriptErrSafe, tr("先选择一个安全动作"))
		a.invalidate()
		return
	}
	if st.busy {
		return
	}
	spec, err := opsSafeSpec(st, st.host, false, true)
	if err != nil {
		st.plan = nil
		st.planArgs = ""
		st.planOut = ""
		st.planErr = ""
		st.awaitConfirm = false
		st.guardDone = false
		st.fail(scriptErrSafe, fmt.Sprintf(tr("生成计划失败：%s。请检查标 * 的必填字段再试。"), err.Error()))
		a.invalidate()
		return
	}
	// The tool and the argument fingerprint are taken here, on the main thread:
	// the guard runs on a goroutine and must not read the pane state (review B1).
	tool, argsKey := st.safeSel, opsArgsKey(st.fields, st.host, false, true)
	st.plan = spec
	st.planArgs = argsKey
	st.planOut = ""
	st.planErr = ""
	st.guardDone = false
	st.awaitConfirm = false
	st.safeOut = ""
	st.safeApproval = ""
	st.safeAt = time.Time{}
	st.detailPlan = false
	st.detailPrecheck = false
	st.expandResult = false
	st.recheck = nil
	st.err = ""
	st.safeGen++
	gen := st.safeGen
	host := st.host
	hooks := a.scriptHooks(st)
	script := opsGuardScript(spec)
	a.invalidate()
	if script == "" {
		// No guard to run: the pre-check has nothing that could block, so the
		// flow moves on to 确认.
		st.guardDone = true
		return
	}
	st.busy = true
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
		if st.safeGen != gen {
			return
		}
		st.busy = false
		st.guardDone = true
		if fail != "" {
			st.planOut = out
			st.planErr = fail
		} else {
			st.planOut = out
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// scriptSafeAskReal arms the in-pane confirmation for the real run. Nothing is
// sent until 确认执行.
func (a *App) scriptSafeAskReal(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if opsRealScript(st.plan) == "" {
		st.fail(scriptErrSafe, tr("先生成计划（Plan）"))
		a.invalidate()
		return
	}
	st.awaitConfirm = true
	a.invalidate()
}

// scriptSafeCancelConfirm is the confirm bar's 取消: it disarms the
// confirmation and sends nothing.
func (a *App) scriptSafeCancelConfirm(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	st.awaitConfirm = false
	a.invalidate()
}

// scriptSafeExecute sends the real script with RequireApproval, so the
// daemon's approval window asks the human once more and the audit trail
// records it.
func (a *App) scriptSafeExecute(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	st.awaitConfirm = false
	if st.host == "" || st.safeSel == "" {
		return
	}
	// A plan built from other arguments is not a plan for this form any more.
	if st.plan == nil || opsArgsKey(st.fields, st.host, false, true) != st.planArgs {
		st.fail(scriptErrSafe, tr("参数已改，请重新生成计划（Plan）"))
		a.invalidate()
		return
	}
	spec, err := opsSafeSpec(st, st.host, true, false)
	if err != nil {
		st.fail(scriptErrSafe, fmt.Sprintf(tr("参数有误：%s。请回到表单改对再重新生成计划（Plan）。"), err.Error()))
		a.invalidate()
		return
	}
	script := opsRealScript(spec)
	if script == "" {
		st.fail(scriptErrSafe, tr("这个动作没有可执行的脚本"))
		a.invalidate()
		return
	}
	st.safeGen++
	gen := st.safeGen
	st.busy = true
	st.err = ""
	st.safeOut = ""
	st.safeApproval = ""
	st.safeAt = time.Time{}
	st.expandResult = false
	st.detailPrecheck = false
	host := st.host
	tool := st.safeSel
	summary := opsActionSummary(tool, st.fields, st.plan)
	display := opsSafeDisplayName(tool)
	hooks := a.scriptHooks(st)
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
		if st.safeGen != gen {
			return
		}
		st.busy = false
		st.safeOut = strings.TrimSpace(res.stdout)
		st.safeApproval = res.approval
		st.safeAt = time.Now()
		store := a.opsStore()
		if fail != "" {
			st.fail(scriptErrSafe, fail)
			store.addAction(host, fmt.Sprintf(tr("%s（%s）· 失败"), display, summary))
		} else {
			st.err = ""
			store.addAction(host, fmt.Sprintf(tr("%s（%s）· 执行完成"), display, summary))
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
// with no state yet, so the pane's cards exist and the live states OnStep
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

// scriptRunbookReset clears the preview state that belongs to the previous
// selection: the run panel, the full-definition toggle and the confirmation.
func (a *App) scriptRunbookReset(tb *terminalTab, id string) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	st.rbSel = id
	st.rb = nil
	st.rbPanel = nil
	st.rbConfirm = false
	st.rbRunning = false
	st.rbDetail = false
	st.rbDone = false
	st.rbDoneDry = false
	st.err = ""
	st.rbGen++
}

// scriptRunbookAskReal arms the confirmation for a real run: a runbook changes
// the host, so the human says yes before it starts, and every changing step
// then carries RequireApproval anyway.
func (a *App) scriptRunbookAskReal(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	if st.rb == nil {
		st.fail(scriptErrRunbook, tr("先选择一个处置流程（Runbook）"))
		a.invalidate()
		return
	}
	st.rbConfirm = true
	a.invalidate()
}

// scriptRunbookCancel confirms nothing: the armed real run is dropped.
func (a *App) scriptRunbookCancel(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	st.rbConfirm = false
	a.invalidate()
}

// scriptRunner wires runbook.Executor to the daemon: every step is one OpExec
// with source=gui, the run id as the audit session, and RequireApproval for
// the steps that change something — the same shape the CLI's run command sends.
func (a *App) scriptRunner(tb *terminalTab, rb runbook.Runbook) *runbook.Executor {
	st := a.scriptState(tb)
	if st == nil {
		return nil
	}
	hooks := a.scriptHooks(st)
	host := st.host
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

// scriptRunbookStart runs the selected runbook, dry (read-only guards) or for
// real. The panel shows the skeleton with live per-step states while the run is
// going and the finished report once it is over.
func (a *App) scriptRunbookStart(tb *terminalTab, dry bool) {
	st := a.scriptState(tb)
	if st == nil || st.rbRunning || st.host == "" {
		return
	}
	if st.rb == nil {
		st.fail(scriptErrRunbook, tr("先选择一个处置流程（Runbook）"))
		a.invalidate()
		return
	}
	rb := *st.rb
	host := st.host
	st.rbConfirm = false
	st.rbRunning = true
	st.rbDry = dry
	st.rbDone = false
	st.err = ""
	st.rbGen++
	gen := st.rbGen
	if st.rbPanel == nil {
		st.rbPanel = newRunbookPanel()
	}
	panel := st.rbPanel
	panel.setReport(opsRunbookSkeleton(rb, host, dry))
	ex := a.scriptRunner(tb, rb)
	a.invalidate()

	var rep runbook.Report
	work := func() {
		rep = ex.Run(context.Background(), rb, runbook.Options{
			DryRun: dry,
			OnStep: func(index int, state string) {
				a.onMain(func() {
					if st.rbGen != gen {
						return
					}
					panel.setStepState(index, state)
					a.invalidate()
				})
			},
		})
	}
	apply := func() {
		if st.rbGen != gen {
			return
		}
		st.rbRunning = false
		st.rbDone = true
		st.rbDoneDry = dry
		panel.setReport(rep)
		if rep.Error != "" && len(rep.Steps) == 0 {
			st.fail(scriptErrRunbook, tr("处置流程没有跑起来：")+rep.Error)
		}
		title := st.runbookInfo(rb.ID).Title
		if title == "" {
			title = rb.ID
		}
		verdict := tr("完成")
		if rep.Result != runbook.ResultOK {
			verdict = tr("未通过")
		}
		store := a.opsStore()
		if dry {
			store.addAction(host, fmt.Sprintf(tr("%s · 试运行 · %s"), tr(title), verdict))
		} else {
			store.addAction(host, fmt.Sprintf(tr("%s · 真实运行 · %s"), tr(title), verdict))
		}
		// A finished run is a finished script run: the picker's 上次运行
		// line follows the same runbook id the pane ran.
		runVerdict := opsSceneVerdictOK
		if rep.Result != runbook.ResultOK {
			runVerdict = opsSceneVerdictFail
		}
		if _, ok := st.sceneByID(rb.ID); ok {
			store.setSceneRun(host, rb.ID, opsSceneRun{At: time.Now(), Verdict: runVerdict, Dry: dry})
		}
		a.invalidate()
	}
	a.opsJob(work, apply)
}

// opsDiffRecheck compares two runs of the same pack: every finding whose result
// changed, in one line a human reads (e.g. 「禁止 root 直接登录：失败 → 通过」).
func opsDiffRecheck(base map[string]checks.Result, now []checks.Finding, counts checks.Counts, target string, at time.Time) *opsRecheck {
	out := &opsRecheck{At: at, Target: target, Counts: counts}
	for _, f := range now {
		old, had := base[f.ID]
		if !had {
			continue
		}
		if old != f.Result {
			out.Changed = append(out.Changed, fmt.Sprintf(tr("%s：%s → %s"),
				opsFindingTitle(f), opsResultWord(old), opsResultWord(f.Result)))
		}
	}
	return out
}
