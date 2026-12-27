package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// The 运维 window is the window's entry into the #3 platform kernels (issue
// #14): facts, checks, safe actions and runbooks. Issue #37 moved it out of
// the session tab into a window of its own, and issue #41 turned it into a host
// workbench: a fixed header (host, one-line conclusion, 体检 / 只读采集事实 /
// 导出报告…) over five task pages (概览 / 巡检 / 事实 ‖ 整改 ‖ 场景) with the
// confirm strip pinned at the bottom of the window.
//
// Every remote call is a single proto.OpExec with source=gui, and a changing one
// carries RequireApproval, so the daemon's approval window and the audit trail
// stay the only path (plan-3 §2). Nothing here re-implements a kernel: the
// window calls facts.CollectCommand/Parse, checks.RunPack/RunProfile,
// safeops.Plan and runbook.Executor, the same code the CLI runs.

// Task pages of the workbench (issue #41): 概览 opens first, 整改 merges the old
// 安全动作 and Runbook pages into one remediation flow, 场景 lists the scene
// catalogue built from the packs, profiles and runbooks on this machine
// (issue #43).
const (
	opsTabOverview = "overview"
	opsTabChecks   = "checks"
	opsTabFacts    = "facts"
	opsTabFix      = "fix"
	opsTabScenes   = "scenes"
)

// opsExecMaxBytes is the byte cap of every ops OpExec: the facts script and a
// safe wrapper's output both stay far below it.
const opsExecMaxBytes = 1 << 20

// opsState is the 运维 window's state: which host it acts on, which task page is
// showing, and everything the pages display for that host. It lives on App
// (a.ops) and not on a session tab (issue #37): one window, one selected host.
type opsState struct {
	open bool
	// host is the host the window acts on, picked from the header's drop-down.
	// Empty means no host yet: either nothing is configured (the empty state)
	// or the window has not opened.
	host string
	tab  string
	busy bool
	err  string

	// hooks is the seam a headless test replaces; nil means the daemon.
	hooks *opsHooks

	// gen/safeGen/rbGen drop a late answer: switching host or asking again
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

	// The 巡检 page's presentation state: which result filter is on, whether
	// passes are folded away (default yes) and which rows have 详情 open.
	checksFilter string
	foldPass     bool
	checksOpen   map[string]bool

	// The 整改 page's folds and the last 体检一次 comparison.
	detailPlan     bool
	detailPrecheck bool
	expandResult   bool
	recheck        *opsRecheck
	recheckBase    map[string]checks.Result

	// exportMsg is the path/result of the last 导出报告 / 导出快照.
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
	runbooks   []runbook.Entry
	rbInfo     map[string]opsRunbookInfo
	packTitles map[string]string
	profTitles map[string]string
	rbSel      string
	rb         *runbook.Runbook
	rbPanel    *runbookPanel
	rbDry      bool
	rbConfirm  bool
	rbRunning  bool
	// The runbook's full definition (查看完整定义) and the custom-runbook
	// editor (新建 / 复制为自定义 / 编辑 / 删除) live here, never on the tab.
	rbDetail bool
	rbEdit   *opsRbEditor
	rbDel    bool
	rbMsg    string
	rbErr    string

	// 场景 (scene catalogue, issue #43): the cards built from the packs,
	// profiles and runbooks on this machine, the category filter and search,
	// the expanded card, and the custom-pack editor.
	scenes     []opsScene
	sceneCat   string
	sceneQuery string
	sceneSel   string
	packEdit   *opsPackEditor
	packDel    bool
	packMsg    string
	packErr    string

	// Per-host state persisted under ~/.hufu-ssh/ops-status.json (issue #41
	// G): the last conclusion and recent actions of every host, and the last
	// run (verdict and time) of every scene.
	statuses     map[string]opsHostStatus
	sceneRuns    map[string]map[string]opsSceneRun
	statusLoaded bool
}

// opsRecheck is the outcome of 体检一次 after a remediation: the new counts
// and which findings changed since the run before it.
type opsRecheck struct {
	At      time.Time
	Target  string
	Counts  checks.Counts
	Changed []string
}

// opsRbEditor is the in-window JSON editor of a custom runbook. mode is "new"
// (新建自定义流程), "copy" (复制为自定义) or "edit" (编辑); text is the document
// being edited and err the Chinese reason the last 校验并保存 refused it.
type opsRbEditor struct {
	mode string
	text string
	err  string
}

// opsPackEditor is the in-window JSON editor of a custom policy pack, the same
// shape as opsRbEditor (issue #43): mode is "new" (新建自定义策略包), "copy"
// (复制为自定义) or "edit" (编辑).
type opsPackEditor struct {
	mode string
	text string
	err  string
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
// runbook.StepOutput needs, so the runbook executor and the window read the same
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

// ensureOps returns the window's state, creating it on first use. The window
// opens on 概览 (issue #41).
func (a *App) ensureOps() *opsState {
	if a.ops == nil {
		a.ops = &opsState{tab: opsTabOverview, foldPass: true}
	}
	return a.ops
}

// opsHostNames lists the hosts the window can act on: the saved connections,
// in their configured order.
func (a *App) opsHostNames() []string {
	s := a.snapshot()
	out := make([]string, 0, len(s.hosts))
	for _, h := range s.hosts {
		out = append(out, h.Alias)
	}
	return out
}

// opsDefaultHost picks the host the window opens on: the active session's host
// when there is one, otherwise the first configured connection. Empty when the
// machine has neither, which is the window's empty state.
func (a *App) opsDefaultHost() string {
	if tb := a.activeTerminal(); tb != nil && !tb.isLocal() && tb.host != "" {
		return tb.host
	}
	if names := a.opsHostNames(); len(names) > 0 {
		return names[0]
	}
	return ""
}

// opsHostSelectable reports whether the window can still act on a host: it is
// a saved connection, or the session in front runs on it (a temporary one).
func (a *App) opsHostSelectable(host string) bool {
	if host == "" {
		return false
	}
	if slices.Contains(a.opsHostNames(), host) {
		return true
	}
	tb := a.activeTerminal()
	return tb != nil && !tb.isLocal() && tb.host == host
}

// openOps shows the 运维 window, creating it on first use; a second click only
// focuses the one window (as every window of the app does). It reads the local
// catalogues and the host's cached facts; it never talks to the host, so
// opening the window is free and an offline host still shows its last snapshot.
func (a *App) openOps() {
	a.openOpsOn("")
}

// openOpsHost opens the 运维 window locked to one host: the server manager's
// 运维… action and the session tab's 对这台主机运维… entry.
func (a *App) openOpsHost(host string) {
	a.openOpsOn(host)
}

// openOpsOn is openOps with an optional host to lock to.
func (a *App) openOpsOn(host string) {
	st := a.ensureOps()
	st.open = true
	st.err = ""
	st.loadLists()
	st.ensureStatuses()
	if host != "" && host != st.host {
		st.host = host
		st.dropHostResults()
	}
	if st.host == "" || !a.opsHostSelectable(st.host) {
		st.host = host
		if st.host == "" || !a.opsHostSelectable(st.host) {
			st.host = a.opsDefaultHost()
		}
	}
	st.loadCachedFacts(st.host)
	if a.opsWin != nil {
		a.opsWin.Focus()
		a.opsInvalidate()
		return
	}
	if a.window() == nil {
		return // headless: tests render opsWindowView themselves
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("运维"),
		Width:         940,
		Height:        680,
		MinWidth:      720,
		MinHeight:     480,
		DisableResize: false,
		Content:       ui.View(a.opsWindowView),
	})
	setWindowIcon(win)
	a.opsWin = win
	win.OnClosed(func() {
		if a.opsWin == win {
			a.opsWin = nil
			st.open = false
		}
	})
	win.Center()
	win.Focus()
}

