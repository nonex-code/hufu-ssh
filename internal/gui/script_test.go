package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// ── wiring: the pane is a session tab mode like 系统 / 容器 ────────────────

// The 脚本 pane is one mode of a session tab: showScript opens it and closes
// the other panes, every other pane's show function closes it, and the toolbar
// button carries the mode:script key.
func TestScriptPaneWiring(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, nil)
	a.showTerminal(tb)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	if err := tt.Click("脚本"); err != nil {
		t.Fatalf("click the 脚本 mode button: %v", err)
	}
	if tb.mode() != modeScript {
		t.Fatalf("mode = %v, want modeScript", tb.mode())
	}
	if tb.scriptPane == nil || !tb.scriptPane.open {
		t.Fatal("showScript did not open the pane")
	}
	tt.Frame()
	if !tt.HasText("直接做") {
		t.Fatalf("the 脚本 pane is not drawn: %v", tt.Texts())
	}

	// Every other pane's show closes the 脚本 pane.
	for name, show := range map[string]func(*terminalTab){
		"monitor":  a.showMonitor,
		"forward":  a.showForward,
		"files":    a.showFiles,
		"terminal": a.showTerminal,
	} {
		a.showScript(tb)
		show(tb)
		if tb.scriptPane.open {
			t.Fatalf("show%s left the 脚本 pane open (mode %v)", name, tb.mode())
		}
	}
	// 系统 and 容器 close it too.
	a.showScript(tb)
	a.showSystem(tb)
	if tb.scriptPane.open {
		t.Fatalf("showSystem left the 脚本 pane open (mode %v)", tb.mode())
	}
	a.showScript(tb)
	a.showContainer(tb)
	if tb.scriptPane.open {
		t.Fatalf("showContainer left the 脚本 pane open (mode %v)", tb.mode())
	}
}

// ── the picker and 直接做 ──────────────────────────────────────────────────

// The header's script selector lists every script of the library (built-in and
// custom) under its own name, grouped by category and filterable by category
// and search; picking one loads its flow.
func TestScriptPickerListsAndSelects(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()

	if err := tt.Click("脚本：选择脚本"); err != nil {
		t.Fatalf("open the picker: %v", err)
	}
	tt.Frame()
	if !st.pickOpen {
		t.Fatal("clicking the selector did not open the picker")
	}
	for _, want := range []string{
		"选择脚本", "OpenSSH 与基础主机基线", "等保 2.0 三级 · 主机与 OpenSSH 基线",
		"OpenSSH 加固（单机）", "端口与防火墙放行巡检", "合规", "内置",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the picker is missing %q: %v", want, tt.Texts())
		}
	}
	// Grouped by category: the 加固 heading precedes its runbook.
	if opsLabelIndex(tt, "加固") > opsLabelIndex(tt, "OpenSSH 加固（单机）") {
		t.Fatalf("the picker is not grouped by category: %v", tt.Texts())
	}
	// Category filter and search narrow the list.
	st.pickCat = checks.CategoryHardening
	tt.Frame()
	if !tt.HasText("OpenSSH 加固（单机）") || tt.HasText("端口与防火墙放行巡检") {
		t.Fatalf("the 加固 filter did not narrow the picker: %v", tt.Texts())
	}
	st.pickCat = ""
	st.pickQuery = "防火墙"
	tt.Frame()
	if !tt.HasText("端口与防火墙放行巡检") || tt.HasText("OpenSSH 加固（单机）") {
		t.Fatalf("searching 防火墙 did not narrow the picker: %v", tt.Texts())
	}
	st.pickQuery = ""
	tt.Frame()

	// Clicking an item selects it and closes the picker.
	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("pick a script: %v", err)
	}
	tt.Frame()
	if st.kind != opsSceneKindPack || st.target != "ssh-baseline" || st.pickOpen {
		t.Fatalf("after picking: kind=%q target=%q pickOpen=%v", st.kind, st.target, st.pickOpen)
	}
	if !tt.HasText("运行脚本") {
		t.Fatalf("the assessment flow is not drawn: %v", tt.Texts())
	}
	// A runbook script loads its preview, never running by itself.
	if err := tt.Click("脚本：OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("reopen the picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("pick the runbook: %v", err)
	}
	tt.Frame()
	if st.kind != opsSceneKindRunbook || st.rbSel != "ssh-hardening" || st.rb == nil {
		t.Fatalf("runbook pick: kind=%q rbSel=%q loaded=%v", st.kind, st.rbSel, st.rb != nil)
	}
	if st.rbPanel != nil {
		t.Fatal("picking a runbook ran it")
	}
	if !tt.HasText("试运行（dry-run）") || !tt.HasText("真实运行") {
		t.Fatalf("the runbook preview is missing its buttons: %v", tt.Texts())
	}
}

