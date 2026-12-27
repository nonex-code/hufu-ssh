package gui

import (
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// opsBenchApp opens the workbench on prod with a canned host answer.
func opsBenchApp(t *testing.T, answer func(proto.Request) opsResult) (*App, *[]proto.Request) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, answer)
	a.openOps()
	return a, seen
}

// opsGoldenPassing is the golden host after the root login is closed, so a
// re-check shows one finding change.
func opsGoldenPassing() string {
	return strings.Replace(opsFactsGolden, "permitrootlogin yes", "permitrootlogin no", 1)
}

// opsTextish reports whether any drawn text contains s.
func opsTextish(tt *ui.Tester, s string) bool { return tt.HasText(s) }

// opsLabelIndex is where a label with exactly this text sits in the frame, or
// len(Texts) when it is absent.
func opsLabelIndex(tt *ui.Tester, want string) int {
	for i, txt := range tt.Texts() {
		if txt == want {
			return i
		}
	}
	return len(tt.Texts())
}

// opsPixel is the colour painted at the centre of one label's box.
func opsPixel(t *testing.T, tt *ui.Tester, label string) color.RGBA {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %q in the window: %v", label, tt.Texts())
	}
	img := tt.Image()
	x, y := int(r.X+r.W/2), int(r.Y+r.H/2)
	return img.RGBAAt(x, y)
}

func opsIsRed(c color.RGBA) bool {
	return int(c.R) > int(c.G)+50 && int(c.R) > int(c.B)+50
}

func opsIsAmber(c color.RGBA) bool {
	return int(c.R) > int(c.B)+60 && int(c.G) > int(c.B)+30 && int(c.R) > int(c.G)
}

// ── A: header, 体检, exports ───────────────────────────────────────────────

// #41 A: the header's 体检 is one click from host to conclusion: it collects
// the facts and runs the default pack, picks that pack when none was picked,
// and remembers the conclusion for the host.
func TestOpsCheckupIsOneClickAndRemembersTheConclusion(t *testing.T) {
	a, seen := opsBenchApp(t, opsAnswerFacts)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	if a.ops.tab != opsTabOverview {
		t.Fatalf("the window opened on %q, want 概览", a.ops.tab)
	}
	if a.ops.target != "" {
		t.Fatalf("no pack should be picked before the first check: %q", a.ops.target)
	}
	if !tt.HasText("还没体检过") {
		t.Fatalf("the header does not say 还没体检过: %v", tt.Texts())
	}
	if err := tt.Click("体检"); err != nil {
		t.Fatalf("click 体检: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("体检 sent %d requests, want 1 (the facts collection)", len(*seen))
	}
	req := (*seen)[0]
	if req.Tool != "ops_facts" || req.RequireApproval || req.Host != "prod" || req.Source != proto.SourceGUI {
		t.Fatalf("体检 request = %+v", req)
	}
	op := a.ops
	if op.target != "ssh-baseline" || op.findingsFor != "ssh-baseline" {
		t.Fatalf("体检 did not pick and run the default pack: target=%q for=%q", op.target, op.findingsFor)
	}
	if op.counts == nil || op.counts.Fail == 0 {
		t.Fatalf("体检 left counts = %v", op.counts)
	}
	// The header now carries the one-line conclusion.
	tt.Frame()
	if !tt.HasText("有风险 · 失败 ") || !tt.HasText("体检") {
		t.Fatalf("the header conclusion is missing: %v", tt.Texts())
	}

	// G: the conclusion and its time are persisted under ~/.hufu-ssh.
	p, err := opsStatusPath()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p, filepath.Join(os.Getenv("HOME"), ".hufu-ssh")) && !strings.Contains(p, ".hufu-ssh") {
		t.Fatalf("status file %q is not under the app dir", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("status file was not written: %v", err)
	}
	var f opsStatusFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	st, ok := f.Hosts["prod"]
	if !ok || st.Counts.Fail == 0 || st.At.IsZero() || st.Target != "ssh-baseline" {
		t.Fatalf("persisted status = %+v", st)
	}
	if len(st.Worst) == 0 {
		t.Fatalf("the persisted status keeps no failed finding: %+v", st)
	}

	// The read-only collect button stays read-only: one exec, no approval.
	*seen = nil
	tt.Frame()
	if err := tt.Click("只读采集事实"); err != nil {
		t.Fatalf("click 只读采集事实: %v", err)
	}
	if len(*seen) != 1 || (*seen)[0].RequireApproval || (*seen)[0].Tool != "ops_facts" {
		t.Fatalf("只读采集事实 sent %+v", *seen)
	}
}

// The host drop-down shows every host with a status dot: red with failures,
// yellow with warnings only, green clean, grey when never checked; picking
// another host switches the window to it.
func TestOpsHostDropdownDotsAndSwitching(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	now := time.Now()
	a.ops.ensureStatuses()
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 6, Fail: 2}, nil, now.Add(-10*time.Minute))

	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	// The current host's dot is red (failures).
	if c := opsPixel(t, tt, "状态点:prod"); !opsIsRed(c) {
		t.Fatalf("prod's status dot is %v, want red", c)
	}
	// Open the drop-down: staging was never checked, so its dot is grey.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("open the host drop-down: %v", err)
	}
	tt.Frame()
	if !tt.HasText("staging") {
		t.Fatalf("the drop-down does not list staging: %v", tt.Texts())
	}
	if c := opsPixel(t, tt, "状态点:staging"); opsIsRed(c) || opsIsAmber(c) {
		t.Fatalf("staging was never checked, its dot is %v, want grey", c)
	}
	if err := tt.Click("staging"); err != nil {
		t.Fatalf("pick staging: %v", err)
	}
	tt.Frame()
	if a.ops.host != "staging" {
		t.Fatalf("host = %q after picking staging", a.ops.host)
	}
	if !tt.HasText("还没体检过") {
		t.Fatalf("staging has no conclusion, the header should say 还没体检过: %v", tt.Texts())
	}

	// Warning-only is yellow; clean is green.
	a.ops.recordConclusion("staging", "ssh-baseline", false, checks.Counts{Pass: 8, Warn: 2}, nil, now)
	tt.Frame()
	if c := opsPixel(t, tt, "状态点:staging"); !opsIsAmber(c) {
		t.Fatalf("warn-only status dot is %v, want amber", c)
	}
	a.ops.recordConclusion("staging", "ssh-baseline", false, checks.Counts{Pass: 10}, nil, now)
	tt.Frame()
	if c := opsPixel(t, tt, "状态点:staging"); opsIsRed(c) || opsIsAmber(c) {
		t.Fatalf("clean status dot is %v, want green", c)
	}
}