// closeOps used to close the 运维 pane, so that a tab showed one pane at a
// time. 运维 is a window of its own now (issue #37): a tab has nothing to
// close, so this is a no-op for the callers in files.go, forward.go and
// monitor.go (files that belong to another issue's area).
func (tb *terminalTab) closeOps() {}

// closeOps closes the 运维 window. Headless it only clears the state bit.
func (a *App) closeOps() {
	st := a.ensureOps()
	st.open = false
	if a.opsWin != nil {
		a.opsWin.Close()
	}
}

// opsInvalidate repaints the 运维 window. The main window is repainted too,
// its title bar menu carries the button that opens it.
func (a *App) opsInvalidate() {
	if a.opsWin != nil {
		a.opsWin.Invalidate()
	}
	a.invalidate()
}

// opsSetHost switches the window to another host. What was shown belonged to
// the old host (its facts, findings, plan, run report), so it is dropped; the
// catalogues and the operator's choices stay.
func (a *App) opsSetHost(host string) {
	st := a.ensureOps()
	if host == st.host {
		return
	}
	st.host = host
	st.dropHostResults()
	st.loadCachedFacts(host)
	a.opsInvalidate()
}

// dropHostResults forgets everything that described one host's snapshot, and
// bumps the counters so a job still in flight cannot land on the new host.
func (p *opsState) dropHostResults() {
	p.busy = false
	p.err = ""
	p.gen++
	p.safeGen++
	p.rbGen++
	p.facts = nil
	p.factsAt = time.Time{}
	p.factsFromCache = false
	p.findings = nil
	p.counts = nil
	p.findingsFor = ""
	p.findingsAt = time.Time{}
	p.findingsCache = false
	p.checksFilter = ""
	p.foldPass = true
	p.checksOpen = nil
	p.detailPlan = false
	p.detailPrecheck = false
	p.expandResult = false
	p.recheck = nil
	p.recheckBase = nil
	p.exportMsg = ""
	p.plan = nil
	p.planArgs = ""
	p.planOut = ""
	p.planErr = ""
	p.guardDone = false
	p.awaitConfirm = false
	p.safeOut = ""
	p.safeApproval = ""
	p.safeAt = time.Time{}
	p.rbPanel = nil
	p.rbConfirm = false
	p.rbRunning = false
}

// loadLists fills the local catalogues once: the packs and profiles on this
// machine, the safe wrappers and the runbooks. None of it touches a host.
func (p *opsState) loadLists() {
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
	if p.packTitles == nil {
		p.packTitles = map[string]string{}
		for _, name := range p.packs {
			if pk, err := checks.LoadPack(name); err == nil && pk.Title != "" {
				p.packTitles[name] = pk.Title
			}
		}
	}
	if p.profTitles == nil {
		p.profTitles = map[string]string{}
		for _, name := range p.profiles {
			if pr, err := checks.LoadProfile(name); err == nil && pr.Title != "" {
				p.profTitles[name] = pr.Title
			}
		}
	}
	p.loadRunbookInfo()
	if p.scenes == nil {
		p.scenes = p.buildScenes()
	}
}

// packLabel is the Chinese title of one pack (the machine name is shown as a
// small subtitle next to it).
func (p *opsState) packLabel(name string) string {
	if t := p.packTitles[name]; t != "" {
		return tr(t)
	}
	return name
}

// profileLabel is the Chinese title of one profile.
func (p *opsState) profileLabel(name string) string {
	if t := p.profTitles[name]; t != "" {
		return tr(t)
	}
	return name
}

// loadCachedFacts shows the host's cached snapshot when there is one. A fresh
// collection this session wins over the cache.
func (p *opsState) loadCachedFacts(host string) {
	if p.facts != nil || host == "" {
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
func (a *App) opsHooksFor() opsHooks {
	h := opsHooks{}
	if a.ops != nil && a.ops.hooks != nil {
		h = *a.ops.hooks
	}
	if h.call == nil {
		h.call = a.opsCall
	}
	return h
}

// opsCall sends one Request with client.Call, the same path the GUI's container
// pane uses, and folds the answer into the shape the window and the runbook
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
// window filled when the call returns.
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

// ── checkup, facts and exports (the header's buttons) ──────────────────────

// opsCheckup is the header's primary button 体检: one click collects the facts
// and runs the default policy pack (the one selected in 巡检, or ssh-baseline).
// It is the one entry a human has to remember (issue #41 A3).
func (a *App) opsCheckup() {
	op := a.ensureOps()
	if op.host == "" || op.busy {
		return
	}
	if op.target == "" {
		a.opsSelectTarget(op.defaultTarget(), false)
	}
	if op.target == "" {
		op.err = tr("没有可用的策略包：先把一个策略包放进 ~/.hufu-ssh/policies")
		a.opsInvalidate()
		return
	}
	a.runChecks(true)
}

// defaultTarget is the pack 体检 runs when nothing is picked: ssh-baseline, or
// the first pack when it is not installed.
func (p *opsState) defaultTarget() string {
	if slices.Contains(p.packs, "ssh-baseline") {
		return "ssh-baseline"
	}
	if len(p.packs) > 0 {
		return p.packs[0]
	}
	return ""
}

// opsRecheck is the result card's 体检一次: it reruns the same pack with a
// fresh collection and marks what changed since the run before it.
func (a *App) opsRecheck() {
	op := a.ensureOps()
	if op.host == "" || op.busy {
		return
	}
	if op.target == "" {
		a.opsSelectTarget(op.defaultTarget(), false)
	}
	if op.target == "" {
		op.err = tr("还没有可复检的策略包：先体检一次")
		a.opsInvalidate()
		return
	}
	base := make(map[string]checks.Result, len(op.findings))
	for _, f := range op.findings {
		base[f.ID] = f.Result
	}
	op.recheckBase = base
	op.recheck = nil
	a.runChecks(true)
}

// opsExportReport writes the current conclusion as Markdown under
// ~/.hufu-ssh/exports and shows where it went.
func (a *App) opsExportReport() {
	op := a.ensureOps()
	if op.host == "" {
		return
	}
	path, err := opsWriteExport("ops-report-"+op.host+"-"+time.Now().Format("20060102-150405")+".md", a.opsReportMarkdown(op))
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
	} else {
		op.exportMsg = tr("已导出报告：") + path
	}
	a.opsInvalidate()
}

// opsExportFacts writes the facts snapshot as JSON under ~/.hufu-ssh/exports.
func (a *App) opsExportFacts() {
	op := a.ensureOps()
	if op.host == "" || op.facts == nil {
		return
	}
	b, err := json.MarshalIndent(*op.facts, "", "  ")
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
		a.opsInvalidate()
		return
	}
	b = append(b, '\n')
	path, err := opsWriteExport("ops-facts-"+op.host+"-"+time.Now().Format("20060102-150405")+".json", string(b))
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
	} else {
		op.exportMsg = tr("已导出快照：") + path
	}
	a.opsInvalidate()
}