// 直接做 picks any policy pack or profile, or one single safe action, without
// going through the script list: the pack runs the assessment flow, the
// profile its combined checks, the safe action its plan-first form.
func TestScriptDirectDoPackProfileAndSafe(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, opsAnswerFacts)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	if err := tt.Click("直接做"); err != nil {
		t.Fatalf("open 直接做: %v", err)
	}
	tt.Frame()
	if !st.directOpen {
		t.Fatal("直接做 did not open its panel")
	}
	for _, want := range []string{"检查包 / 配置档", "安全动作", "OpenSSH 与基础主机基线", "配置档 · dengbao-l3", "安全写文件", "ssh_safe_write"} {
		if !tt.HasText(want) {
			t.Fatalf("直接做 is missing %q: %v", want, tt.Texts())
		}
	}
	// A pack straight from 直接做: no runbook index looked up first.
	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("pick a pack in 直接做: %v", err)
	}
	tt.Frame()
	if st.directOpen || st.kind != opsSceneKindPack || st.target != "ssh-baseline" || st.targetProfile {
		t.Fatalf("after picking a pack: directOpen=%v kind=%q target=%q profile=%v", st.directOpen, st.kind, st.target, st.targetProfile)
	}
	if len(*seen) != 0 {
		t.Fatalf("picking a pack sent %d requests", len(*seen))
	}
	if err := tt.Click("运行脚本"); err != nil {
		t.Fatalf("click 运行脚本: %v", err)
	}
	tt.Frame()
	if len(*seen) != 1 || st.counts == nil || len(st.findings) == 0 {
		t.Fatalf("运行脚本: requests=%d counts=%v findings=%d", len(*seen), st.counts, len(st.findings))
	}

	// A profile straight from 直接做 runs more than one pack.
	if err := tt.Click("直接做"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("配置档 · dengbao-l3"); err != nil {
		t.Fatalf("pick the profile in 直接做: %v", err)
	}
	tt.Frame()
	if st.target != "dengbao-l3" || !st.targetProfile || st.kind != opsSceneKindProfile {
		t.Fatalf("after picking the profile: target=%q profile=%v kind=%q", st.target, st.targetProfile, st.kind)
	}
	if err := tt.Click("运行脚本"); err != nil {
		t.Fatalf("运行脚本 the profile: %v", err)
	}
	tt.Frame()
	if st.findingsFor != "dengbao-l3" || st.counts == nil {
		t.Fatalf("profile run = %q, counts %v", st.findingsFor, st.counts)
	}
	profileTotal := st.counts.Pass + st.counts.Fail + st.counts.Warn + st.counts.Skip
	if profileTotal <= 10 {
		t.Fatalf("profile counts %v look like a single pack", *st.counts)
	}

	// A single safe action straight from 直接做: its form, never a host field.
	if err := tt.Click("直接做"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("安全写文件"); err != nil {
		t.Fatalf("pick a safe action in 直接做: %v", err)
	}
	tt.Frame()
	if st.kind != "safe" || st.safeSel != "ssh_safe_write" || len(st.fields) == 0 {
		t.Fatalf("safe pick: kind=%q safeSel=%q fields=%d", st.kind, st.safeSel, len(st.fields))
	}
	for _, f := range st.fields {
		if f.name == "host" || f.name == "confirm" || f.name == "dry_run" {
			t.Fatalf("the form offers %q, which the pane owns", f.name)
		}
	}
	if !tt.HasText("路径 *") || !tt.HasText("计划（Plan）") {
		t.Fatalf("the safe form is not drawn: %v", tt.Texts())
	}
}

// ── assessment scripts ─────────────────────────────────────────────────────

// One click goes from the host to findings: 运行脚本 collects the facts
// read-only and evaluates the pack, the offline rerun sends nothing, a profile
// runs more packs, and a host with no snapshot and no cache says what to do.
func TestScriptAssessmentRunRerunOfflineAndProfile(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	if !tt.HasText("选好脚本后点「运行脚本」") {
		t.Fatalf("the empty assessment hint is missing: %v", tt.Texts())
	}
	if err := tt.Click("运行脚本"); err != nil {
		t.Fatalf("click 运行脚本: %v", err)
	}
	tt.Frame()
	if len(*seen) != 1 {
		t.Fatalf("运行脚本 sent %d requests, want 1 (the facts collection)", len(*seen))
	}
	req := (*seen)[0]
	if req.Op != proto.OpExec || req.Source != proto.SourceGUI || req.Tool != "ops_facts" {
		t.Fatalf("collection request = %+v", req)
	}
	if len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
		t.Fatalf("collection command = %v", req.Command)
	}
	if req.RequireApproval {
		t.Fatal("collecting facts is read-only and must not ask for approval")
	}
	if st.facts == nil || st.factsFromCache {
		t.Fatalf("facts = %v fromCache = %v", st.facts != nil, st.factsFromCache)
	}
	if st.counts == nil || len(st.findings) == 0 || st.findingsCache {
		t.Fatalf("no fresh findings: counts=%v findings=%d cache=%v", st.counts, len(st.findings), st.findingsCache)
	}
	failed := false
	for _, f := range st.findings {
		if f.Result == checks.Fail && f.ID == "ssh.no-root-login" {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("the baseline pack found no FAIL for the root login: %+v", st.findings)
	}
	for _, want := range []string{"FAIL", "ssh.no-root-login", opsCountsText(*st.counts), "脚本：ssh-baseline", "有风险"} {
		if !tt.HasText(want) {
			t.Fatalf("the findings view is missing %q: %v", want, tt.Texts())
		}
	}
	// The first run of a host is compared with nothing: 第一次体检.
	if !tt.HasText("上次 vs 本次") || !tt.HasText("第一次体检") {
		t.Fatalf("the first-run comparison is missing: %v", tt.Texts())
	}
	// The raw evidence stays folded under 查看详情, and the plain evidence is shown.
	if !tt.HasText("当前值 yes，要求为 no") {
		t.Fatalf("plain evidence is missing: %v", tt.Texts())
	}
	if err := tt.Click("查看详情：禁止 root 直接登录"); err != nil {
		t.Fatalf("open 查看详情: %v", err)
	}
	tt.Frame()
	if !tt.HasText(`sshd.effective.PermitRootLogin = "yes", want eq "no"`) {
		t.Fatalf("查看详情 did not reveal the raw condition: %v", tt.Texts())
	}

	// The facts cache file is written so the offline rerun works.
	if _, err := facts.Load("prod"); err != nil {
		t.Fatalf("facts cache was not written: %v", err)
	}
	// The offline rerun in a fresh tab sends nothing.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	seen2 := stubScript(tb2, nil)
	a2.showScript(tb2)
	a2.scriptChoose(tb2, opsSceneKindPack, "ssh-baseline")
	a2.scriptRunChecks(tb2, false)
	if len(*seen2) != 0 {
		t.Fatalf("the cached rerun touched the host: %+v", *seen2)
	}
	st2 := tb2.scriptPane.state()
	if !st2.findingsCache || st2.findingsFor != "ssh-baseline" || st2.counts == nil || st2.counts.Fail == 0 {
		t.Fatalf("cached rerun: cache=%v for=%q counts=%v", st2.findingsCache, st2.findingsFor, st2.counts)
	}
	tt2 := ui.NewTester(scriptViewer(a2, tb2), 1200, 1200)
	tt2.Frame()
	if !tt2.HasText("基于缓存事实") {
		t.Fatalf("the cached rerun is not marked: %v", tt2.Texts())
	}

	// A profile runs more than one pack.
	a2.scriptChoose(tb2, opsSceneKindProfile, "dengbao-l3")
	a2.scriptRunChecks(tb2, false)
	if st2.findingsFor != "dengbao-l3" || len(st2.findings) == 0 {
		t.Fatalf("profile run = %q, %d findings", st2.findingsFor, len(st2.findings))
	}
	packOnly := st.counts
	if got := st2.counts; got.Pass+got.Fail+got.Warn+got.Skip <= packOnly.Pass+packOnly.Fail+packOnly.Warn+packOnly.Skip {
		t.Fatalf("profile counts %v are not bigger than the single pack %v", *got, *packOnly)
	}

	// No snapshot and no cache: an instruction, not a silent no-op.
	empty := t.TempDir()
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	tb3 := opsTab()
	a3 := opsApp(tb3)
	stubScript(tb3, nil)
	a3.showScript(tb3)
	a3.scriptChoose(tb3, opsSceneKindPack, "ssh-baseline")
	a3.scriptRunChecks(tb3, false)
	st3 := tb3.scriptPane.state()
	if !strings.Contains(st3.err, "事实缓存") {
		t.Fatalf("err = %q, want a hint about the missing cache", st3.err)
	}
}

// The findings list: fail → warn → skip → pass order, passes folded by
// default, the result filters, and 一键整改 only where a fix exists. Choosing
// the fix lands on the runbook preview or the safe form.
func TestScriptFindingsSortFilterFoldAndRemediate(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()

	// ① passes are folded by default; 折叠通过的 brings them back.
	if opsExactLabel(tt, "PASS") {
		t.Fatalf("passing checks are not folded by default")
	}
	if err := tt.Click("折叠通过的"); err != nil {
		t.Fatalf("click 折叠通过的: %v", err)
	}
	tt.Frame()
	iFail, iWarn := opsLabelIndex(tt, "FAIL"), opsLabelIndex(tt, "WARN")
	iSkip, iPass := opsLabelIndex(tt, "SKIP"), opsLabelIndex(tt, "PASS")
	if !(iFail < iWarn && iWarn < iSkip && iSkip < iPass) {
		t.Fatalf("findings are not sorted fail→warn→skip→pass: FAIL@%d WARN@%d SKIP@%d PASS@%d",
			iFail, iWarn, iSkip, iPass)
	}
	// ② filters.
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
	}
	click("只看失败")
	if !opsExactLabel(tt, "FAIL") || opsExactLabel(tt, "WARN") || opsExactLabel(tt, "SKIP") {
		t.Fatalf("只看失败 left other results: %v", tt.Texts())
	}
	click("只看警告")
	if opsExactLabel(tt, "FAIL") || !opsExactLabel(tt, "WARN") || opsExactLabel(tt, "SKIP") {
		t.Fatalf("只看警告 left other results: %v", tt.Texts())
	}
	click("只看跳过")
	if opsExactLabel(tt, "FAIL") || opsExactLabel(tt, "WARN") || !opsExactLabel(tt, "SKIP") {
		t.Fatalf("只看跳过 left other results: %v", tt.Texts())
	}
	click("全部")
	if !opsExactLabel(tt, "FAIL") || !opsExactLabel(tt, "WARN") || !opsExactLabel(tt, "SKIP") {
		t.Fatalf("全部 did not bring every result back: %v", tt.Texts())
	}

	// ③ 一键整改 exists only for the findings with a fix.
	click("折叠通过的")
	if _, ok := tt.Find("一键整改：禁止 root 直接登录 → OpenSSH 加固（单机）"); !ok {
		t.Fatalf("the root-login finding has no 一键整改 link: %v", tt.Texts())
	}
	if _, ok := tt.Find("一键整改：没有待生效的重启"); ok {
		t.Fatalf("a finding with no fix got a 一键整改 link: %v", tt.Texts())
	}
	findingRow := mustFind(t, tt, "ssh.no-root-login")
	if err := tt.Click("一键整改：禁止 root 直接登录 → OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("click 一键整改: %v", err)
	}
	tt.Frame()
	// #507 P1-2⑥: the remedy opens under the finding row it belongs to. The
	// pane stays on the assessment script it was showing, the runbook is
	// loaded for its preview only, and the preview is drawn where the click was.
	if st.kind != opsSceneKindPack {
		t.Fatalf("一键整改 moved the pane to kind=%q, want the pack still assessed", st.kind)
	}
	if st.fixFor != "ssh.no-root-login" || st.fixKind != opsSceneKindRunbook {
		t.Fatalf("fix = %q/%q, want the root-login runbook under its row", st.fixFor, st.fixKind)
	}
	if st.rbSel != "ssh-hardening" || st.rb == nil {
		t.Fatalf("一键整改 picked rbSel=%q (loaded %v), want the ssh-hardening runbook",
			st.rbSel, st.rb != nil)
	}
	if st.rbPanel != nil {
		t.Fatal("一键整改 ran the runbook instead of stopping at the preview")
	}
	// The preview sits under the finding's own row, not at the top of the
	// scroll: 试运行（dry-run） is the runbook flow's first button.
	preview := mustFind(t, tt, "试运行（dry-run）")
	if preview.Y <= findingRow.Y {
		t.Fatalf("the remedy (y=%.0f) is not under its finding row (y=%.0f)", preview.Y, findingRow.Y)
	}
	if head := mustFind(t, tt, "运行脚本"); preview.Y <= head.Y {
		t.Fatalf("the remedy (y=%.0f) is still drawn above the checks card (y=%.0f)", preview.Y, head.Y)
	}
	// A second click folds the panel again; the runbook selection goes with it.
	if err := tt.Click("一键整改：禁止 root 直接登录 → OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("click 一键整改 again: %v", err)
	}
	tt.Frame()
	if st.fixFor != "" || tt.HasText("试运行（dry-run）") {
		t.Fatalf("a second 一键整改 press did not fold the remedy: %q %v", st.fixFor, tt.Texts())
	}
	// A finding that maps to a safe action selects that action instead — and
	// opens its form in the same panel.
	a.scriptRemediate(tb, checks.Finding{ID: "ssh.config-perms", Title: "sshd_config 权限为 600", Result: checks.Fail})
	tt.Frame()
	if st.fixKind != "safe" || st.safeSel != "ssh_safe_chmod" {
		t.Fatalf("一键整改 of a safe-mapped finding: fixKind=%q safeSel=%q", st.fixKind, st.safeSel)
	}
	if st.kind != opsSceneKindPack {
		t.Fatalf("the safe remedy moved the pane to kind=%q", st.kind)
	}
	if !tt.HasText("计划（Plan）") {
		t.Fatalf("the safe remedy's form is not on screen: %v", tt.Texts())
	}
}