// #41 A1: 导出报告… writes a Markdown report of the current conclusion — host,
// time, counts, failed/warned findings with their evidence and the actions
// taken — and the page shows where it went.
func TestOpsExportReportWritesMarkdownAndShowsThePath(t *testing.T) {
	a, seen := opsBenchApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsAnswerFacts(req)
	})
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if err := tt.Click("体检"); err != nil {
		t.Fatal(err)
	}
	// One changing action so the report has the 做过的动作 section.
	a.opsSelectSafe("ssh_safe_write")
	opsSetField(a, "path", "/etc/motd")
	opsSetField(a, "content", "welcome")
	a.opsSafePlan()
	a.opsSafeAskReal()
	a.opsSafeExecute()
	if len(*seen) < 2 {
		t.Fatalf("the safe run sent %d requests", len(*seen))
	}
	if a.ops.err != "" {
		t.Fatalf("err = %q", a.ops.err)
	}

	tt.Frame()
	if err := tt.Click("导出报告…"); err != nil {
		t.Fatalf("click 导出报告…: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出报告：") {
		t.Fatalf("the export result is not shown on the page: %v", tt.Texts())
	}
	path := strings.TrimPrefix(a.ops.exportMsg, "已导出报告：")
	if !strings.HasSuffix(path, ".md") {
		t.Fatalf("export path = %q, want a .md file", path)
	}
	if !tt.HasText(path) {
		t.Fatalf("the page does not show the exported path %q: %v", path, tt.Texts())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("report file %q: %v", path, err)
	}
	md := string(b)
	for _, want := range []string{
		"# 主机体检报告 — prod",
		"主机：prod（10.0.0.5）",
		"结论：有风险",
		"计数：通过 ",
		"## 失败与警告",
		"禁止 root 直接登录",
		"ssh.no-root-login",
		"## 做过的动作",
		"写入 /etc/motd",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("the exported report is missing %q:\n%s", want, md)
		}
	}
}

// The facts snapshot export writes JSON and says where it went.
func TestOpsExportFactsWritesASnapshot(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if err := tt.Click("只读采集事实"); err != nil {
		t.Fatal(err)
	}
	a.ops.tab = opsTabFacts
	tt.Frame()
	if err := tt.Click("导出快照"); err != nil {
		t.Fatalf("click 导出快照: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出快照：") {
		t.Fatalf("the snapshot export result is not shown: %v", tt.Texts())
	}
	path := strings.TrimPrefix(a.ops.exportMsg, "已导出快照：")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("snapshot file %q: %v", path, err)
	}
	var snap facts.Facts
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatalf("snapshot is not facts JSON: %v", err)
	}
	if snap.Host != "prod" || snap.OS.ID != "ubuntu" {
		t.Fatalf("snapshot = %+v", snap)
	}
}

// ── B: overview ────────────────────────────────────────────────────────────

// The banner's one-word verdict follows the counts: 有风险 / 需注意 / 正常, and
// 还没体检过 when there is no conclusion at all.
func TestOpsOverviewVerdictWords(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	cases := []struct {
		name   string
		counts *checks.Counts
		want   string
	}{
		{"none", nil, "还没体检过"},
		{"fail", &checks.Counts{Pass: 3, Fail: 1}, "有风险"},
		{"warn", &checks.Counts{Pass: 3, Warn: 2}, "需注意"},
		{"clean", &checks.Counts{Pass: 5}, "正常"},
	}
	for _, c := range cases {
		a.ops.counts = c.counts
		a.ops.findings = nil
		a.ops.findingsAt = time.Now()
		tt.Frame()
		if !tt.HasText(c.want) {
			t.Errorf("%s: overview does not show %q: %v", c.name, c.want, tt.Texts())
		}
	}
	if got := opsVerdictWord(checks.Counts{Fail: 1}); got != tr("有风险") {
		t.Errorf("opsVerdictWord(fail) = %q", got)
	}
	if got := opsVerdictWord(checks.Counts{Warn: 1}); got != tr("需注意") {
		t.Errorf("opsVerdictWord(warn) = %q", got)
	}
	if got := opsVerdictWord(checks.Counts{Pass: 2}); got != tr("正常") {
		t.Errorf("opsVerdictWord(clean) = %q", got)
	}
}

// The overview's top three list the most urgent findings in words, and 整改
// jumps to the 整改 page with the matching action or runbook selected.
func TestOpsOverviewTopThreeAndRemediate(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.opsCheckup()
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	// Worst first: the root login failure is the baseline's first failed check.
	for _, want := range []string{
		"最该处理的",
		"禁止 root 直接登录",
		"当前值 yes，要求为 no",
		"整改：禁止 root 直接登录",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the overview is missing %q: %v", want, tt.Texts())
		}
	}
	// The raw condition string stays on the checks page, not the overview.
	if tt.HasText(`sshd.effective.PermitRootLogin = "yes", want eq "no"`) {
		t.Fatalf("the overview shows the raw evidence: %v", tt.Texts())
	}
	// At most three rows are listed.
	worst := opsWorst(a.ops.findings, 3)
	if len(worst) == 0 || len(worst) > 3 {
		t.Fatalf("worst = %d rows", len(worst))
	}
	if worst[0].ID != "ssh.no-root-login" {
		t.Fatalf("worst[0] = %q, want the root-login failure", worst[0].ID)
	}

	// 整改 on the root-login finding opens 整改 with the ssh-hardening runbook.
	tt.Frame()
	if err := tt.Click("整改：禁止 root 直接登录"); err != nil {
		t.Fatalf("click 整改: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabFix {
		t.Fatalf("tab = %q after 整改, want 整改", a.ops.tab)
	}
	if a.ops.rbSel != "ssh-hardening" || a.ops.rb == nil {
		t.Fatalf("整改 selected runbook %q (loaded %v), want ssh-hardening", a.ops.rbSel, a.ops.rb != nil)
	}

	// A finding that maps to a safe action selects that action instead.
	a.opsRemediate(checks.Finding{ID: "ssh.config-perms", Title: "sshd_config 权限为 600", Result: checks.Fail})
	if a.ops.tab != opsTabFix || a.ops.safeSel != "ssh_safe_chmod" {
		t.Fatalf("整改 of a safe-mapped finding: tab=%q safeSel=%q", a.ops.tab, a.ops.safeSel)
	}
}