// collectFacts runs facts.CollectCommand over one OpExec, parses the answer and
// caches it under ~/.hufu-ssh/facts/<host>.json, so the 巡检 tab can be rerun
// offline later. It is the header's secondary button 只读采集事实: read-only, no
// approval, no sudo.
func (a *App) collectFacts() {
	op := a.ensureOps()
	if op.busy || op.host == "" {
		return
	}
	op.busy = true
	op.err = ""
	op.gen++
	gen := op.gen
	host := op.host
	hooks := a.opsHooksFor()
	a.opsInvalidate()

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
			op.err = tr("采集事实失败：") + errMsg
			a.opsInvalidate()
			return
		}
		op.facts = &snap
		op.factsAt = snap.CollectedAt
		op.factsFromCache = false
		a.opsInvalidate()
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
// listening sockets does not push the rest of the table off the window.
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
func (a *App) opsSelectTarget(name string, profile bool) {
	op := a.ensureOps()
	if op.target == name && op.targetProfile == profile {
		return
	}
	op.target = name
	op.targetProfile = profile
	op.findings = nil
	op.counts = nil
	op.findingsFor = ""
	op.err = ""
	op.recheck = nil
	op.recheckBase = nil
	a.opsInvalidate()
}

// runChecks evaluates the selected pack or profile. collect=false is the
// offline rerun against the snapshot the window already has or the cached file;
// collect=true collects first, so one click goes from host to findings.
func (a *App) runChecks(collect bool) {
	op := a.ensureOps()
	if op.busy || op.host == "" {
		return
	}
	if op.target == "" {
		op.err = tr("先选择一个策略包或配置档")
		a.opsInvalidate()
		return
	}
	op.busy = true
	op.err = ""
	op.gen++
	gen := op.gen
	host := op.host
	target, profile := op.target, op.targetProfile
	hooks := a.opsHooksFor()
	// The window's snapshot is read here, on the main thread, so the background
	// half never touches the window state.
	var (
		paneFacts *facts.Facts
		paneAt    time.Time
		paneCache bool
	)
	if op.facts != nil {
		f := *op.facts
		paneFacts, paneAt, paneCache = &f, op.factsAt, op.factsFromCache
	}
	a.opsInvalidate()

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
			// No snapshot in the window yet: the cached file is what makes the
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
			op.err = tr("采集事实失败：") + errMsg
			a.opsInvalidate()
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
		op.recordConclusion(host, target, profile, *counts, finding, op.findingsAt)
		op.recordSceneRun(host, target, opsSceneRun{At: op.findingsAt, Verdict: opsCheckVerdict(*counts)})
		if op.recheckBase != nil {
			op.recheck = opsDiffRecheck(op.recheckBase, finding, *counts, target, op.findingsAt)
			op.recheckBase = nil
		}
		a.opsInvalidate()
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

// opsToggleCheckDetail opens or closes one finding's 详情.
func (a *App) opsToggleCheckDetail(id string) {
	op := a.ensureOps()
	if op.checksOpen == nil {
		op.checksOpen = map[string]bool{}
	}
	op.checksOpen[id] = !op.checksOpen[id]
	a.opsInvalidate()
}

// opsSetChecksFilter switches the 巡检 page's result filter ("" / fail / warn /
// skip).
func (a *App) opsSetChecksFilter(f string) {
	op := a.ensureOps()
	if op.checksFilter == f {
		return
	}
	op.checksFilter = f
	a.opsInvalidate()
}

// opsRemediate is the right-hand 整改 button of the overview and the checks
// page: switch to 整改 and select the action or runbook that fixes the finding.
func (a *App) opsRemediate(f checks.Finding) {
	op := a.ensureOps()
	op.tab = opsTabFix
	op.err = ""
	if s, ok := a.opsSuggestionFor(op, f); ok {
		a.opsApplySuggestion(s)
	}
	a.opsInvalidate()
}

// opsApplySuggestion selects the action or runbook a suggestion names on the
// 整改 page (the 整改 and 预览 buttons), so the human lands on the form or the
// step preview; selecting never sends anything.
func (a *App) opsApplySuggestion(s opsSuggestion) {
	op := a.ensureOps()
	op.tab = opsTabFix
	switch s.Kind {
	case "runbook":
		a.opsSelectRunbook(s.Target)
	case "safe":
		a.opsSelectSafe(s.Target)
	}
	a.opsInvalidate()
}

// ── safe actions ───────────────────────────────────────────────────────────

// opsFieldRank pins the three arguments the window owns first, then names the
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

// opsEditableFields drops the three arguments the window owns: the host is the
// window's, and confirm/dry_run are the plan-first switches the buttons drive. A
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
// the window sends the same shape an AI or MCP caller sends. A bad value is
// refused in Chinese: what is wrong and what to type instead.
func opsFieldValue(f opsField, raw string) (any, error) {
	switch f.kind {
	case "boolean":
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		}
		return nil, errors.New(tr("要填 true 或 false"))
	case "integer":
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New(tr("要填整数"))
		}
		return n, nil
	case "number":
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, errors.New(tr("要填数字"))
		}
		return n, nil
	case "array":
		out, err := opsArrayValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		return out, nil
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
			return nil, errors.New(tr("JSON 数组格式不对，例如 [\"/etc/a\",\"/etc/b\"]"))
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

// opsPlanArgs builds the JSON arguments safeops.Plan reads: the window's field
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
			return nil, fmt.Errorf("%s: %w", opsFieldLabel(f), err)
		}
		m[f.name] = v
	}
	return json.Marshal(m)
}