// ── the safe action flow ───────────────────────────────────────────────────

// The safe flow: pick a wrapper, its schema becomes the form, Plan builds the
// plan and runs only the read-only guard, 确认 sends the real script with
// RequireApproval and the approval verdict is shown.
func TestScriptSafePlanThenConfirm(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
	})
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	if st.safeSel != "ssh_safe_write" || len(st.fields) == 0 {
		t.Fatalf("fields = %+v", st.fields)
	}
	for _, f := range st.fields {
		if f.name == "host" || f.name == "confirm" || f.name == "dry_run" {
			t.Fatalf("the form offers %q, which the pane owns", f.name)
		}
	}
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome\n")

	// Missing a required argument: the builder refuses before anything is sent.
	opsSetField(st, "path", "")
	a.scriptSafePlan(tb)
	if len(*seen) != 0 {
		t.Fatalf("an incomplete form still reached the host: %+v", *seen)
	}
	if st.err == "" || st.plan != nil {
		t.Fatalf("err = %q plan = %v", st.err, st.plan != nil)
	}
	opsSetField(st, "path", "/etc/motd")

	// Fill the form and plan: one read-only guard request, no approval.
	a.scriptSafePlan(tb)
	if st.err != "" {
		t.Fatalf("plan err = %q", st.err)
	}
	if st.plan == nil || len(st.plan.Plan) == 0 || st.plan.Real == "" {
		t.Fatal("the plan has nothing to show")
	}
	if len(*seen) != 1 {
		t.Fatalf("plan sent %d requests, want 1 (the guard)", len(*seen))
	}
	guard := (*seen)[0]
	if guard.RequireApproval {
		t.Fatal("the read-only guard must not ask for approval")
	}
	if guard.Tool != "ssh_safe_write" || guard.Source != proto.SourceGUI || guard.Host != "prod" {
		t.Fatalf("guard request = %+v", guard)
	}
	if !strings.HasPrefix(guard.Command[0], safeops.LinuxGuard) {
		t.Fatalf("the guard script lost its Linux prefix: %q", guard.Command[0])
	}
	if guard.Command[0] == opsRealScript(st.plan) {
		t.Fatal("the plan request carried the changing script")
	}

	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()
	for _, want := range []string{"计划（Plan）", "会改什么", "影响", "怎么回滚", "只读预检（guard）"} {
		if !tt.HasText(want) {
			t.Fatalf("plan view is missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("guard ok") {
		t.Fatal("the raw guard output should be folded under 原始输出")
	}
	if err := tt.Click("技术细节"); err != nil {
		t.Fatalf("open 技术细节: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"备份", "回滚"} {
		if !tt.HasText(want) {
			t.Fatalf("technical details are missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("原始输出"); err != nil {
		t.Fatalf("open 原始输出: %v", err)
	}
	tt.Frame()
	if !tt.HasText("guard ok") {
		t.Fatalf("the raw guard output is not shown: %v", tt.Texts())
	}

	// Nothing is sent until 确认, and 确认 carries RequireApproval.
	a.scriptSafeAskReal(tb)
	if len(*seen) != 1 {
		t.Fatal("arming the confirmation sent a request")
	}
	if !st.awaitConfirm {
		t.Fatal("awaitConfirm is not set")
	}
	tt.Frame()
	wantPrompt := "确认对 prod（10.0.0.5）执行「写入 /etc/motd」？"
	if !tt.HasText(wantPrompt) {
		t.Fatalf("confirm strip is missing %q: %v", wantPrompt, tt.Texts())
	}
	a.scriptSafeExecute(tb)
	if len(*seen) != 2 {
		t.Fatalf("execute sent %d requests, want 2", len(*seen))
	}
	real := (*seen)[1]
	if !real.RequireApproval {
		t.Fatal("the real run must carry RequireApproval")
	}
	if st.plan == nil || !strings.Contains(real.Command[0], st.plan.Real) {
		t.Fatalf("the real script is not the plan's: %q", real.Command[0])
	}
	if st.safeApproval != "approved" {
		t.Fatalf("approval = %q", st.safeApproval)
	}
	if st.awaitConfirm {
		t.Fatal("the confirmation strip must close after the run")
	}
	tt.Frame()
	for _, want := range []string{"执行结果", "审批", "approved", "wrote /etc/motd"} {
		if !tt.HasText(want) {
			t.Fatalf("result view is missing %q: %v", want, tt.Texts())
		}
	}
}

// Review B1: with a guard in flight a second selection is ignored, so the
// pane's selection cannot change under a job that started with the old one.
func TestScriptSelectSafeIgnoresAClickWhileBusy(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, nil)
	a.scriptSelectSafe(tb, "ssh_safe_write")
	st.busy = true
	a.scriptSelectSafe(tb, "ssh_safe_rm")
	if st.safeSel != "ssh_safe_write" {
		t.Fatalf("safeSel changed while busy: %q", st.safeSel)
	}
}

// Review S1: a plan belongs to the arguments it was built from. Editing the
// form drops the stale plan (the view forbids showing one) and 确认 refuses to
// run with other arguments than the plan's.
func TestScriptSafePlanIsDroppedWhenTheFormChanges(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
	})
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	if st.plan == nil || st.planArgs == "" {
		t.Fatal("the plan was not built")
	}
	// Editing the form invalidates the plan on the next view.
	opsSetField(st, "content", "changed")
	a.scriptSafeDropStalePlan(tb)
	if st.plan != nil || st.planArgs != "" || st.awaitConfirm {
		t.Fatalf("editing the form left a stale plan: plan=%v args=%q confirm=%v", st.plan != nil, st.planArgs, st.awaitConfirm)
	}
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	if tt.HasText("准备执行") {
		t.Fatalf("准备执行 is offered without a plan for these arguments: %v", tt.Texts())
	}
	// Even if a plan is re-armed with other arguments, 确认 refuses to send.
	a.scriptSafePlan(tb)
	*seen = nil
	opsSetField(st, "content", "again")
	a.scriptSafeAskReal(tb)
	a.scriptSafeExecute(tb)
	if len(*seen) != 0 {
		t.Fatalf("执行 sent %+v after the form changed", *seen)
	}
	if !strings.Contains(st.err, "参数已改") {
		t.Fatalf("err = %q, want the stale-argument refusal", st.err)
	}
}

// The plan arguments carry the JSON types the schema names and always set the
// plan-first intent (a plan is confirm=false, dry_run=true).
func TestOpsPlanArgsTypesAndIntent(t *testing.T) {
	fields := []opsField{
		{name: "path", kind: "string", value: "/etc/motd"},
		{name: "recursive", kind: "boolean", value: "true"},
		{name: "count", kind: "integer", value: "3"},
		{name: "paths", kind: "array", value: "/a,/b"},
		{name: "empty", kind: "string", value: ""},
	}
	raw, err := opsPlanArgs(fields, "prod", false, true)
	if err != nil {
		t.Fatalf("opsPlanArgs: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["host"] != "prod" {
		t.Fatalf("host = %v", got["host"])
	}
	if c, ok := got["confirm"].(bool); !ok || c {
		t.Fatalf("a plan must be confirm=false: %v", got["confirm"])
	}
	if d, ok := got["dry_run"].(bool); !ok || !d {
		t.Fatalf("a plan must be dry_run=true: %v", got["dry_run"])
	}
	if got["recursive"] != true || got["count"] != float64(3) {
		t.Fatalf("typed fields = %v %v", got["recursive"], got["count"])
	}
	paths, ok := got["paths"].([]any)
	if !ok || len(paths) != 2 || paths[0] != "/a" || paths[1] != "/b" {
		t.Fatalf("array field = %v", got["paths"])
	}
	if _, ok := got["empty"]; ok {
		t.Fatal("an empty field must be left out so the tool default applies")
	}

	// A bad value is refused in Chinese, naming the field.
	bad := []opsField{{name: "count", kind: "integer", value: "three"}}
	if _, err := opsPlanArgs(bad, "prod", false, true); err == nil || !strings.Contains(err.Error(), "整数") {
		t.Fatalf("bad integer: %v", err)
	}
	bad = []opsField{{name: "recursive", kind: "boolean", value: "maybe"}}
	if _, err := opsPlanArgs(bad, "prod", false, true); err == nil || !strings.Contains(err.Error(), "true") {
		t.Fatalf("bad boolean: %v", err)
	}
	bad = []opsField{{name: "paths", kind: "array", value: `["a"`}}
	if _, err := opsPlanArgs(bad, "prod", false, true); err == nil {
		t.Fatal("bad JSON array accepted")
	}
}

// The form fields come from the wrapper's JSON schema, in a stable order and
// without the three arguments the pane owns.
func TestOpsFieldsComeFromTheSchema(t *testing.T) {
	schema, err := safeops.Schema("ssh_safe_write")
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	all := opsFields(schema)
	if len(all) == 0 {
		t.Fatal("no fields read from the schema")
	}
	for i := 1; i < len(all); i++ {
		ri, rj := opsFieldRank(all[i-1].name), opsFieldRank(all[i].name)
		if ri > rj || (ri == rj && all[i-1].name > all[i].name) {
			t.Fatalf("fields are not in the stable order: %s before %s", all[i-1].name, all[i].name)
		}
	}
	for _, f := range opsEditableFields(schema) {
		if opsFieldRank(f.name) < 3 {
			t.Fatalf("editable fields include %q", f.name)
		}
	}
}

// The stage bar: ① 计划 → ② 只读预检 → ③ 确认 → ④ 执行 → ⑤ 复检, the current stage
// highlighted and the finished ones checked.
func TestScriptSafeStageBarAndPlanWording(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsResult{stdout: "guard ok\n"}
	})
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()
	if got := opsSafeStage(st); got != 0 {
		t.Fatalf("stage = %d before the plan, want 0", got)
	}
	if !opsExactLabel(tt, "① 计划") {
		t.Fatalf("the current stage is not shown: %v", tt.Texts())
	}
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	tt.Frame()
	if got := opsSafeStage(st); got != 2 {
		t.Fatalf("stage = %d after the guard, want 2 (确认)", got)
	}
	for _, want := range []string{"✓ ① 计划", "✓ ② 只读预检", "③ 确认", "④ 执行", "⑤ 复检"} {
		if !opsExactLabel(tt, want) {
			t.Errorf("the stage bar is missing %q: %v", want, tt.Texts())
		}
	}
	for _, want := range []string{
		"会改什么：安全写文件 · 写入 /etc/motd",
		"影响：不重启服务、不断开连接",
		"怎么回滚：备份在 ",
		"只读预检通过：没有阻塞项",
	} {
		if !tt.HasText(want) {
			t.Errorf("the plan/pre-check is missing %q: %v", want, tt.Texts())
		}
	}
	a.scriptSafeAskReal(tb)
	tt.Frame()
	if !opsExactLabel(tt, "✓ ① 计划") || !opsExactLabel(tt, "⑤ 复检") {
		t.Fatalf("arming the run moved the stage bar unexpectedly: %v", tt.Texts())
	}
	a.scriptSafeExecute(tb)
	tt.Frame()
	if got := opsSafeStage(st); got != 4 {
		t.Fatalf("stage = %d after the run, want 4 (复检)", got)
	}
	for _, want := range []string{"✓ ① 计划", "✓ ② 只读预检", "✓ ③ 确认", "✓ ④ 执行", "⑤ 复检"} {
		if !opsExactLabel(tt, want) {
			t.Errorf("the finished stage bar is missing %q: %v", want, tt.Texts())
		}
	}
}