// The overview's summary card, shortcuts and recent actions.
func TestOpsOverviewSummaryShortcutsAndRecentActions(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.opsCheckup()
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("已开放 1 个") {
		t.Fatalf("the listening summary is missing: %v", tt.Texts())
	}
	if err := tt.Click("看监听端口"); err != nil {
		t.Fatalf("click the summary row: %v", err)
	}
	if a.ops.tab != opsTabFacts {
		t.Fatalf("the summary row did not open 事实: %q", a.ops.tab)
	}
	a.ops.tab = opsTabOverview
	tt.Frame()
	if err := tt.Click("看事实"); err != nil {
		t.Fatalf("click 看事实: %v", err)
	}
	if a.ops.tab != opsTabFacts {
		t.Fatalf("看事实 opened %q", a.ops.tab)
	}
	a.ops.tab = opsTabOverview
	tt.Frame()
	if err := tt.Click("按场景做…"); err != nil {
		t.Fatalf("click 按场景做…: %v", err)
	}
	if a.ops.tab != opsTabScenes {
		t.Fatalf("按场景做… opened %q", a.ops.tab)
	}

	// Recent actions: at most three, newest first.
	a.ops.tab = opsTabOverview
	a.ops.addAction("prod", "动作一")
	a.ops.addAction("prod", "动作二")
	a.ops.addAction("prod", "动作三")
	a.ops.addAction("prod", "动作四")
	tt.Frame()
	if tt.HasText("动作一") {
		t.Fatalf("the overview lists more than three recent actions: %v", tt.Texts())
	}
	i4, i3, i2 := opsLabelIndex(tt, "动作四"), opsLabelIndex(tt, "动作三"), opsLabelIndex(tt, "动作二")
	if i4 == len(tt.Texts()) || i2 == len(tt.Texts()) || !(i4 < i3 && i3 < i2) {
		t.Fatalf("recent actions are not newest first: 四@%d 三@%d 二@%d", i4, i3, i2)
	}
}

// ── C: checks page ─────────────────────────────────────────────────────────