// opsSafeSpec is Plan for one intent: the same arguments the CLI and the AI
// engine send.
func opsSafeSpec(op *opsState, host string, confirm, dryRun bool) (*safeops.Spec, error) {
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
func (a *App) opsSelectSafe(name string) {
	op := a.ensureOps()
	if op.busy || op.safeSel == name {
		return
	}
	op.safeSel = name
	op.fields = nil
	op.planArgs = ""
	op.plan = nil
	op.planOut = ""
	op.planErr = ""
	op.guardDone = false
	op.awaitConfirm = false
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	op.detailPlan = false
	op.detailPrecheck = false
	op.expandResult = false
	op.recheck = nil
	op.err = ""
	schema, err := safeops.Schema(name)
	if err != nil {
		op.err = fmt.Sprintf(tr("这个安全动作不可用：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	op.fields = opsEditableFields(schema)
	a.opsInvalidate()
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
func (a *App) opsSafeDropStalePlan() {
	op := a.ensureOps()
	if op == nil || op.plan == nil {
		return
	}
	if opsArgsKey(op.fields, op.host, false, true) == op.planArgs {
		return
	}
	op.plan = nil
	op.planArgs = ""
	op.planOut = ""
	op.planErr = ""
	op.guardDone = false
	op.awaitConfirm = false
}

// opsSafePlan builds the plan locally and then runs the read-only guard on the
// host, so the human sees what would change and that the guards pass before
// anything is confirmed. Nothing here changes the host.
func (a *App) opsSafePlan() {
	op := a.ensureOps()
	if op.host == "" {
		return
	}
	if op.safeSel == "" {
		op.err = tr("先选择一个安全动作")
		a.opsInvalidate()
		return
	}
	if op.busy {
		return
	}
	spec, err := opsSafeSpec(op, op.host, false, true)
	if err != nil {
		op.plan = nil
		op.planArgs = ""
		op.planOut = ""
		op.planErr = ""
		op.awaitConfirm = false
		op.guardDone = false
		op.err = fmt.Sprintf(tr("生成计划失败：%s。请检查标 * 的必填字段再试。"), err.Error())
		a.opsInvalidate()
		return
	}
	// The tool and the argument fingerprint are taken here, on the main thread:
	// the guard runs on a goroutine and must not read the window (review B1).
	tool, argsKey := op.safeSel, opsArgsKey(op.fields, op.host, false, true)
	op.plan = spec
	op.planArgs = argsKey
	op.planOut = ""
	op.planErr = ""
	op.guardDone = false
	op.awaitConfirm = false
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	op.detailPlan = false
	op.detailPrecheck = false
	op.expandResult = false
	op.recheck = nil
	op.err = ""
	op.safeGen++
	gen := op.safeGen
	host := op.host
	hooks := a.opsHooksFor()
	script := opsGuardScript(spec)
	a.opsInvalidate()
	if script == "" {
		// No guard to run: the pre-check has nothing that could block, so the
		// flow moves on to 确认.
		op.guardDone = true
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
		op.guardDone = true
		if fail != "" {
			op.planOut = out
			op.planErr = fail
		} else {
			op.planOut = out
		}
		a.opsInvalidate()
	}
	a.opsJob(work, apply)
}

// opsSafeAskReal arms the in-window confirmation for the real run. Nothing is
// sent until 确认执行.
func (a *App) opsSafeAskReal() {
	op := a.ensureOps()
	if opsRealScript(op.plan) == "" {
		op.err = tr("先生成计划（Plan）")
		a.opsInvalidate()
		return
	}
	op.awaitConfirm = true
	a.opsInvalidate()
}

// opsSafeCancelConfirm is the confirm bar's 取消: it disarms the confirmation
// and sends nothing.
func (a *App) opsSafeCancelConfirm() {
	op := a.ensureOps()
	op.awaitConfirm = false
	a.opsInvalidate()
}

// opsSafeExecute sends the real script with RequireApproval, so the daemon's
// approval window asks the human once more and the audit trail records it.
func (a *App) opsSafeExecute() {
	op := a.ensureOps()
	op.awaitConfirm = false
	if op.host == "" || op.safeSel == "" {
		return
	}
	// A plan built from other arguments is not a plan for this form any more.
	if op.plan == nil || opsArgsKey(op.fields, op.host, false, true) != op.planArgs {
		op.err = tr("参数已改，请重新生成计划（Plan）")
		a.opsInvalidate()
		return
	}
	spec, err := opsSafeSpec(op, op.host, true, false)
	if err != nil {
		op.err = fmt.Sprintf(tr("参数有误：%s。请回到表单改对再重新生成计划（Plan）。"), err.Error())
		a.opsInvalidate()
		return
	}
	script := opsRealScript(spec)
	if script == "" {
		op.err = tr("这个动作没有可执行的脚本")
		a.opsInvalidate()
		return
	}
	op.safeGen++
	gen := op.safeGen
	op.busy = true
	op.err = ""
	op.safeOut = ""
	op.safeApproval = ""
	op.safeAt = time.Time{}
	op.expandResult = false
	op.detailPrecheck = false
	host := op.host
	tool := op.safeSel
	summary := opsActionSummary(tool, op.fields, op.plan)
	display := opsSafeDisplayName(tool)
	hooks := a.opsHooksFor()
	a.opsInvalidate()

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
			op.addAction(host, fmt.Sprintf(tr("%s（%s）· 失败"), display, summary))
		} else {
			op.err = ""
			op.addAction(host, fmt.Sprintf(tr("%s（%s）· 执行完成"), display, summary))
		}
		a.opsInvalidate()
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
// with no state yet, so the window's cards exist and the live states OnStep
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

// opsRunbookReset clears the preview state that belongs to the previous
// selection: the run panel, the full-definition toggle and the delete
// confirmation. The editor and its messages are the caller's business.
func (a *App) opsRunbookReset(id string) {
	op := a.ensureOps()
	op.rbSel = id
	op.rb = nil
	op.rbPanel = nil
	op.rbConfirm = false
	op.rbRunning = false
	op.rbDetail = false
	op.rbDel = false
	op.err = ""
	op.rbGen++
}

// opsSelectRunbook picks one runbook and loads it for the preview.
func (a *App) opsSelectRunbook(id string) {
	op := a.ensureOps()
	if op.rbSel == id && op.rb != nil {
		return
	}
	a.opsRunbookReset(id)
	op.rbErr = ""
	op.rbMsg = ""
	rb, err := runbook.LoadByName(id)
	if err != nil {
		op.err = fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	op.rb = &rb
	a.opsInvalidate()
}

// opsRunbookEntry returns the list entry of a runbook shown in the list.
func (p *opsState) opsRunbookEntry(id string) (runbook.Entry, bool) {
	for _, e := range p.runbooks {
		if e.ID == id {
			return e, true
		}
	}
	return runbook.Entry{}, false
}

// opsRunbookEditable reports whether the selected runbook can be edited or
// deleted: only a custom one living in ~/.hufu-ssh/runbooks. Built-in
// runbooks and the project level ./.hufu/runbooks stay read-only.
func (p *opsState) opsRunbookEditable() bool {
	e, ok := p.opsRunbookEntry(p.rbSel)
	return ok && runbook.InUserDir(e)
}

// opsReloadRunbooks re-reads the runbook list after a save or a delete and
// drops the cached metadata, so the list, the badges and loadRunbookInfo all
// show the new state.
func (a *App) opsReloadRunbooks() {
	op := a.ensureOps()
	op.runbooks = runbook.List()
	op.rbInfo = nil
	op.loadRunbookInfo()
}

// opsRunbookFreshID returns base, or base-2, base-3 … when a runbook with that
// id already exists, so 新建 and 复制为自定义 never silently replace one.
func (p *opsState) opsRunbookFreshID(base string) string {
	taken := map[string]bool{}
	for _, e := range p.runbooks {
		taken[e.ID] = true
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// opsRunbookNew opens the JSON editor for a brand-new custom runbook, seeded
// with the smallest valid document.
func (a *App) opsRunbookNew() {
	op := a.ensureOps()
	tpl := runbook.Runbook{
		Schema:    runbook.Schema,
		ID:        op.opsRunbookFreshID("custom-runbook"),
		Title:     tr("新自定义流程"),
		OnFailure: runbook.OnFailureStop,
		Steps:     []runbook.Step{{Name: tr("采集事实"), Facts: []string{"os"}}},
	}
	b, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "new", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookCopy opens the JSON editor seeded with the selected runbook under
// a fresh id (<id>-custom, never colliding with the original), so copying a
// built-in runbook cannot overwrite it.
func (a *App) opsRunbookCopy() {
	op := a.ensureOps()
	if op.rb == nil {
		op.rbErr = tr("先选择一个处置流程（Runbook）")
		a.opsInvalidate()
		return
	}
	cp := *op.rb
	cp.Steps = append([]runbook.Step(nil), op.rb.Steps...)
	cp.ID = op.opsRunbookFreshID(op.rb.ID + "-custom")
	cp.Title = strings.TrimSpace(cp.Title + " " + tr("（自定义）"))
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "copy", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookEdit opens the selected custom runbook in the JSON editor. A
// built-in runbook or one in the project level is refused: the editor never
// writes outside ~/.hufu-ssh/runbooks.
func (a *App) opsRunbookEdit() {
	op := a.ensureOps()
	if op.rb == nil || !op.opsRunbookEditable() {
		op.rbErr = tr("只能编辑或删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程")
		a.opsInvalidate()
		return
	}
	b, err := json.MarshalIndent(*op.rb, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "edit", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookEditorClose drops the editor without saving anything.
func (a *App) opsRunbookEditorClose() {
	op := a.ensureOps()
	op.rbEdit = nil
	a.opsInvalidate()
}

// opsRunbookSave is 校验并保存: the JSON is parsed, the id checked with
// ValidateName and the runbook with Validate before runbook.Save writes it
// atomically to ~/.hufu-ssh/runbooks/<id>.json. An invalid document is
// reported in Chinese and nothing is written.
func (a *App) opsRunbookSave() {
	op := a.ensureOps()
	ed := op.rbEdit
	if ed == nil {
		return
	}
	var rb runbook.Runbook
	if err := json.Unmarshal([]byte(ed.text), &rb); err != nil {
		ed.err = fmt.Sprintf(tr("JSON 解析失败：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	if err := runbook.ValidateName(rb.ID); err != nil {
		ed.err = opsRunbookErrText(err)
		a.opsInvalidate()
		return
	}
	if err := runbook.Validate(rb); err != nil {
		ed.err = opsRunbookErrText(err)
		a.opsInvalidate()
		return
	}
	path, err := runbook.Save(rb)
	if err != nil {
		ed.err = fmt.Sprintf(tr("保存失败：%s"), opsRunbookErrText(err))
		a.opsInvalidate()
		return
	}

	ed.err = ""
	op.rbEdit = nil
	a.opsReloadRunbooks()
	a.opsRunbookReset(rb.ID)
	op.rb = &rb
	op.rbMsg = fmt.Sprintf(tr("已保存自定义流程 %s：%s"), rb.ID, path)
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookAskDelete arms the delete confirmation for the selected custom
// runbook: a built-in one or one in the project level can never be deleted.
func (a *App) opsRunbookAskDelete() {
	op := a.ensureOps()
	if op.rb == nil || !op.opsRunbookEditable() {
		op.rbErr = tr("只能删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程；内置流程是只读的")
		a.opsInvalidate()
		return
	}
	op.rbDel = true
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookCancelDelete drops the armed delete.
func (a *App) opsRunbookCancelDelete() {
	op := a.ensureOps()
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookDelete removes the selected custom runbook from the user directory
// after the human confirmed it.
func (a *App) opsRunbookDelete() {
	op := a.ensureOps()
	if op.rb == nil || !op.rbDel {
		return
	}
	id := op.rbSel
	if !op.opsRunbookEditable() {
		op.rbDel = false
		op.rbErr = tr("只能删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程；内置流程是只读的")
		a.opsInvalidate()
		return
	}
	if err := runbook.Delete(id); err != nil {
		op.rbDel = false
		op.rbErr = fmt.Sprintf(tr("删除失败：%s"), opsRunbookErrText(err))
		a.opsInvalidate()
		return
	}
	a.opsReloadRunbooks()
	a.opsRunbookReset("")
	op.rbMsg = fmt.Sprintf(tr("已删除自定义流程 %s"), id)
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookErrText says a runbook validation or file error in Chinese: the
// kernel keeps its messages in English (the CLI prints them as they are), so
// the window maps the known ones and falls back to the original text.
func opsRunbookErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "runbook id is required"):
		return tr("流程 id 不能为空")
	case strings.HasPrefix(msg, "invalid runbook id"):
		return fmt.Sprintf(tr("流程 id 不合法（不能包含斜杠、冒号或 ..）：%s"), msg)
	case strings.Contains(msg, "runbook has no steps"):
		return tr("流程没有步骤（steps 不能为空）")
	case strings.Contains(msg, "is newer than this build"):
		return fmt.Sprintf(tr("schema 版本比当前程序新：%s"), msg)
	case strings.Contains(msg, "unknown on_failure"):
		return fmt.Sprintf(tr("on_failure 只能是 stop 或 rollback：%s"), msg)
	case strings.Contains(msg, "exec steps are not supported"):
		return fmt.Sprintf(tr("暂不支持 exec 步骤（只允许 safe / check / facts）：%s"), msg)
	case strings.Contains(msg, "skip_if is not supported"):
		return fmt.Sprintf(tr("暂不支持 skip_if：%s"), msg)
	case strings.Contains(msg, "needs exactly one of safe, check or facts"):
		return fmt.Sprintf(tr("每一步只能填 safe、check、facts 其中一个：%s"), msg)
	case strings.Contains(msg, "unknown safe tool"):
		return fmt.Sprintf(tr("未知的安全动作（safe）工具：%s"), msg)
	case strings.Contains(msg, "args must not name a host"):
		return fmt.Sprintf(tr("args 里不能写 host（主机由运行时的选择决定）：%s"), msg)
	case strings.Contains(msg, "args must be a JSON object"):
		return fmt.Sprintf(tr("args 必须是 JSON 对象：%s"), msg)
	case strings.Contains(msg, "unknown pack"):
		return fmt.Sprintf(tr("未知的检查包（check）：%s"), msg)
	case strings.Contains(msg, "facts sections must not be empty"):
		return fmt.Sprintf(tr("facts 的段名不能为空：%s"), msg)
	case strings.Contains(msg, "cannot locate the user runbooks directory"):
		return tr("找不到用户目录（~/.hufu-ssh/runbooks）")
	case strings.Contains(msg, "is not a custom runbook"):
		return fmt.Sprintf(tr("这不是用户目录里的自定义流程，不能删除：%s"), msg)
	}
	return msg
}

// opsRunbookAskReal arms the confirmation for a real run: a runbook changes the
// host, so the human says yes before it starts, and every changing step then
// carries RequireApproval anyway.
func (a *App) opsRunbookAskReal() {
	op := a.ensureOps()
	if op.rb == nil {
		op.err = tr("先选择一个处置流程（Runbook）")
		a.opsInvalidate()
		return
	}
	op.rbConfirm = true
	a.opsInvalidate()
}

// opsRunbookCancel confirms nothing: the armed real run is dropped.
func (a *App) opsRunbookCancel() {
	op := a.ensureOps()
	op.rbConfirm = false
	a.opsInvalidate()
}

// opsRunner wires runbook.Executor to the daemon: every step is one OpExec with
// source=gui, the run id as the audit session, and RequireApproval for the
// steps that change something — the same shape the CLI's run command sends.
func (a *App) opsRunner(rb runbook.Runbook) *runbook.Executor {
	hooks := a.opsHooksFor()
	host := a.ensureOps().host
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
func (a *App) opsRunbookStart(dry bool) {
	op := a.ensureOps()
	if op.rbRunning || op.host == "" {
		return
	}
	if op.rb == nil {
		op.err = tr("先选择一个处置流程（Runbook）")
		a.opsInvalidate()
		return
	}
	rb := *op.rb
	host := op.host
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
	panel.setReport(opsRunbookSkeleton(rb, host, dry))
	ex := a.opsRunner(rb)
	a.opsInvalidate()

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
					a.opsInvalidate()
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
			op.err = tr("处置流程没有跑起来：") + rep.Error
		}
		title := op.runbookInfo(rb.ID).Title
		if title == "" {
			title = rb.ID
		}
		verdict := tr("完成")
		if rep.Result != runbook.ResultOK {
			verdict = tr("未通过")
		}
		if dry {
			op.addAction(host, fmt.Sprintf(tr("%s · 试运行 · %s"), tr(title), verdict))
		} else {
			op.addAction(host, fmt.Sprintf(tr("%s · 真实运行 · %s"), tr(title), verdict))
		}
		// A finished run is a finished scene run: the card's 上次运行 line
		// follows the same runbook id the 整改 page ran.
		runVerdict := opsSceneVerdictOK
		if rep.Result != runbook.ResultOK {
			runVerdict = opsSceneVerdictFail
		}
		op.recordSceneRun(host, rb.ID, opsSceneRun{At: time.Now(), Verdict: runVerdict, Dry: dry})
		a.opsInvalidate()
	}
	a.opsJob(work, apply)
}

// ── scene catalogue (issue #43) ────────────────────────────────────────────

// A scene is one thing the operator can run from 场景: a policy pack, a profile
// (several packs run together) or a runbook. There is no new DSL and no new
// runner: the catalogue is the packs, profiles and runbooks already on this
// machine plus their optional metadata, and 运行 drives the very same paths 巡检
// and 整改 use.
const (
	opsSceneKindPack    = "pack"
	opsSceneKindProfile = "profile"
	opsSceneKindRunbook = "runbook"

	opsSceneSourceBuiltin = "builtin"
	opsSceneSourceUser    = "user"
	opsSceneSourceProject = "project"
)

// opsScene is one card of the scene catalogue.
type opsScene struct {
	id       string
	kind     string // opsSceneKindPack | opsSceneKindProfile | opsSceneKindRunbook
	title    string // the document's own title, through tr
	desc     string // the document's description; empty means a fallback sentence
	category string // one of checks.Categories
	tags     []string
	applies  *checks.AppliesTo
	source   string // opsSceneSourceBuiltin | opsSceneSourceUser | opsSceneSourceProject
	items    int    // checks of a pack, packs of a profile, steps of a runbook
	// ai is the effective AI participation of the scene (issue #44 phase 2):
	// the document's own `ai` declaration (for a runbook fused with its
	// steps' declarations), else the global setting. It is displayed only:
	// the enforcement lives in opstools and the AI tools.
	ai string // checks.AIModeAllow | checks.AIModeAsk | checks.AIModeDeny
}

// opsSceneCategoryDefaults is the fallback category of the built-in objects:
// they ship without the optional metadata (issue #43 keeps every old file
// working untouched), so their category comes from here. A document carrying
// its own category always wins; anything else without one is 自定义.
var opsSceneCategoryDefaults = map[string]string{
	"dengbao-l3":         checks.CategoryCompliance, // the pack, and the profile of the same id
	"ssh-baseline":       checks.CategoryPatrol,
	"net-firewall":       checks.CategoryPatrol,
	"ssh-hardening":      checks.CategoryHardening, // the runbook
	"ssh-hardening-post": checks.CategoryHardening, // its closing re-check
	"openssh-upgrade":    checks.CategoryUpgrade,   // the runbook
	"ssh-upgrade-post":   checks.CategoryUpgrade,   // its closing re-check
	"cve-remediate":      checks.CategoryVuln,
	"account-rotate":     checks.CategoryAccount,
}

// opsSceneDescDefaults is the one-sentence description of the built-in scenes
// that predate the description field. A document's own description wins.
var opsSceneDescDefaults = map[string]string{
	"dengbao-l3":      "按等保 2.0 三级要求检查 sshd 配置与账号基线",
	"ssh-baseline":    "禁止 root 登录、口令认证等 OpenSSH 基础项",
	"net-firewall":    "检查 sshd 端口与监听端口是否被防火墙放行",
	"ssh-hardening":   "逐键改 sshd_config，每步备份校验，失败自动回滚",
	"openssh-upgrade": "升级 openssh-server 并 reload sshd，再复检",
	"cve-remediate":   "升级 OpenSSL / OpenSSH 补丁并复检版本与配置",
	"account-rotate":  "锁定默认/临时账户口令并复检空口令账号",
}

// sceneByID finds one card of the catalogue.
func (p *opsState) sceneByID(id string) (opsScene, bool) {
	for _, sc := range p.scenes {
		if sc.id == id {
			return sc, true
		}
	}
	return opsScene{}, false
}

// buildScenes is the 场景 catalogue: checks.ListEntries() (packs and profiles)
// plus runbook.List(), one card per id. A shared id resolves the way the window
// runs it: a pack wins over a profile of the same name (the built-in dengbao-l3
// is both, and its card has always been the pack), and a runbook answers for an
// id neither of them claims. A *-post pack is the closing re-check of a runbook
// (ssh-hardening-post of ssh-hardening, ssh-upgrade-post of openssh-upgrade),
// so it is no scene card of its own and stays selectable in 巡检.
func (p *opsState) buildScenes() []opsScene {
	var out []opsScene
	seen := map[string]bool{}
	add := func(sc opsScene) {
		if sc.id == "" || seen[sc.id] || opsSceneHidden(sc) {
			return
		}
		seen[sc.id] = true
		out = append(out, sc)
	}
	// The global AI participation is the fallback of every scene's AI badge
	// (the declaration wins over it; both are displayed, nothing runs here).
	globalAI := opstools.AIParticipation()
	entries := checks.ListEntries()
	for _, e := range entries {
		if e.Kind != checks.KindPack {
			continue
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindPack, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: opsSceneSource(e.Source), items: e.Items,
			ai: checks.EffectiveAIMode(e.AI, globalAI),
		})
	}
	for _, e := range entries {
		if e.Kind != checks.KindProfile {
			continue
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindProfile, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: opsSceneSource(e.Source), items: e.Items,
			ai: checks.EffectiveAIMode(e.AI, globalAI),
		})
	}
	for _, e := range p.runbooks {
		src := opsSceneSourceProject
		switch {
		case runbook.IsBuiltin(e):
			src = opsSceneSourceBuiltin
		case runbook.InUserDir(e):
			src = opsSceneSourceUser
		}
		// A runbook's AI mode fuses its own declaration with every step's,
		// so the badge says what runbook_run would really enforce.
		ai := checks.EffectiveAIMode(e.AI, globalAI)
		if rb, rerr := runbook.LoadByName(e.ID); rerr == nil {
			ai = runbook.AIMode(rb, globalAI)
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindRunbook, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: src, items: e.Steps,
			ai: ai,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := opsSceneKindRank(out[i].kind), opsSceneKindRank(out[j].kind); ri != rj {
			return ri < rj
		}
		return out[i].id < out[j].id
	})
	return out
}

// opsSceneKindRank orders the cards: packs, then profiles, then runbooks.
func opsSceneKindRank(kind string) int {
	switch kind {
	case opsSceneKindPack:
		return 0
	case opsSceneKindProfile:
		return 1
	}
	return 2
}

// opsSceneHidden reports whether a listed object is not a scene card of its
// own: a *-post pack is the closing re-check of a runbook.
func opsSceneHidden(sc opsScene) bool {
	return sc.kind == opsSceneKindPack && strings.HasSuffix(sc.id, "-post")
}

// opsSceneCategory is the card's category: the document's own, else the
// built-in table, else 自定义.
func opsSceneCategory(id, own string) string {
	if own != "" {
		return own
	}
	if c, ok := opsSceneCategoryDefaults[id]; ok {
		return c
	}
	return checks.CategoryCustom
}

// opsSceneSource maps a checks source level to a card source.
func opsSceneSource(level string) string {
	switch level {
	case checks.SourceEmbedded:
		return opsSceneSourceBuiltin
	case checks.SourceUser:
		return opsSceneSourceUser
	}
	return opsSceneSourceProject
}

// titleText is the card's title in the current language.
func (sc opsScene) titleText() string { return tr(sc.title) }

// descText is the card's one sentence: the document's description, the
// built-in one-sentence, or a sentence naming what the scene holds.
func (sc opsScene) descText() string {
	if sc.desc != "" {
		return tr(sc.desc)
	}
	if d, ok := opsSceneDescDefaults[sc.id]; ok {
		return tr(d)
	}
	switch sc.kind {
	case opsSceneKindPack:
		return fmt.Sprintf(tr("策略包，共 %d 条检查"), sc.items)
	case opsSceneKindProfile:
		return fmt.Sprintf(tr("配置档，合跑 %d 个策略包"), sc.items)
	}
	return fmt.Sprintf(tr("处置流程，共 %d 步"), sc.items)
}

// itemsText is the count on the card: 检查条数, 策略包个数 or 步骤数.
func (sc opsScene) itemsText() string {
	switch sc.kind {
	case opsSceneKindPack:
		return fmt.Sprintf(tr("%d 条检查"), sc.items)
	case opsSceneKindProfile:
		return fmt.Sprintf(tr("%d 个策略包"), sc.items)
	}
	return fmt.Sprintf(tr("%d 步"), sc.items)
}

// opsSceneSourceLabel is the short source marker of a card: 内置 / 自定义 /
// 工作区.
func opsSceneSourceLabel(source string) string {
	switch source {
	case opsSceneSourceBuiltin:
		return "内置"
	case opsSceneSourceUser:
		return "自定义"
	}
	return "工作区"
}

// opsSceneSourcePill is the source marker of the detail panel: every read-only
// level says so, only the user level is writable.
func opsSceneSourcePill(source string) string {
	switch source {
	case opsSceneSourceBuiltin:
		return "内置·只读"
	case opsSceneSourceUser:
		return "自定义"
	}
	return "工作区·只读"
}

// opsSceneSourceTone is the pill colour: the writable user level is the green
// one, the read-only levels are muted.
func opsSceneSourceTone(t *ui.Theme, source string) ui.Color {
	if source == opsSceneSourceUser {
		return t.Success
	}
	return t.TextMuted
}

// sceneCategories lists the categories the catalogue really has, in the
// vocabulary's order, for the filter chips (全部 is drawn separately).
func (p *opsState) sceneCategories() []string {
	have := map[string]bool{}
	for _, sc := range p.scenes {
		have[sc.category] = true
	}
	var out []string
	for _, c := range checks.Categories {
		if have[c] {
			out = append(out, c)
		}
	}
	return out
}

// visibleScenes is the cards the filters leave: the category chip and the
// search box (title, id, description, tags and category, case-insensitive).
func (p *opsState) visibleScenes() []opsScene {
	q := strings.ToLower(strings.TrimSpace(p.sceneQuery))
	out := make([]opsScene, 0, len(p.scenes))
	for _, sc := range p.scenes {
		if p.sceneCat != "" && sc.category != p.sceneCat {
			continue
		}
		if q != "" && !sc.matches(q) {
			continue
		}
		out = append(out, sc)
	}
	return out
}

// matches reports whether the lower-cased query q names this scene: its title,
// id, description, category or one of its tags.
func (sc opsScene) matches(q string) bool {
	for _, s := range []string{sc.id, sc.title, sc.descText(), sc.category} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	for _, tag := range sc.tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

// opsSceneSetCat is a click on one category chip ("" is 全部).
func (a *App) opsSceneSetCat(cat string) {
	op := a.ensureOps()
	if op.sceneCat == cat {
		return
	}
	op.sceneCat = cat
	a.opsInvalidate()
}

// opsSceneToggle opens or closes one card's detail panel.
func (a *App) opsSceneToggle(id string) {
	op := a.ensureOps()
	if op.sceneSel == id {
		op.sceneSel = ""
	} else {
		op.sceneSel = id
	}
	op.packEdit = nil
	op.packDel = false
	op.packMsg = ""
	op.packErr = ""
	a.opsInvalidate()
}

// opsSceneRun is what a card's 运行 button does (issue #41 F, kept by issue
// #43): a check scene switches to 巡检, selects the pack or profile and starts
// 体检 at once; a runbook scene opens its preview on 整改 and stops at 试运行,
// never running it by itself.
func (a *App) opsSceneRun(sc opsScene) {
	op := a.ensureOps()
	op.err = ""
	if sc.kind == opsSceneKindRunbook {
		op.tab = opsTabFix
		a.opsSelectRunbook(sc.id)
		a.opsInvalidate()
		return
	}
	op.tab = opsTabChecks
	a.opsSelectTarget(sc.id, sc.kind == opsSceneKindProfile)
	a.opsCheckup()
}

// opsCheckVerdict is the persisted one-word verdict of a check run.
func opsCheckVerdict(c checks.Counts) string {
	switch {
	case c.Fail > 0:
		return opsSceneVerdictFail
	case c.Warn > 0:
		return opsSceneVerdictWarn
	}
	return opsSceneVerdictOK
}

// opsSceneRunVerdictText is the word beside 上次运行: a check scene reads 正常 /
// 需注意 / 有风险, a runbook scene 完成 / 未通过 (with the dry-run note).
func opsSceneRunVerdictText(sc opsScene, run opsSceneRun) string {
	if sc.kind != opsSceneKindRunbook {
		switch run.Verdict {
		case opsSceneVerdictFail:
			return tr("有风险")
		case opsSceneVerdictWarn:
			return tr("需注意")
		}
		return tr("正常")
	}
	if run.Dry {
		if run.Verdict == opsSceneVerdictFail {
			return tr("未通过（试运行）")
		}
		return tr("完成（试运行）")
	}
	if run.Verdict == opsSceneVerdictFail {
		return tr("未通过")
	}
	return tr("完成")
}

// opsSceneRunLine is the card's 上次运行 line: 「上次运行：结论 · 时间」, or just
// the time when a status file written before issue #43 recorded no verdict.
func opsSceneRunLine(sc opsScene, run opsSceneRun) string {
	if run.Verdict == "" {
		return fmt.Sprintf(tr("上次运行：%s"), shortAgo(run.At))
	}
	return fmt.Sprintf(tr("上次运行：%s · %s"), opsSceneRunVerdictText(sc, run), shortAgo(run.At))
}

// ── custom packs (issue #43 phase 2) ───────────────────────────────────────

// opsReloadScenes rebuilds the catalogue from the local catalogues after a
// save or a delete, so the cards, the 巡检 chips and the 整改 list all show
// the new state.
func (a *App) opsReloadScenes() {
	op := a.ensureOps()
	op.packs = nil
	op.profiles = nil
	op.packTitles = nil
	op.profTitles = nil
	op.scenes = nil
	op.rbInfo = nil
	op.loadLists()
}

// opsReloadScenesIfLoaded rebuilds the scene catalogue only when the window
// already built it: changing the global AI participation (ai.policy.
// participation) must update the AI badges on the cards at once, without
// forcing the catalogue to load on a window that never opened it.
func (a *App) opsReloadScenesIfLoaded() {
	if a.ops == nil {
		return
	}
	a.ops.scenes = nil
	a.ops.loadLists()
}

// opsPackFreshID returns base, or base-2, base-3 … when a pack or profile of
// that name exists, so 新建 and 复制为自定义 never silently replace one.
func (p *opsState) opsPackFreshID(base string) string {
	taken := map[string]bool{}
	for _, n := range p.packs {
		taken[n] = true
	}
	for _, n := range p.profiles {
		taken[n] = true
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// opsPackNew opens the JSON editor for a brand-new custom pack, seeded with
// the smallest valid document.
func (a *App) opsPackNew() {
	op := a.ensureOps()
	tpl := checks.Pack{
		Schema:   checks.Schema,
		ID:       op.opsPackFreshID("custom-pack"),
		Title:    "新自定义策略包",
		Category: checks.CategoryCustom,
		Checks: []checks.Check{{
			ID: "custom.os", Title: "发行版是 ubuntu", Path: "os.id", Op: "eq", Value: "ubuntu",
		}},
	}
	b, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "new", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackCopy opens the JSON editor seeded with the expanded pack under a
// fresh id (<id>-custom, never colliding with the original), so copying a
// built-in pack cannot overwrite it.
func (a *App) opsPackCopy() {
	op := a.ensureOps()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack {
		op.packErr = tr("先展开一个策略包场景")
		a.opsInvalidate()
		return
	}
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		op.packErr = fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	pk.ID = op.opsPackFreshID(sc.id + "-custom")
	pk.Title = strings.TrimSpace(pk.Title + " " + tr("（自定义）"))
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "copy", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackEdit opens the expanded custom pack in the JSON editor. A built-in
// pack, a pack of the project level and a directory-shaped pack are refused:
// the editor never writes outside ~/.hufu-ssh/policies/<id>.json.
func (a *App) opsPackEdit() {
	op := a.ensureOps()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能编辑或删除用户目录（~/.hufu-ssh/policies）里的自定义策略包")
		a.opsInvalidate()
		return
	}
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		op.packErr = fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "edit", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackEditorClose drops the editor without saving anything.
func (a *App) opsPackEditorClose() {
	op := a.ensureOps()
	op.packEdit = nil
	a.opsInvalidate()
}

// opsPackSave is 校验并保存: the JSON is parsed, the id checked with
// ValidateName and the pack with its metadata by checks.SavePack, which writes
// it atomically to ~/.hufu-ssh/policies/<id>.json. An invalid document is
// reported in Chinese and nothing is written.
func (a *App) opsPackSave() {
	op := a.ensureOps()
	ed := op.packEdit
	if ed == nil {
		return
	}
	var pk checks.Pack
	if err := json.Unmarshal([]byte(ed.text), &pk); err != nil {
		ed.err = fmt.Sprintf(tr("JSON 解析失败：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	path, err := checks.SavePack(pk)
	if err != nil {
		ed.err = opsPackErrText(err)
		a.opsInvalidate()
		return
	}
	id := strings.TrimSpace(pk.ID)
	ed.err = ""
	op.packEdit = nil
	a.opsReloadScenes()
	op.tab = opsTabScenes
	op.sceneSel = id
	op.packDel = false
	op.packMsg = fmt.Sprintf(tr("已保存自定义策略包 %s：%s"), id, path)
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackAskDelete arms the delete confirmation for the expanded custom pack:
// a built-in, project-level or directory-shaped pack can never be deleted.
func (a *App) opsPackAskDelete() {
	op := a.ensureOps()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能删除用户目录（~/.hufu-ssh/policies）里的自定义策略包；内置策略包是只读的")
		a.opsInvalidate()
		return
	}
	op.packDel = true
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackCancelDelete drops the armed delete.
func (a *App) opsPackCancelDelete() {
	op := a.ensureOps()
	op.packDel = false
	a.opsInvalidate()
}

// opsPackDelete removes the expanded custom pack from the user directory after
// the human confirmed it, then rebuilds the catalogue.
func (a *App) opsPackDelete() {
	op := a.ensureOps()
	if !op.packDel {
		return
	}
	id := op.sceneSel
	op.packDel = false
	sc, ok := op.sceneByID(id)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能删除用户目录（~/.hufu-ssh/policies）里的自定义策略包；内置策略包是只读的")
		a.opsInvalidate()
		return
	}
	if err := checks.DeletePack(id); err != nil {
		op.packErr = fmt.Sprintf(tr("删除失败：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	op.sceneSel = ""
	a.opsReloadScenes()
	op.packMsg = fmt.Sprintf(tr("已删除自定义策略包 %s"), id)
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackErrText says a pack validation or file error in Chinese: the kernel
// keeps its messages in English (the CLI prints them as they are), so the
// window maps the known ones and falls back to the original text.
func opsPackErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "pack name is required"):
		return tr("策略包 id 不能为空")
	case strings.HasPrefix(msg, "invalid pack name"):
		return fmt.Sprintf(tr("策略包 id 不合法（不能包含斜杠、冒号或 ..）：%s"), msg)
	case strings.Contains(msg, "pack has no checks"):
		return tr("策略包没有检查项（checks 不能为空）")
	case strings.Contains(msg, "is newer than this build"):
		return fmt.Sprintf(tr("schema 版本比当前程序新：%s"), msg)
	case strings.Contains(msg, "unknown category"):
		return fmt.Sprintf(tr("未知的分类（category）：%s"), msg)
	case strings.Contains(msg, "must not contain NUL or a line break"):
		return fmt.Sprintf(tr("元数据不能包含 NUL 或换行：%s"), msg)
	case strings.Contains(msg, "is too long"):
		return fmt.Sprintf(tr("元数据超长：%s"), msg)
	case strings.Contains(msg, "too many"):
		return fmt.Sprintf(tr("标签或适用项太多：%s"), msg)
	case strings.Contains(msg, "is empty"):
		return fmt.Sprintf(tr("标签或适用项不能为空：%s"), msg)
	case strings.Contains(msg, "duplicate check id"):
		return fmt.Sprintf(tr("检查项 id 重复：%s"), msg)
	case strings.Contains(msg, "has no id"):
		return fmt.Sprintf(tr("有检查项缺少 id：%s"), msg)
	case strings.Contains(msg, "needs exactly one of path, all or any"):
		return fmt.Sprintf(tr("每条检查只能填 path、all、any 其中一个：%s"), msg)
	case strings.Contains(msg, "unknown operator"):
		return fmt.Sprintf(tr("未知的比较符（op）：%s"), msg)
	case strings.Contains(msg, "needs a string pattern"):
		return fmt.Sprintf(tr("matches / not_matches 需要字符串：%s"), msg)
	case strings.Contains(msg, "cannot locate the user policies directory"):
		return tr("找不到用户目录（~/.hufu-ssh/policies）")
	case strings.Contains(msg, "is not a custom pack"):
		return fmt.Sprintf(tr("这不是用户目录里的自定义策略包，不能删除：%s"), msg)
	}
	return msg
}