// A failing guard is reported first in the 只读预检 card, in Chinese.
func TestScriptPrecheckShowsTheGuardVerdictFirst(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, func(req proto.Request) opsResult {
		return opsResult{stdout: "not a linux host\n", exit: 1}
	})
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()
	if !tt.HasText("只读预检不通过：") {
		t.Fatalf("the guard verdict is not shown first: %v", tt.Texts())
	}
	if tt.HasText("只读预检通过：没有阻塞项") {
		t.Fatalf("a failed guard is reported as passed: %v", tt.Texts())
	}
	if err := tt.Click("原始输出"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("not a linux host") {
		t.Fatalf("the raw guard output is missing: %v", tt.Texts())
	}
}

// The confirm bar names the host (with its address) and the action, and its
// two buttons do exactly what they say: 取消 sends nothing, 确认执行 carries
// RequireApproval.
func TestScriptConfirmBarButtons(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsResult{stdout: "guard ok\n"}
	})
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	*seen = nil
	a.scriptSafeAskReal(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
		t.Fatalf("the confirm prompt is wrong: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if st.awaitConfirm || len(*seen) != 0 {
		t.Fatalf("取消 left confirm=%v and sent %d requests", st.awaitConfirm, len(*seen))
	}
	if tt.HasText("确认对 prod") {
		t.Fatalf("取消 left the confirm bar on screen: %v", tt.Texts())
	}
	a.scriptSafeAskReal(tb)
	tt.Frame()
	if err := tt.Click("确认执行"); err != nil {
		t.Fatalf("click 确认执行: %v", err)
	}
	tt.Frame()
	if len(*seen) != 1 || !(*seen)[0].RequireApproval {
		t.Fatalf("确认执行 sent %+v, want one RequireApproval run", *seen)
	}
	if st.safeApproval != "approved" {
		t.Fatalf("approval = %q", st.safeApproval)
	}
}