// The checks page: Chinese pack title first with the id small, fail → warn →
// skip → pass order, passes folded by default, filters, 详情 for the raw
// condition string, and 整改 only where a fix exists.
func TestOpsChecksPageSortFilterFoldAndDetails(t *testing.T) {
	a, seen := opsBenchApp(t, opsAnswerFacts)
	a.opsCheckup()
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	a.ops.tab = opsTabChecks
	tt.Frame()

	// ① Chinese title primary, machine id as a small subtitle.
	for _, want := range []string{"OpenSSH 与基础主机基线", "ssh-baseline", "配置档 · dengbao-l3"} {
		if !tt.HasText(want) {
			t.Fatalf("the selector is missing %q: %v", want, tt.Texts())
		}
	}
	// ② passes are folded by default.
	if opsExactLabel(tt, "PASS") {
		t.Fatalf("passing checks are not folded by default")
	}
	if err := tt.Click("折叠通过的"); err != nil {
		t.Fatalf("click 折叠通过的: %v", err)
	}
	tt.Frame()
	if !opsExactLabel(tt, "PASS") {
		t.Fatalf("the passing checks did not come back: %v", tt.Texts())
	}
	// ③ fail → warn → skip → pass in that order.
	iFail, iWarn := opsLabelIndex(tt, "FAIL"), opsLabelIndex(tt, "WARN")
	iSkip, iPass := opsLabelIndex(tt, "SKIP"), opsLabelIndex(tt, "PASS")
	if !(iFail < iWarn && iWarn < iSkip && iSkip < iPass) {
		t.Fatalf("findings are not sorted fail→warn→skip→pass: FAIL@%d WARN@%d SKIP@%d PASS@%d",
			iFail, iWarn, iSkip, iPass)
	}
	// The plain-language evidence is shown; the raw condition stays in 详情.
	raw := `sshd.effective.PermitRootLogin = "yes", want eq "no"`
	if tt.HasText(raw) {
		t.Fatalf("the raw condition is shown before 详情: %v", tt.Texts())
	}
	if !tt.HasText("当前值 yes，要求为 no") {
		t.Fatalf("the plain evidence is missing: %v", tt.Texts())
	}
	if err := tt.Click("查看详情：禁止 root 直接登录"); err != nil {
		t.Fatalf("open 查看详情: %v", err)
	}
	tt.Frame()
	if !tt.HasText("原条件：") || !tt.HasText(raw) {
		t.Fatalf("查看详情 did not reveal the raw condition: %v", tt.Texts())
	}
	// ④ 整改 exists only for the findings with a fix.
	if err := tt.Click("折叠通过的"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("整改：禁止 root 直接登录"); !ok {
		t.Fatalf("the root-login finding has no 整改: %v", tt.Texts())
	}
	if _, ok := tt.Find("整改：没有待生效的重启"); ok {
		t.Fatalf("a finding with no fix got a 整改 button: %v", tt.Texts())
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

	// ④ 重新体检 collects and runs; the offline rerun sends nothing.
	*seen = nil
	click("重新体检")
	if len(*seen) != 1 {
		t.Fatalf("重新体检 sent %d requests, want 1", len(*seen))
	}
	// Drop the in-window snapshot so the offline rerun reads the cached file.
	a.ops.facts = nil
	a.ops.factsAt = time.Time{}
	*seen = nil
	click("用上次采集离线复算")
	if len(*seen) != 0 {
		t.Fatalf("用上次采集离线复算 reached the host: %+v", *seen)
	}
	if !a.ops.findingsCache || a.ops.counts == nil || a.ops.counts.Fail == 0 {
		t.Fatalf("the offline rerun: cache=%v counts=%v", a.ops.findingsCache, a.ops.counts)
	}
}

// ── D: facts page ──────────────────────────────────────────────────────────

func TestOpsFactsPageGroupsBadgesAndExport(t *testing.T) {
	a, seen := opsBenchApp(t, opsAnswerFacts)
	a.collectFacts()
	a.ops.tab = opsTabFacts
	tt := ui.NewTester(a.opsWindowView, 1200, 1200)
	tt.Frame()
	for _, want := range []string{
		"采集于 ", "系统", "SSH", "账号", "网络与服务", "审计与时钟",
		"需要重启", "sshd 配置 通过", "空口令账号 1 个",
		"ubuntu 24.04", "OpenSSH_9.6p1",
	} {
		if !tt.HasText(want) {
			t.Errorf("the facts page is missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("重新采集"); err != nil {
		t.Fatalf("click 重新采集: %v", err)
	}
	if len(*seen) != 2 {
		t.Fatalf("重新采集 sent %d requests in total, want 2", len(*seen))
	}
	// The status markers are tinted, not plain grey words.
	for _, marker := range []string{"需要重启", "sshd 配置 通过", "空口令账号 1 个"} {
		r, ok := tt.Find(marker)
		if !ok {
			t.Fatalf("no marker %q: %v", marker, tt.Texts())
		}
		if !chromatic(tt.Image(), r) {
			t.Errorf("the marker %q is drawn in grey, not its role colour", marker)
		}
	}
}

// ── E: remediation page ────────────────────────────────────────────────────

// The stage bar: ① 计划 → ② 只读预检 → ③ 确认 → ④ 执行 → ⑤ 复检, the current stage
// highlighted and the finished ones checked.
func TestOpsFixStageBarAndPlanWording(t *testing.T) {
	a, _ := opsBenchApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsResult{stdout: "guard ok\n"}
	})
	tt := ui.NewTester(a.opsWindowView, 1200, 1800)
	tt.Frame()
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	tt.Frame()
	// Nothing planned yet: 计划 is the current stage.
	if got := opsSafeStage(a.ops); got != 0 {
		t.Fatalf("stage = %d before the plan, want 0", got)
	}
	if !opsExactLabel(tt, "① 计划") {
		t.Fatalf("the current stage is not shown: %v", tt.Texts())
	}
	opsSetField(a, "path", "/etc/motd")
	opsSetField(a, "content", "welcome")
	a.opsSafePlan()
	tt.Frame()
	if got := opsSafeStage(a.ops); got != 2 {
		t.Fatalf("stage = %d after the guard, want 2 (确认)", got)
	}
	for _, want := range []string{"✓ ① 计划", "✓ ② 只读预检", "③ 确认", "④ 执行", "⑤ 复检"} {
		if !opsExactLabel(tt, want) {
			t.Errorf("the stage bar is missing %q: %v", want, tt.Texts())
		}
	}
	// The plan speaks three Chinese paragraphs; the raw lines are folded.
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
	if tt.HasText("guard ok") {
		t.Fatalf("the raw guard output is not folded: %v", tt.Texts())
	}
	if err := tt.Click("技术细节"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("备份") || !tt.HasText("回滚") {
		t.Fatalf("技术细节 does not show the raw lines: %v", tt.Texts())
	}
	if err := tt.Click("原始输出"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("guard ok") {
		t.Fatalf("原始输出 does not show the guard output: %v", tt.Texts())
	}

	// After the run the last stage is current and the four before it are done.
	a.opsSafeAskReal()
	tt.Frame()
	if !opsExactLabel(tt, "✓ ① 计划") || !opsExactLabel(tt, "⑤ 复检") {
		t.Fatalf("arming the run moved the stage bar unexpectedly: %v", tt.Texts())
	}
	a.opsSafeExecute()
	tt.Frame()
	if got := opsSafeStage(a.ops); got != 4 {
		t.Fatalf("stage = %d after the run, want 4 (复检)", got)
	}
	for _, want := range []string{"✓ ① 计划", "✓ ② 只读预检", "✓ ③ 确认", "✓ ④ 执行", "⑤ 复检"} {
		if !opsExactLabel(tt, want) {
			t.Errorf("the finished stage bar is missing %q: %v", want, tt.Texts())
		}
	}
}

// A failing guard is reported first in the 只读预检 card, in Chinese.
func TestOpsFixPrecheckShowsTheGuardVerdictFirst(t *testing.T) {
	a, _ := opsBenchApp(t, func(req proto.Request) opsResult {
		return opsResult{stdout: "not a linux host\n", exit: 1}
	})
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	opsSetField(a, "path", "/etc/motd")
	opsSetField(a, "content", "welcome")
	a.opsSafePlan()
	tt := ui.NewTester(a.opsWindowView, 1200, 1800)
	tt.Frame()
	if !tt.HasText("只读预检不通过：") {
		t.Fatalf("the guard verdict is not shown first: %v", tt.Texts())
	}
	if tt.HasText("只读预检通过：没有阻塞项") {
		t.Fatalf("a failed guard is reported as passed: %v", tt.Texts())
	}
	// The raw output is still reachable under 原始输出.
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
func TestOpsConfirmBarButtons(t *testing.T) {
	a, seen := opsBenchApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsResult{stdout: "guard ok\n"}
	})
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	opsSetField(a, "path", "/etc/motd")
	opsSetField(a, "content", "welcome")
	a.opsSafePlan()
	*seen = nil
	a.opsSafeAskReal()
	tt := ui.NewTester(a.opsWindowView, 1200, 1200)
	tt.Frame()
	if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
		t.Fatalf("the confirm prompt is wrong: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if a.ops.awaitConfirm || len(*seen) != 0 {
		t.Fatalf("取消 left confirm=%v and sent %d requests", a.ops.awaitConfirm, len(*seen))
	}
	if tt.HasText("确认对 prod") {
		t.Fatalf("取消 left the confirm bar on screen: %v", tt.Texts())
	}
	a.opsSafeAskReal()
	tt.Frame()
	if err := tt.Click("确认执行"); err != nil {
		t.Fatalf("click 确认执行: %v", err)
	}
	tt.Frame()
	if len(*seen) != 1 || !(*seen)[0].RequireApproval {
		t.Fatalf("确认执行 sent %+v, want one RequireApproval run", *seen)
	}
	if a.ops.safeApproval != "approved" {
		t.Fatalf("approval = %q", a.ops.safeApproval)
	}
}

// The form speaks Chinese: labels, hints, required stars, and a Chinese error
// that says what is wrong and what to do.
func TestOpsFixFormChineseLabelsAndErrors(t *testing.T) {
	a, seen := opsBenchApp(t, nil)
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	tt := ui.NewTester(a.opsWindowView, 1200, 1800)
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
	// Missing a required field: refused in Chinese, nothing sent.
	a.opsSafePlan()
	tt.Frame()
	if len(*seen) != 0 {
		t.Fatalf("an incomplete form reached the host: %+v", *seen)
	}
	if !strings.Contains(a.ops.err, "生成计划失败") || !strings.Contains(a.ops.err, "标 * 的必填字段") {
		t.Fatalf("err = %q, want a Chinese hint about the required fields", a.ops.err)
	}
	if !tt.HasText(a.ops.err) {
		t.Fatalf("the Chinese error is not shown on the page: %v", tt.Texts())
	}
	// Bad typed values are refused in Chinese too.
	if _, err := opsFieldValue(opsField{name: "count", kind: "integer"}, "many"); err == nil ||
		!strings.Contains(err.Error(), "要填整数") {
		t.Errorf("integer error = %v", err)
	}
	if _, err := opsFieldValue(opsField{name: "force", kind: "boolean"}, "maybe"); err == nil ||
		!strings.Contains(err.Error(), "要填 true 或 false") {
		t.Errorf("boolean error = %v", err)
	}
	if _, err := opsArrayValue("[oops"); err == nil || !strings.Contains(err.Error(), "JSON 数组") {
		t.Errorf("array error = %v", err)
	}
}

// The result card: conclusion line, the first 12 lines with 展开全部, then
// 体检一次 reruns the same pack and marks what changed.
func TestOpsFixResultExpandAndRecheck(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 20; i++ {
		if i > 1 {
			body.WriteString("\n")
		}
		body.WriteString("line-")
		body.WriteString(strings.Repeat("x", i%3))
		body.WriteString("-" + itoa(i))
	}
	collects := 0
	a, _ := opsBenchApp(t, func(req proto.Request) opsResult {
		switch {
		case len(req.Command) > 0 && req.Command[0] == facts.CollectCommand:
			collects++
			if collects == 1 {
				return opsResult{stdout: opsFactsGolden}
			}
			return opsResult{stdout: opsGoldenPassing()}
		case req.RequireApproval:
			return opsResult{stdout: body.String() + "\n", approval: "approved"}
		default:
			return opsResult{stdout: "guard ok\n"}
		}
	})
	a.opsCheckup()
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	opsSetField(a, "path", "/etc/motd")
	opsSetField(a, "content", "welcome")
	tt.Frame()
	if err := tt.Click("计划（Plan）"); err != nil {
		t.Fatalf("click 计划（Plan）: %v", err)
	}
	tt.Frame()
	if err := tt.Click("准备执行"); err != nil {
		t.Fatalf("click 准备执行: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认执行"); err != nil {
		t.Fatalf("click 确认执行: %v", err)
	}
	tt.Frame()
	// Result: conclusion + first 12 lines + 展开全部.
	for _, want := range []string{"执行完成", "line-x-1", "line-xx-2", "… 其余 8 行"} {
		if !tt.HasText(want) {
			t.Errorf("the result card is missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("line-x-19") {
		t.Fatalf("lines past the first 12 are shown before 展开全部: %v", tt.Texts())
	}
	if err := tt.Click("展开全部"); err != nil {
		t.Fatalf("click 展开全部: %v", err)
	}
	tt.Frame()
	if !tt.HasText("line-x-19") || !opsExactLabel(tt, "收起") {
		t.Fatalf("展开全部 did not show every line: %v", tt.Texts())
	}

	// 体检一次 reruns the same pack with fresh facts and marks the change.
	if err := tt.Click("体检一次"); err != nil {
		t.Fatalf("click 体检一次: %v", err)
	}
	tt.Frame()
	if a.ops.recheck == nil || a.ops.recheck.Target != "ssh-baseline" {
		t.Fatalf("recheck = %+v", a.ops.recheck)
	}
	if collects != 2 {
		t.Fatalf("体检一次 collected %d times in total, want 2", collects)
	}
	wantChange := "禁止 root 直接登录：失败 → 通过"
	if !strings.Contains(strings.Join(a.ops.recheck.Changed, "|"), wantChange) {
		t.Fatalf("recheck changes = %v, want %q", a.ops.recheck.Changed, wantChange)
	}
	if !tt.HasText("复检结果：") || !tt.HasText("✓ "+wantChange) {
		t.Fatalf("the recheck change is not marked on the page: %v", tt.Texts())
	}
}

// itoa keeps the result test's line names short.
func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// The suggestions half: each failed finding maps to an action or runbook with
// 会改什么 / 怎么回滚 and 预览, which only selects it.
func TestOpsFixSuggestionsAndPreview(t *testing.T) {
	a, seen := opsBenchApp(t, opsAnswerFacts)
	a.opsCheckup()
	a.ops.tab = opsTabFix
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	tt.Frame()
	for _, want := range []string{
		"针对这次巡检的建议",
		"禁止 root 直接登录 → OpenSSH 加固（单机）",
		"会改什么：",
		"怎么回滚：",
		"预览：OpenSSH 加固（单机）",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the suggestions are missing %q: %v", want, tt.Texts())
		}
	}
	*seen = nil
	if err := tt.Click("预览：OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("click 预览: %v", err)
	}
	tt.Frame()
	if a.ops.rbSel != "ssh-hardening" || a.ops.rb == nil {
		t.Fatalf("预览 selected runbook %q (loaded %v)", a.ops.rbSel, a.ops.rb != nil)
	}
	if len(*seen) != 0 {
		t.Fatalf("预览 reached the host: %+v", *seen)
	}

	// A failed permission check maps to the chmod wrapper.
	a.ops.findings = []checks.Finding{{ID: "ssh.config-perms", Title: "sshd_config 权限为 600", Result: checks.Fail, Evidence: "x"}}
	a.ops.counts = &checks.Counts{Fail: 1}
	tt.Frame()
	if !tt.HasText("sshd_config 权限为 600 → 安全改权限") {
		t.Fatalf("the safe-action suggestion is missing: %v", tt.Texts())
	}
	*seen = nil
	if err := tt.Click("预览：安全改权限"); err != nil {
		t.Fatalf("click 预览 of the safe action: %v", err)
	}
	tt.Frame()
	if a.ops.safeSel != "ssh_safe_chmod" {
		t.Fatalf("safeSel = %q after 预览", a.ops.safeSel)
	}
	if len(*seen) != 0 {
		t.Fatalf("预览 of the safe action reached the host: %+v", *seen)
	}
}

// The lower half: every action by purpose with its Chinese name first, and the
// runbooks with Chinese name, one sentence, step count and the read-only /
// changing marker.
func TestOpsFixAllActionsAndRunbookMarkers(t *testing.T) {
	home := opsHome(t)
	dir := filepath.Join(home, ".hufu-ssh", "runbooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const ro = `{"schema":1,"id":"ro-check","title":"只读巡检","description":"只采集再检查，不改主机","on_failure":"stop","steps":[
	  {"name":"collect facts","facts":["os"]},
	  {"name":"check baseline","check":"ssh-baseline"}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "ro-check.json"), []byte(ro), 0o644); err != nil {
		t.Fatal(err)
	}
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabFix
	tt := ui.NewTester(a.opsWindowView, 1200, 2400)
	tt.Frame()
	for _, want := range []string{
		"所有动作", "文件与配置", "服务与系统", "账号与安全",
		"安全写文件", "ssh_safe_write", "安全服务操作", "ssh_safe_service",
		"处置流程（Runbook）",
		"OpenSSH 加固（单机）", "6 步", "会改主机",
		"只读巡检", "只读",
		"2 步",
	} {
		if !tt.HasText(want) {
			t.Errorf("the actions/runbooks list is missing %q: %v", want, tt.Texts())
		}
	}
	// Every wrapper in the registry is listed under a group, Chinese name first.
	for _, n := range a.ops.safeList {
		if _, ok := tt.Find(opsSafeDisplayName(n.Name)); !ok {
			t.Errorf("wrapper %s has no row (%q)", n.Name, opsSafeDisplayName(n.Name))
		}
	}

	// A runbook's real run asks in the pinned confirm bar and 取消 drops it.
	if err := tt.Click("OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("select ssh-hardening: %v", err)
	}
	tt.Frame()
	if err := tt.Click("真实运行"); err != nil {
		t.Fatalf("click 真实运行: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认真实运行：OpenSSH 加固（单机）") {
		t.Fatalf("the runbook confirm bar is missing: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if a.ops.rbConfirm {
		t.Fatal("取消 left the runbook confirmation armed")
	}
}

// ── F: scenes ──────────────────────────────────────────────────────────────

// A check scene really runs 体检 and remembers when it last ran (with the
// verdict); a runbook scene opens the preview and stops at 试运行 without
// reaching the host.
func TestOpsScenesOneClickAndLastRun(t *testing.T) {
	a, seen := opsBenchApp(t, opsAnswerFacts)
	a.ops.tab = opsTabScenes
	tt := ui.NewTester(a.opsWindowView, 1200, 1500)
	tt.Frame()
	// The card's 运行 button runs the pack behind the scene (issue #43: the
	// title now opens the definition, 运行 is its own button).
	if err := tt.Click("运行：OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click the check scene's 运行: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabChecks || a.ops.findingsFor != "ssh-baseline" || a.ops.counts == nil {
		t.Fatalf("the check scene ran not: tab=%q for=%q counts=%v", a.ops.tab, a.ops.findingsFor, a.ops.counts != nil)
	}
	if len(*seen) != 1 {
		t.Fatalf("the check scene sent %d requests, want 1", len(*seen))
	}
	run, ok := a.ops.sceneRun("prod", "ssh-baseline")
	if !ok {
		t.Fatal("the check scene did not record its last run")
	}
	if run.Verdict != opsSceneVerdictFail || run.At.IsZero() {
		t.Fatalf("the check scene's last run = %+v, want a failed run with a time", run)
	}
	a.ops.tab = opsTabScenes
	tt.Frame()
	if !tt.HasText("上次运行：有风险 · ") {
		t.Fatalf("the scene card does not show its last run with the verdict: %v", tt.Texts())
	}

	// A runbook scene previews only: nothing is sent, 试运行 is offered.
	*seen = nil
	if err := tt.Click("运行：OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("click the runbook scene's 运行: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabFix || a.ops.rbSel != "ssh-hardening" || a.ops.rb == nil {
		t.Fatalf("the runbook scene: tab=%q rbSel=%q", a.ops.tab, a.ops.rbSel)
	}
	if len(*seen) != 0 {
		t.Fatalf("the runbook scene reached the host: %+v", *seen)
	}
	if a.ops.rbPanel != nil {
		t.Fatal("the runbook scene ran instead of stopping at the preview")
	}
	if !tt.HasText("试运行（dry-run）") {
		t.Fatalf("the preview does not offer 试运行: %v", tt.Texts())
	}
	// Running its dry-run records the last run too, with its verdict and the
	// dry-run marker.
	tt.Frame()
	if err := tt.Click("试运行（dry-run）"); err != nil {
		t.Fatalf("click 试运行: %v", err)
	}
	tt.Frame()
	if a.ops.rbPanel == nil {
		t.Fatal("试运行 did not run")
	}
	run, ok = a.ops.sceneRun("prod", "ssh-hardening")
	if !ok {
		t.Fatal("the runbook scene did not record its last run")
	}
	// The dry run ends on the runbook's own report: ssh-hardening's closing
	// check pack fails on the golden host (root login allowed), so the
	// recorded verdict is this run's, not a constant.
	wantVerdict := opsSceneVerdictOK
	if a.ops.rbPanel.report.Result != runbook.ResultOK {
		wantVerdict = opsSceneVerdictFail
	}
	if !run.Dry || run.Verdict != wantVerdict {
		t.Fatalf("the runbook scene's last run = %+v, want a dry run with verdict %q", run, wantVerdict)
	}
}

// ── G: persistence across a restart ────────────────────────────────────────

// A fresh App (same home) reads the conclusion back: header, banner, status
// dot and the overview's top three all come from the persisted file.
func TestOpsConclusionSurvivesARestart(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.opsCheckup()
	if a.ops.counts == nil || a.ops.counts.Fail == 0 {
		t.Fatalf("counts = %v", a.ops.counts)
	}
	home, err := opsStatusPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("status file %q: %v", home, err)
	}

	// A new window state on the same home, with no memory of the run.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	stubOpsCall(a2, nil)
	a2.openOps()
	if a2.ops.counts != nil || a2.ops.findings != nil {
		t.Fatalf("the fresh app still has in-memory findings")
	}
	if a2.opsStatusToneFor("prod") != opsToneFail {
		t.Fatalf("the persisted tone = %v, want fail", a2.opsStatusToneFor("prod"))
	}
	if a2.opsStatusToneFor("staging") != opsToneNone {
		t.Fatalf("staging has no status, tone = %v", a2.opsStatusToneFor("staging"))
	}
	tt := ui.NewTester(a2.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("有风险 · 失败 ") {
		t.Fatalf("the header lost the persisted conclusion: %v", tt.Texts())
	}
	if !tt.HasText("禁止 root 直接登录") {
		t.Fatalf("the overview lost the persisted worst findings: %v", tt.Texts())
	}
	counts, at, ok := a2.ops.conclusion()
	if !ok || counts.Fail == 0 || at.IsZero() {
		t.Fatalf("conclusion = %+v %v %v", counts, at, ok)
	}

	// Per host: switching to staging shows no conclusion at all.
	a2.ops.tab = opsTabOverview
	a2.opsSetHost("staging")
	tt.Frame()
	if !tt.HasText("还没体检过") {
		t.Fatalf("staging shows a conclusion it never had: %v", tt.Texts())
	}
}

// A warning-only conclusion is yellow, a clean one green.
func TestOpsStatusTones(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
		c    checks.Counts
		want opsTone
	}{
		{"never", false, checks.Counts{}, opsToneNone},
		{"fail", true, checks.Counts{Fail: 1, Pass: 5}, opsToneFail},
		{"warn", true, checks.Counts{Warn: 1, Pass: 5}, opsToneWarn},
		{"clean", true, checks.Counts{Pass: 5}, opsToneOK},
	}
	for _, c := range cases {
		if got := opsStatusTone(c.ok, c.c); got != c.want {
			t.Errorf("%s: tone = %v, want %v", c.name, got, c.want)
		}
	}
}

// ── H: entries ─────────────────────────────────────────────────────────────

// The title bar's 运维 button carries the host's verdict: a red dot with
// failures, a yellow dot with warnings only, nothing when clean or unknown.
func TestOpsTitleBarStatusDotFollowsTheConclusion(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{opsTab()}
	a.activeTab = 0
	now := time.Now()
	a.ensureOps().ensureStatuses()
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()

	// Never checked: no dot at all.
	if _, ok := tt.Find("主机状态"); ok {
		t.Fatalf("an unchecked host shows a status dot: %v", tt.Texts())
	}
	// Failures: a red dot.
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 6, Fail: 3, Warn: 1}, nil, now)
	tt.Frame()
	if c := opsPixel(t, tt, "主机状态"); !opsIsRed(c) {
		t.Fatalf("the title bar dot is %v with failures, want red", c)
	}
	// Warnings only: a yellow dot.
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 8, Warn: 2}, nil, now)
	tt.Frame()
	if c := opsPixel(t, tt, "主机状态"); !opsIsAmber(c) {
		t.Fatalf("the title bar dot is %v with warnings, want amber", c)
	}
	// Clean: the dot goes away.
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 10}, nil, now)
	tt.Frame()
	if _, ok := tt.Find("主机状态"); ok {
		t.Fatalf("a clean host still shows a status dot: %v", tt.Texts())
	}
}