// The form speaks Chinese: labels, hints, required stars, and a Chinese error
// that says what is wrong and what to do.
func TestScriptSafeFormChineseLabelsAndErrors(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, nil)
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()
	for _, want := range []string{
		"安全写文件", "ssh_safe_write",
		"路径 *", "主机上的文件或目录路径",
		"内容", "写入文件的新内容",
	} {
		if !tt.HasText(want) {
			t.Errorf("the form is missing %q: %v", want, tt.Texts())
		}
	}
	a.scriptSafePlan(tb)
	tt.Frame()
	if len(*seen) != 0 {
		t.Fatalf("an incomplete form reached the host: %+v", *seen)
	}
	if !strings.Contains(st.err, "生成计划失败") || !strings.Contains(st.err, "标 * 的必填字段") {
		t.Fatalf("err = %q, want a Chinese hint about the required fields", st.err)
	}
	if !tt.HasText(st.err) {
		t.Fatalf("the Chinese form error is not shown: %v", tt.Texts())
	}
	if err := tt.Click("计划（Plan）"); err != nil {
		t.Fatalf("click 计划（Plan）: %v", err)
	}
	if len(*seen) != 0 {
		t.Fatalf("clicking 计划（Plan） with an incomplete form reached the host: %+v", *seen)
	}
}

// The result card folds long output under 展开全部 and 体检一次 reruns the pack
// and reports what changed.
func TestScriptSafeResultExpandAndRecheck(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	collects := 0
	seen := stubScript(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			collects++
			if collects == 1 {
				return opsResult{stdout: opsFactsGolden}
			}
			return opsResult{stdout: opsGoldenPassing()}
		}
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsResult{stdout: "guard ok\n"}
	})
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	if st.counts == nil || st.counts.Fail == 0 {
		t.Fatalf("checkup counts = %v", st.counts)
	}

	// A safe run with a long output, then 体检一次 marks what changed.
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	a.scriptSafeAskReal(tb)
	a.scriptSafeExecute(tb)
	if st.safeApproval != "approved" {
		t.Fatalf("approval = %q", st.safeApproval)
	}
	// Back to the pack and re-run: the root login now passes.
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptRecheck(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	if st.recheck == nil {
		t.Fatal("体检一次 did not run")
	}
	if len(st.recheck.Changed) == 0 {
		t.Fatalf("the re-check did not report a change: %+v", st.recheck)
	}
	joined := strings.Join(tt.Texts(), "|")
	if !strings.Contains(joined, "✓ ") || !strings.Contains(joined, "禁止 root 直接登录") {
		t.Fatalf("the changed findings are not shown: %v", tt.Texts())
	}
	if len(*seen) == 0 {
		t.Fatal("no requests recorded")
	}
}

// ── the runbook flow ───────────────────────────────────────────────────────

// A runbook script: pick it, preview its steps, dry-run (only the guards, no
// approval), then a real run whose changing step carries RequireApproval; the
// pane keeps the stage bar, the confirm strip, the rollback and the report.
func TestScriptRunbookDryRunThenReal(t *testing.T) {
	home := opsHome(t)
	dir := filepath.Join(home, ".hufu-ssh", "runbooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const body = `{"schema":1,"id":"ops-test","title":"Ops test","on_failure":"stop","steps":[
	  {"name":"collect facts","facts":["os"]},
	  {"name":"write motd","safe":"ssh_safe_write","args":{"path":"/etc/motd","content":"hi"}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "ops-test.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsFactsGolden}
		}
		return opsResult{stdout: "backup: /var/backups/hufu-ssh/motd.20260101-000000\n"}
	})
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindRunbook, "ops-test")
	if st.rb == nil || len(st.rb.Steps) != 2 {
		t.Fatalf("preview = %+v", st.rb)
	}
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	for _, want := range []string{"collect facts", "write motd", "试运行（dry-run）", "真实运行", "还没有处置流程运行记录", "① 预览"} {
		if !tt.HasText(want) {
			t.Fatalf("preview is missing %q: %v", want, tt.Texts())
		}
	}

	// Dry-run: one facts collect and one guard, no approval asked.
	a.scriptRunbookStart(tb, true)
	if st.rbRunning {
		t.Fatal("the run is still marked running")
	}
	if st.rbPanel == nil || len(st.rbPanel.report.Steps) != 2 {
		t.Fatalf("panel report = %+v", st.rbPanel)
	}
	if got := st.rbPanel.report.Result; got != runbook.ResultOK {
		t.Fatalf("dry-run result = %q (%s)", got, st.rbPanel.report.Error)
	}
	if st.rbPanel.report.Steps[1].State != runbook.StateDryRun {
		t.Fatalf("step 2 state = %q, want dry_run", st.rbPanel.report.Steps[1].State)
	}
	if len(*seen) != 2 {
		t.Fatalf("dry-run sent %d requests, want 2", len(*seen))
	}
	for i, req := range *seen {
		if req.RequireApproval {
			t.Fatalf("dry-run request %d asked for approval", i)
		}
		if req.Source != proto.SourceGUI || req.Host != "prod" {
			t.Fatalf("dry-run request %d = %+v", i, req)
		}
		if !strings.HasPrefix(req.SessionID, "run-ops-test-") {
			t.Fatalf("request %d session = %q, want the run id", i, req.SessionID)
		}
	}
	tt.Frame()
	for _, want := range []string{"结果: ok", "回滚: none", "1 · collect facts", "2 · write motd"} {
		if !tt.HasText(want) {
			t.Fatalf("report view is missing %q: %v", want, tt.Texts())
		}
	}

	// A real run needs the in-pane confirmation first, and its changing step
	// carries RequireApproval.
	*seen = nil
	a.scriptRunbookAskReal(tb)
	if len(*seen) != 0 || !st.rbConfirm {
		t.Fatalf("arming the confirmation sent %d requests, confirm = %v", len(*seen), st.rbConfirm)
	}
	tt.Frame()
	if !tt.HasText("确认真实运行：") {
		t.Fatalf("runbook confirm strip missing: %v", tt.Texts())
	}
	if err := tt.Click("确认执行"); err != nil {
		t.Fatalf("click 确认执行: %v", err)
	}
	if st.rbConfirm {
		t.Fatal("the confirmation strip must close after the run")
	}
	if got := st.rbPanel.report.Result; got != runbook.ResultOK {
		t.Fatalf("real run result = %q (%s)", got, st.rbPanel.report.Error)
	}
	if st.rbPanel.report.Steps[1].State != runbook.StateOK {
		t.Fatalf("step 2 state = %q, want ok", st.rbPanel.report.Steps[1].State)
	}
	if st.rbPanel.report.Steps[1].BackupPath != "/var/backups/hufu-ssh/motd.20260101-000000" {
		t.Fatalf("backup path = %q", st.rbPanel.report.Steps[1].BackupPath)
	}
	approved := 0
	for _, req := range *seen {
		if req.Tool == "ssh_safe_write" && req.RequireApproval {
			approved++
		}
	}
	if approved != 1 {
		t.Fatalf("real run sent %d approved writes, want 1 (%+v)", approved, *seen)
	}
	tt.Frame()
	if !opsExactLabel(tt, "⑤ 报告") {
		t.Fatalf("a finished real run should be at the 报告 stage: %v", tt.Texts())
	}
	// Cancelling the armed run sends nothing.
	*seen = nil
	a.scriptRunbookAskReal(tb)
	a.scriptRunbookCancel(tb)
	if st.rbConfirm || len(*seen) != 0 {
		t.Fatalf("cancel left confirm = %v and sent %d requests", st.rbConfirm, len(*seen))
	}
}

// The skeleton a run starts from: every step known, nothing decided yet, and
// the footer says the run is going instead of showing an empty result.
func TestScriptRunbookSkeletonAndLiveStates(t *testing.T) {
	rb := runbook.Runbook{ID: "rb-1", Title: "Rb one", Steps: []runbook.Step{
		{Name: "collect", Facts: []string{"os"}},
		{Safe: "ssh_safe_write"},
	}}
	rep := opsRunbookSkeleton(rb, "prod", true)
	if len(rep.Steps) != 2 || rep.Runbook != "rb-1" || !rep.DryRun {
		t.Fatalf("skeleton = %+v", rep)
	}
	if rep.Steps[1].Kind != runbook.KindSafe || rep.Steps[1].Safe != "ssh_safe_write" {
		t.Fatalf("step 2 = %+v", rep.Steps[1])
	}
	p := newRunbookPanel()
	p.setReport(rep)
	if len(p.cards) != 2 {
		t.Fatalf("cards = %d, want one per step", len(p.cards))
	}
	p.setStepState(0, runbook.StateRunning)
	p.setStepState(0, runbook.StateOK)
	p.setStepState(1, runbook.StateRunning)
	if p.live[0] != runbook.StateOK || p.live[1] != runbook.StateRunning {
		t.Fatalf("live = %+v", p.live)
	}
	if footer := runbookFooter(rep); !strings.Contains(footer, "运行中") {
		t.Fatalf("footer = %q, want it to say the run is going", footer)
	}
	line := opsRunbookLine(0, rb.Steps[0])
	if !strings.HasPrefix(line, "1 · ") || !strings.Contains(line, "os") || !strings.Contains(line, "collect") {
		t.Fatalf("line = %q", line)
	}
}

// The picker shows each script's last run on this host (the persisted
// ops-status.json scenes map) right after a run.
func TestScriptLastRunPersistsInPicker(t *testing.T) {
	a, tb, _, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	// A fresh app reads the status file back.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	stubScript(tb2, opsAnswerFacts)
	a2.showScript(tb2)
	st2 := tb2.scriptPane.state()
	st2.pickOpen = true
	tt := ui.NewTester(scriptViewer(a2, tb2), 1200, 1600)
	tt.Frame()
	if !tt.HasText("上次运行：") || !tt.HasText("有风险") {
		t.Fatalf("the picker does not show the persisted last run: %v", tt.Texts())
	}
	run, ok := a2.opsStore().sceneRun("prod", "ssh-baseline")
	if !ok || run.Verdict != opsSceneVerdictFail {
		t.Fatalf("persisted scene run = %+v ok=%v", run, ok)
	}
}

// ── the result zone: comparison, trend, history, exports and facts ─────────