// Right-clicking the title bar's 运维 button shows the host's last conclusion
// plus 体检 and 打开运维, and both items do what they say.
func TestOpsTitleBarOpsMenu(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{opsTab()}
	a.activeTab = 0
	stubOpsCall(a, opsAnswerFacts)
	now := time.Now()
	a.ensureOps().ensureStatuses()
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 6, Fail: 3, Warn: 3}, nil, now.Add(-10*time.Minute))

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.RightClick("运维"); err != nil {
		t.Fatalf("right-click 运维: %v", err)
	}
	tt.Frame()
	menu := tt.Menu()
	joined := strings.Join(menu, "|")
	if !strings.Contains(joined, "prod：") || !strings.Contains(joined, "通过 6 · 失败 3 · 警告 3") ||
		!strings.Contains(joined, "10 分钟前") {
		t.Fatalf("the ops menu has no conclusion line: %v", menu)
	}
	if !strings.Contains(joined, "体检") || !strings.Contains(joined, "打开运维") {
		t.Fatalf("the ops menu is missing its items: %v", menu)
	}
	if err := tt.ChooseMenuItem("打开运维"); err != nil {
		t.Fatalf("choose 打开运维: %v", err)
	}
	if a.ops == nil || !a.ops.open || a.ops.host != "prod" {
		t.Fatalf("打开运维: open=%v host=%q", a.ops != nil && a.ops.open, a.ops.host)
	}

	// 体检 from the menu opens the window on that host and runs it.
	a.ops.open = false
	a.ops.counts = nil
	a.ops.findings = nil
	a.ops.target = ""
	tt.Frame()
	if err := tt.RightClick("运维"); err != nil {
		t.Fatalf("right-click 运维: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("体检"); err != nil {
		t.Fatalf("choose 体检: %v", err)
	}
	if !a.ops.open || a.ops.counts == nil || a.ops.findingsFor != "ssh-baseline" {
		t.Fatalf("体检 from the menu did not run: open=%v counts=%v for=%q", a.ops.open, a.ops.counts != nil, a.ops.findingsFor)
	}
}