// The result zone is on the same screen as the findings: last vs now (新失败 /
// 已修复, another target not compared, an old snapshot without counts not
// compared), the trend mini bar with its history list and 上次体检 line,
// 导出报告… / 导出历史报告… under ~/.hufu-ssh/exports, and the 查看事实 block
// with 导出快照.
func TestScriptResultsCompareTrendHistoryExportsAndFacts(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	n := 0
	stubScript(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			n++
			if n == 1 {
				return opsResult{stdout: opsFactsGolden}
			}
			return opsResult{stdout: opsGoldenPassing()}
		}
		return opsResult{stdout: "ok\n"}
	})
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	if st.counts == nil || st.counts.Fail == 0 {
		t.Fatalf("first checkup counts = %v", st.counts)
	}
	// Second run against the fixed host: the root login is fixed, nothing new.
	a.scriptCheckup(tb)
	if st.counts == nil || st.counts.Fail != 2 {
		t.Fatalf("second checkup counts = %v, want 2 failures (root login fixed)", st.counts)
	}
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 2000)
	tt.Frame()
	for _, want := range []string{"上次 vs 本次", "新失败 0", "已修复 1", "禁止 root 直接登录"} {
		if !tt.HasText(want) {
			t.Fatalf("the comparison is missing %q: %v", want, tt.Texts())
		}
	}
	// The trend card: two points, the 上次体检 line, history list closed first.
	if !tt.HasText("体检趋势") || !tt.HasText("上次体检：") {
		t.Fatalf("the trend card is missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("趋势点:2"); !ok {
		t.Fatalf("the trend bar has no second point: %v", tt.Texts())
	}
	history := a.opsStore().history("prod")
	if len(history) != 2 {
		t.Fatalf("history has %d entries, want 2: %+v", len(history), history)
	}
	// Clicking the bar opens the history list; clicking again closes it.
	if err := tt.Click("体检趋势：点开历史列表"); err != nil {
		t.Fatalf("open the history list: %v", err)
	}
	tt.Frame()
	rows := 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "通过 ") && strings.Contains(txt, " / 失败 ") {
			rows++
		}
	}
	if rows < 2 {
		t.Fatalf("the history list shows %d rows, want 2: %v", rows, tt.Texts())
	}
	if err := tt.Click("体检趋势：收起历史列表"); err != nil {
		t.Fatalf("close the history list: %v", err)
	}
	tt.Frame()
	// 导出历史报告… writes Markdown under ~/.hufu-ssh/exports and says where.
	if err := tt.Click("导出历史报告…"); err != nil {
		t.Fatalf("click 导出历史报告…: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出历史报告：") {
		t.Fatalf("the history export result is not shown: %v", tt.Texts())
	}
	histPath := strings.TrimPrefix(st.exportMsg, "已导出历史报告：")
	if !strings.HasSuffix(histPath, ".md") {
		t.Fatalf("history export path = %q", histPath)
	}
	hb, err := os.ReadFile(histPath)
	if err != nil {
		t.Fatalf("history report %q: %v", histPath, err)
	}
	for _, want := range []string{"# 体检历史报告 — prod", "保留条数：2 次", "ssh-baseline"} {
		if !strings.Contains(string(hb), want) {
			t.Errorf("the history report is missing %q:\n%s", want, hb)
		}
	}
	// 导出报告… writes the checkup report with the conclusion and findings.
	if err := tt.Click("导出报告…"); err != nil {
		t.Fatalf("click 导出报告…: %v", err)
	}
	tt.Frame()
	reportPath := strings.TrimPrefix(st.exportMsg, "已导出报告：")
	rb, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("report %q: %v", reportPath, err)
	}
	for _, want := range []string{"# 主机体检报告 — prod", "结论：", "计数：通过 ", "## 失败与警告", "ssh-baseline"} {
		if !strings.Contains(string(rb), want) {
			t.Errorf("the report is missing %q:\n%s", want, rb)
		}
	}
	// 查看事实 opens the facts block; 导出快照 writes the JSON.
	if _, ok := tt.Find("空口令账号 1 个"); ok {
		t.Fatalf("the facts block is open before 查看事实: %v", tt.Texts())
	}
	if err := tt.Click("查看事实"); err != nil {
		t.Fatalf("click 查看事实: %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		"采集于 ", "系统", "SSH", "账号", "网络与服务", "审计与时钟",
		"需要重启", "sshd 配置 通过", "空口令账号 1 个", "ubuntu 24.04", "OpenSSH_9.6p1", "NTP 已同步",
	} {
		if !tt.HasText(want) {
			t.Errorf("the facts block is missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("导出快照"); err != nil {
		t.Fatalf("click 导出快照: %v", err)
	}
	tt.Frame()
	snapPath := strings.TrimPrefix(st.exportMsg, "已导出快照：")
	sb, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("snapshot %q: %v", snapPath, err)
	}
	var snap facts.Facts
	if err := json.Unmarshal(sb, &snap); err != nil {
		t.Fatalf("snapshot is not facts JSON: %v", err)
	}
	if snap.Host != "prod" || snap.OS.ID != "ubuntu" {
		t.Fatalf("snapshot = %+v", snap)
	}
	// 收起事实 folds it again.
	if err := tt.Click("收起事实"); err != nil {
		t.Fatalf("click 收起事实: %v", err)
	}
	tt.Frame()
	if tt.HasText("空口令账号 1 个") {
		t.Fatalf("收起事实 left the facts block open: %v", tt.Texts())
	}
}

// Changing the script (another pack or profile) compares with nothing: the
// earlier run of another target is reported, not compared.
func TestScriptCompareAnotherTargetNotCompared(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	a.scriptChoose(tb, opsSceneKindProfile, "dengbao-l3")
	a.scriptRunChecks(tb, true)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	if !tt.HasText("上次体检用的是另一个目标") {
		t.Fatalf("the other-target comparison is not reported: %v", tt.Texts())
	}
	if tt.HasText("已修复 1") || tt.HasText("新失败 1") {
		t.Fatalf("two different targets were compared: %v", tt.Texts())
	}
	if st.targetProfile != true {
		t.Fatalf("targetProfile = %v", st.targetProfile)
	}
}

// An old snapshot that recorded no counts is not compared either: the card
// says so instead of inventing differences.
func TestScriptCompareOldSnapshotUnknown(t *testing.T) {
	home := opsHome(t)
	opsWriteStatusFile(t, home, `{
  "version": 2,
  "hosts": {"prod": {"at": "2026-01-02T03:04:05Z", "target": "ssh-baseline"}}
}`)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	_ = seen
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	if !tt.HasText("上次体检的记录不完整") {
		t.Fatalf("an old snapshot without counts was compared: %v", tt.Texts())
	}
}

// ── layout: both window sizes ──────────────────────────────────────────────

// The 脚本 pane and the 脚本库 window at 1200×900 and 900×600: every control is
// drawn, stays inside the window and is not squeezed to nothing, the confirm
// strip stays pinned at the bottom, and no two cards of the library overlap.
func TestScriptLayoutFitsBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		// The library window: no card leaves the window sideways and no two
		// cards overlap; an expanded detail fits the width too.
		a, op := libraryApp(t)
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()
		var rects []ui.Rect
		var names []string
		for _, sc := range op.scripts {
			r, ok := tt.Find(sc.titleText())
			if !ok {
				t.Fatalf("%dx%d: the card %q is not in the tree", size.w, size.h, sc.id)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: the card %q leaves the window sideways: x=%.0f w=%.0f",
					size.w, size.h, sc.id, r.X, r.W)
			}
			for i, o := range rects {
				if opsRectsOverlap(r, o) {
					t.Errorf("%dx%d: the cards %q and %q overlap: %+v %+v",
						size.w, size.h, names[i], sc.id, o, r)
				}
			}
			rects = append(rects, r)
			names = append(names, sc.id)
		}
		for _, label := range []string{"全部", "合规", "搜索脚本", "新建自定义策略包", "导入 JSON"} {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: %q is not in the tree", size.w, size.h, label)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: %q leaves the window sideways: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}
		// The expanded definition fits the width.
		a.opsSceneToggle("ssh-baseline")
		tt.Frame()
		for _, label := range []string{"内置·只读", "检查项", "复制为自定义", "导出 JSON", "原始 JSON"} {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: the detail misses %q: %v", size.w, size.h, label, tt.Texts())
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: the detail %q leaves the window: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}

		// The 脚本 pane: the assessment result with its facts block open.
		sa, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
		sa.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
		sa.scriptCheckup(tb)
		st.showFacts = true
		pane := ui.NewTester(scriptViewer(sa, tb), size.w, size.h)
		pane.Frame()
		for _, label := range []string{
			"脚本：OpenSSH 与基础主机基线", "直接做", "运行脚本", "用上次采集离线复算",
			"折叠通过的", "收起事实", "导出报告…", "体检趋势", "上次 vs 本次",
		} {
			r := opsEnsureVisible(t, pane, label, size.w, size.h)
			if r.W < 10 || r.H < 8 {
				t.Errorf("%dx%d: %q is squeezed to %.0fx%.0f", size.w, size.h, label, r.W, r.H)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: %q leaves the window sideways: (%.0f,%.0f) %.0fx%.0f",
					size.w, size.h, label, r.X, r.Y, r.W, r.H)
			}
		}
		// The picker and 直接做 panels fit too.
		st.pickOpen = true
		pane.Frame()
		for _, label := range []string{"选择脚本", "搜索脚本", "OpenSSH 加固（单机）"} {
			r, ok := pane.Find(label)
			if !ok {
				t.Fatalf("%dx%d: the picker misses %q: %v", size.w, size.h, label, pane.Texts())
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: picker %q leaves the window: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}
		st.pickOpen = false
		st.directOpen = true
		pane.Frame()
		for _, label := range []string{"直接做", "检查包 / 配置档", "安全动作", "安全写文件"} {
			r, ok := pane.Find(label)
			if !ok {
				t.Fatalf("%dx%d: 直接做 misses %q: %v", size.w, size.h, label, pane.Texts())
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: 直接做 %q leaves the window: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}
		st.directOpen = false
	}
}