// The server manager's 运维… action opens the workbench locked to that host.
func TestOpsEntryFromServerManager(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.serversView, 760, 620)
	tt.Frame()
	if !tt.HasText("运维…") {
		t.Fatalf("the server row has no 运维… action: %v", tt.Texts())
	}
	if err := tt.Click("运维…"); err != nil {
		t.Fatalf("click 运维…: %v", err)
	}
	if a.ops == nil || !a.ops.open || a.ops.host != "prod" {
		t.Fatalf("运维… from the server manager: open=%v host=%q", a.ops != nil && a.ops.open, a.ops.host)
	}
	if a.opsWin != nil {
		t.Fatal("headless must not create an ops window")
	}
	// Filtering to staging then 运维… locks onto staging.
	a.serverQuery = "staging"
	tt.Frame()
	if err := tt.Click("运维…"); err != nil {
		t.Fatalf("click 运维… for staging: %v", err)
	}
	if a.ops.host != "staging" {
		t.Fatalf("host = %q after 运维… on staging, want staging", a.ops.host)
	}
}

// The session tab's right-click menu has 对这台主机运维…, which opens the
// workbench locked to the tab's host; a local shell tab has no such item.
func TestOpsEntryFromSessionTab(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "staging", forwardPane: newForwardPane()}}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.RightClick("staging"); err != nil {
		t.Fatalf("right-click the staging tab: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("对这台主机运维…"); err != nil {
		t.Fatalf("the tab menu has no 对这台主机运维…: %v", tt.Menu())
	}
	if a.ops == nil || !a.ops.open || a.ops.host != "staging" {
		t.Fatalf("对这台主机运维…: open=%v host=%q", a.ops != nil && a.ops.open, a.ops.host)
	}
	// A local shell tab has no host to work on.
	b := readyApp(demoHosts...)
	sh := localshell.Shell{Key: "cmd", Label: "命令提示符 (cmd)"}
	b.tabs = []*terminalTab{{id: 1, host: sh.Label, label: sh.Label, status: tabLive, forwardPane: newForwardPane(), localShell: &sh}}
	b.activeTab = 0
	tt2 := ui.NewTester(b.view, 1000, 700)
	tt2.Frame()
	if err := tt2.RightClick(tr(sh.Label)); err != nil {
		t.Fatalf("right-click the local tab: %v", err)
	}
	tt2.Frame()
	for _, item := range tt2.Menu() {
		if item == tr("对这台主机运维…") {
			t.Fatalf("a local shell tab offers 对这台主机运维…: %v", tt2.Menu())
		}
	}
}

// ── I: wording helpers ─────────────────────────────────────────────────────

// A failed check is stated in one plain Chinese sentence; the raw condition
// string is not repeated there.
func TestOpsPlainEvidence(t *testing.T) {
	cases := []struct {
		name string
		f    checks.Finding
		want string
	}{
		{"eq-fail", checks.Finding{Result: checks.Fail, Evidence: `sshd.effective.PermitRootLogin = "yes", want eq "no"`}, "当前值 yes，要求为 no"},
		{"lt-fail", checks.Finding{Result: checks.Fail, Evidence: "sshd.effective.MaxAuthTries = 6, want lt 5"}, "当前值 6，要求小于 5"},
		{"matches-fail", checks.Finding{Result: checks.Fail, Evidence: `os.id = "windows", want matches "^ubuntu$"`}, "当前值 windows，要求匹配 ^ubuntu$"},
		{"skip", checks.Finding{Result: checks.Skip, Evidence: "sshd.effective.MaxAuthTries is not present in the snapshot"}, "快照里没有这一项（sshd.effective.MaxAuthTries），无法判断"},
		{"pass", checks.Finding{Result: checks.Pass, Evidence: "all 2 conditions hold"}, "满足这条检查的取值要求"},
		{"fail-opaque", checks.Finding{Result: checks.Fail, Evidence: "none of 2 conditions hold"}, "不满足这条检查的取值要求"},
	}
	for _, c := range cases {
		if got := opsPlainEvidence(c.f); got != c.want {
			t.Errorf("%s: opsPlainEvidence = %q, want %q", c.name, got, c.want)
		}
	}
}