// The confirm strip is pinned at the bottom of the 脚本 pane: it neither
// scrolls away with the page nor swallows the page, at both sizes.
func TestScriptConfirmBarStaysAtTheBottom(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, tb, st, _ := scriptTestApp(t, func(req proto.Request) opsResult {
			return opsResult{stdout: "guard ok\n"}
		})
		a.scriptChoose(tb, "safe", "ssh_safe_write")
		opsSetField(st, "path", "/etc/motd")
		opsSetField(st, "content", "welcome")
		a.scriptSafePlan(tb)
		a.scriptSafeAskReal(tb)
		tt := ui.NewTester(scriptViewer(a, tb), size.w, size.h)
		tt.Frame()
		before, ok := tt.Find("确认执行")
		if !ok {
			t.Fatalf("%dx%d: the confirm bar is missing: %v", size.w, size.h, tt.Texts())
		}
		if bottom := before.Y + before.H; bottom > float32(size.h)-2 || bottom < float32(size.h)-40 {
			t.Fatalf("%dx%d: 确认执行 is at y=%.0f..%.0f, not pinned at the bottom of the pane",
				size.w, size.h, before.Y, bottom)
		}
		tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, 400)
		tt.Frame()
		after, ok := tt.Find("确认执行")
		if !ok {
			t.Fatalf("%dx%d: scrolling hid the confirm bar", size.w, size.h)
		}
		if after.Y != before.Y || after.X != before.X {
			t.Fatalf("%dx%d: the confirm bar scrolled with the page: (%.0f,%.0f) → (%.0f,%.0f)",
				size.w, size.h, before.X, before.Y, after.X, after.Y)
		}
		if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
			t.Fatalf("%dx%d: the confirm prompt is gone: %v", size.w, size.h, tt.Texts())
		}
	}
}

// The confirm bar sits after the scrolling page in the tree and is not inside
// the scroll: scrolling moves the page, never the strip.
func TestScriptConfirmBarIsOutsideTheScroll(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, nil)
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	a.scriptSafeAskReal(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 900, 600)
	tt.Frame()
	page, ok := tt.Find("路径 *")
	if !ok {
		t.Fatalf("the safe form is missing: %v", tt.Texts())
	}
	prompt, ok := tt.Find("取消")
	if !ok {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	tt.Scroll(450, 300, 0, 600)
	tt.Frame()
	page2, ok := tt.Find("路径 *")
	if !ok {
		t.Fatalf("the form disappeared after scrolling: %v", tt.Texts())
	}
	prompt2, _ := tt.Find("取消")
	if page2.Y == page.Y && !strings.Contains(strings.Join(tt.Texts(), "|"), "确认对") {
		t.Fatalf("nothing scrolled: the page content did not move")
	}
	if prompt2.Y != prompt.Y {
		t.Fatalf("the confirm strip moved with the scroll: y %.0f → %.0f", prompt.Y, prompt2.Y)
	}
}

// #507 P1-2⑤: the selector and 直接做 live at the top of the scrolled content
// and the panels they open are drawn right under them, so what a button opens
// appears at the button — not pinned to the top of a scroll the human may have
// scrolled away from.
func TestScriptSelectorPanelsOpenUnderTheirButtons(t *testing.T) {
	a, tb, _, _ := scriptTestApp(t, opsAnswerFacts)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()

	btn := mustFind(t, tt, "脚本：选择脚本")
	direct := mustFind(t, tt, "直接做")
	if _, ok := tt.Find("选择脚本"); ok {
		t.Fatalf("the picker is on screen before its button was pressed: %v", tt.Texts())
	}

	if err := tt.Click("脚本：选择脚本"); err != nil {
		t.Fatalf("open the picker: %v", err)
	}
	tt.Frame()
	title := mustFind(t, tt, "选择脚本")
	if title.Y <= btn.Y {
		t.Errorf("the picker (y=%.0f) is not under the selector button (y=%.0f)", title.Y, btn.Y)
	}
	empty := mustFind(t, tt, "选一个脚本，或按「直接做」挑一个")
	if title.Y >= empty.Y {
		t.Errorf("the picker (y=%.0f) is drawn below the flow area (y=%.0f)", title.Y, empty.Y)
	}

	// 直接做 opens its own panel under its own button.
	if err := tt.Click("直接做"); err != nil {
		t.Fatalf("open 直接做: %v", err)
	}
	tt.Frame()
	note := mustFind(t, tt, "直接挑一个检查包 / 配置档，或一个安全动作执行。")
	if note.Y <= direct.Y {
		t.Errorf("the 直接做 panel (y=%.0f) is not under its button (y=%.0f)", note.Y, direct.Y)
	}
	if _, ok := tt.Find("选择脚本"); ok {
		t.Fatalf("opening 直接做 left the picker open: %v", tt.Texts())
	}
}

// #508 P1-3⑨: 查看事实 opens the host's facts right under the toggle that
// opened them — not appended after the trend card at the far end of the page.
func TestScriptFactsOpenUnderTheirToggle(t *testing.T) {
	a, tb, _, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()

	if _, ok := tt.Find("重启需求"); ok {
		t.Fatalf("the facts are on screen before 查看事实 was pressed: %v", tt.Texts())
	}
	toggle := mustFind(t, tt, "查看事实")
	if err := tt.Click("查看事实"); err != nil {
		t.Fatalf("click 查看事实: %v", err)
	}
	tt.Frame()
	row := mustFind(t, tt, "重启需求")
	trend := mustFind(t, tt, "体检趋势")
	if row.Y <= toggle.Y {
		t.Errorf("the facts block (y=%.0f) is not under its toggle (y=%.0f)", row.Y, toggle.Y)
	}
	if row.Y >= trend.Y {
		t.Errorf("the facts block (y=%.0f) is still below the trend card (y=%.0f)", row.Y, trend.Y)
	}

	// 收起事实 folds the block again.
	if err := tt.Click("收起事实"); err != nil {
		t.Fatalf("click 收起事实: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("重启需求"); ok {
		t.Fatalf("收起事实 left the facts on screen: %v", tt.Texts())
	}
}

// #509 P2-5: the pane's error is stated where the button that raised it is —
// under 运行脚本 for an assessment, under the safe form's buttons for a plan,
// under the runbook's 试运行 — and no longer in a fixed line at the top.
func TestScriptErrorIsStatedAtTheAction(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	st.target = ""
	a.scriptRunChecks(tb, false)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()

	const noScript = "先选择一个脚本（策略包或配置档）"
	if !tt.HasText(noScript) {
		t.Fatalf("the error is not on screen: %v", tt.Texts())
	}
	run := mustFind(t, tt, "运行脚本")
	line := mustFind(t, tt, noScript)
	if line.Y <= run.Y {
		t.Errorf("the error (y=%.0f) is not under the 运行脚本 button (y=%.0f)", line.Y, run.Y)
	}
	if pick := mustFind(t, tt, "直接做"); line.Y <= pick.Y {
		t.Errorf("the error (y=%.0f) is still drawn above the selection row (y=%.0f)", line.Y, pick.Y)
	}

	// The safe form states its own error under its buttons, and the runbook
	// preview states its own under 试运行.
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	st.safeSel = ""
	a.scriptSafePlan(tb)
	tt.Frame()
	const noAction = "先选择一个安全动作"
	if !tt.HasText(noAction) {
		t.Fatalf("the safe flow's error is not on screen: %v", tt.Texts())
	}
	tip := mustFind(t, tt, noAction)
	stage := mustFind(t, tt, "① 计划")
	if tip.Y <= stage.Y {
		t.Errorf("the safe error (y=%.0f) is not under the stage bar (y=%.0f)", tip.Y, stage.Y)
	}

	a.scriptChoose(tb, opsSceneKindRunbook, "ssh-hardening")
	st.rb = nil
	a.scriptRunbookStart(tb, true)
	tt.Frame()
	const noRunbook = "先选择一个处置流程（Runbook）"
	if !tt.HasText(noRunbook) {
		t.Fatalf("the runbook flow's error is not on screen: %v", tt.Texts())
	}
	rbErr := mustFind(t, tt, noRunbook)
	rbar := mustFind(t, tt, "① 预览")
	if rbErr.Y <= rbar.Y {
		t.Errorf("the runbook error (y=%.0f) is not under the stage bar (y=%.0f)", rbErr.Y, rbar.Y)
	}
}