// The finding → fix table covers the baseline's failures and stays quiet about
// findings with no fix.
func TestOpsRemedyMapping(t *testing.T) {
	cases := []struct {
		id     string
		title  string
		ok     bool
		kind   string
		target string
	}{
		{"ssh.no-root-login", "禁止 root 直接登录", true, "runbook", "ssh-hardening"},
		{"db.sshd.max-auth-tries", "登录失败次数限制", true, "runbook", "ssh-hardening"},
		{"account.no-empty-密码", "没有空口令账户", true, "runbook", "account-rotate"},
		{"ssh.config-perms", "sshd_config 权限为 600", true, "safe", "ssh_safe_chmod"},
		{"pkg.openssh-server-installed", "openssh-server 已安装", true, "runbook", "openssh-upgrade"},
		{"host.reboot-not-pending", "没有待生效的重启", false, "", ""},
		{"audit.ntp-synchronized", "时钟已同步（NTP）", false, "", ""},
	}
	for _, c := range cases {
		r, ok := opsRuleFor(checks.Finding{ID: c.id, Title: c.title})
		if ok != c.ok {
			t.Errorf("%s: mapped=%v, want %v", c.id, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if r.kind != c.kind || r.target != c.target {
			t.Errorf("%s: mapped to %s/%s, want %s/%s", c.id, r.kind, r.target, c.kind, c.target)
		}
		if r.what == "" || r.rollback == "" {
			t.Errorf("%s: rule has no 会改什么 / 怎么回滚", c.id)
		}
	}
}

// The action wording the confirm bar and the plan read: what it changes, what
// it interrupts and how to restore it.
func TestOpsActionWording(t *testing.T) {
	fields := []opsField{
		{name: "path", value: "/etc/motd"},
		{name: "name", value: "sshd"},
		{name: "action", value: "restart"},
	}
	if got := opsActionSummary("ssh_safe_write", fields, nil); got != "写入 /etc/motd" {
		t.Errorf("write summary = %q", got)
	}
	if got := opsActionSummary("ssh_safe_service", fields, nil); !strings.Contains(got, "service sshd") && !strings.Contains(got, "sshd") {
		t.Errorf("service summary = %q", got)
	}
	if got := opsActionImpact("ssh_safe_service", fields); !strings.Contains(got, "断开") {
		t.Errorf("restarting sshd impact = %q, want it to say the sessions drop", got)
	}
	if got := opsActionImpact("ssh_safe_write", fields); !strings.Contains(got, "不重启服务") {
		t.Errorf("write impact = %q", got)
	}
	if got := opsActionRollback(&safeops.Spec{Backup: "/var/backups/motd", Rollback: "cp -a /var/backups/motd /etc/motd"}); !strings.Contains(got, "备份在 /var/backups/motd") || !strings.Contains(got, "恢复：") {
		t.Errorf("rollback = %q", got)
	}
	if got := opsActionRollback(nil); !strings.Contains(got, "先生成计划") {
		t.Errorf("rollback without a plan = %q", got)
	}
	if opsFieldLabel(opsField{name: "path"}) != "路径" {
		t.Errorf("field label for path = %q", opsFieldLabel(opsField{name: "path"}))
	}
	if got := opsSafeGroupKey("ssh_safe_write"); got != "文件与配置" {
		t.Errorf("group of ssh_safe_write = %q", got)
	}
	if got := opsSafeGroupKey("ssh_safe_unknown"); got != "其它" {
		t.Errorf("unknown wrapper group = %q", got)
	}
	if _, ok := opsSafeMetas["ssh_safe_write"]; !ok {
		t.Error("ssh_safe_write has no Chinese name in the table")
	}
	if opsSafeGroupKey("ssh_safe_service") != "服务与系统" {
		t.Error("ssh_safe_service is not in 服务与系统")
	}
	if opsSafeMetas["ssh_safe_account"].Name == "" || opsSafeDisplayName("ssh_safe_account") == "ssh_safe_account" {
		t.Error("ssh_safe_account still uses its machine id as the title")
	}
}

// The listening socket annotation names the service only when the port is one
// the table knows.
func TestOpsPortAnnotation(t *testing.T) {
	cases := []struct {
		listen string
		port   int
		svc    string
	}{
		{"tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*", 22, "sshd"},
		{"tcp LISTEN 0 128 0.0.0.0:5432 0.0.0.0:*", 5432, "postgresql"},
		{"tcp LISTEN 0 128 *:6379 *:*", 6379, "redis"},
		{"tcp LISTEN 0 128 0.0.0.0:45678 0.0.0.0:*", 45678, ""},
	}
	for _, c := range cases {
		if got := opsPortOf(c.listen); got != c.port {
			t.Errorf("opsPortOf(%q) = %d, want %d", c.listen, got, c.port)
		}
		if got := opsPortService(c.listen); got != c.svc {
			t.Errorf("opsPortService(%q) = %q, want %q", c.listen, got, c.svc)
		}
	}
	got := opsListenText([]string{"tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*"}, 4)
	if got != "tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*（由 sshd 在听）" {
		t.Errorf("opsListenText = %q", got)
	}
}

// The runbook list's read-only / changing marker comes from the steps.
func TestOpsRunbookInfoMarker(t *testing.T) {
	home := opsHome(t)
	dir := filepath.Join(home, ".hufu-ssh", "runbooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const ro = `{"schema":1,"id":"ro-check","title":"只读巡检","description":"只采集再检查，不改主机","on_failure":"stop","steps":[
	  {"name":"collect facts","facts":["os"]},
	  {"name":"check baseline","check":"ssh-baseline"}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "ro-check.json"), []byte(ro), 0o644); err != nil {
		t.Fatal(err)
	}
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, nil)
	a.openOps()
	p := a.ops
	if info := p.runbookInfo("ssh-hardening"); !info.Changes || info.Steps == 0 || info.Title == "" || info.Desc == "" {
		t.Errorf("ssh-hardening info = %+v", info)
	}
	// A runbook with only facts and check steps never changes the host.
	if info := p.runbookInfo("ro-check"); info.Changes || info.Steps != 2 || info.Title != "只读巡检" {
		t.Errorf("ro-check info = %+v", info)
	}
}
