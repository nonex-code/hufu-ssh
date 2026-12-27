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
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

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

// itoa keeps the result test's line names short.
func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// ── persistence across a restart ───────────────────────────────────────────

// A fresh App (same home) reads the stored conclusion back from
// ops-status.json: the 上次体检 line, the trend point and the persisted worst
// findings all come from the file, per host.
func TestOpsConclusionSurvivesARestart(t *testing.T) {
	a, tb, _, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	st := tb.scriptPane.state()
	if st.counts == nil || st.counts.Fail == 0 {
		t.Fatalf("counts = %v", st.counts)
	}
	home, err := opsStatusPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("status file %q: %v", home, err)
	}

	// A new tab on the same home, with no memory of the run.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	stubScript(tb2, nil)
	a2.showScript(tb2)
	st2 := tb2.scriptPane.state()
	if st2.counts != nil || st2.findings != nil {
		t.Fatalf("the fresh pane still has in-memory findings")
	}
	counts, at, ok := a2.scriptConclusion(st2)
	if !ok || counts.Fail == 0 || at.IsZero() {
		t.Fatalf("conclusion = %+v at=%v ok=%v", counts, at, ok)
	}
	store := a2.opsStore()
	if s, ok := store.status("prod"); !ok || s.Counts.Fail == 0 || len(s.Worst) == 0 {
		t.Fatalf("persisted status = %+v ok=%v", s, ok)
	}
	if _, ok := store.status("staging"); ok {
		t.Fatal("staging has a status it never had")
	}
	if len(store.history("prod")) != 1 {
		t.Fatalf("history = %d entries, want 1", len(store.history("prod")))
	}
	// The pane shows the persisted conclusions in its result zone.
	a2.scriptChoose(tb2, opsSceneKindPack, "ssh-baseline")
	tt := ui.NewTester(scriptViewer(a2, tb2), 1200, 1200)
	tt.Frame()
	if !tt.HasText("上次体检：") {
		t.Fatalf("the trend card lost the persisted conclusion: %v", tt.Texts())
	}
	if _, ok := tt.Find("趋势点:1"); !ok {
		t.Fatalf("the trend bar lost the persisted run: %v", tt.Texts())
	}
}

// A warning-only conclusion is yellow (amber), a clean one green, a failing one
// red; the tone of a never-checked host is none.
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

// ── exports ────────────────────────────────────────────────────────────────

// 导出报告… writes a Markdown report of the conclusion — host, time, counts,
// failed/warned findings with their evidence and the actions taken — and the
// pane shows where it went.
func TestOpsExportReportWritesMarkdownAndShowsThePath(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, func(req proto.Request) opsResult {
		if req.RequireApproval {
			return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
		}
		return opsAnswerFacts(req)
	})
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	// One changing action so the report has the 做过的动作 section.
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	a.scriptSafePlan(tb)
	a.scriptSafeAskReal(tb)
	a.scriptSafeExecute(tb)
	if len(*seen) < 3 {
		t.Fatalf("the safe run sent %d requests in total", len(*seen))
	}
	if st.err != "" {
		t.Fatalf("err = %q", st.err)
	}
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1400)
	tt.Frame()
	if err := tt.Click("导出报告…"); err != nil {
		t.Fatalf("click 导出报告…: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出报告：") {
		t.Fatalf("the export result is not shown on the page: %v", tt.Texts())
	}
	path := strings.TrimPrefix(st.exportMsg, "已导出报告：")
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
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCollectFacts(tb)
	if st.facts == nil {
		t.Fatal("no facts collected")
	}
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	if err := tt.Click("导出快照"); err != nil {
		t.Fatalf("click 导出快照: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出快照：") {
		t.Fatalf("the snapshot export result is not shown: %v", tt.Texts())
	}
	path := strings.TrimPrefix(st.exportMsg, "已导出快照：")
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

// ── verdict words and plain evidence ───────────────────────────────────────

// The verdict words follow the counts: 有风险 / 需注意 / 正常, and 还没体检过
// when there is no conclusion at all.
func TestOpsVerdictWords(t *testing.T) {
	if got := opsVerdictWord(checks.Counts{Fail: 1}); got != tr("有风险") {
		t.Errorf("opsVerdictWord(fail) = %q", got)
	}
	if got := opsVerdictWord(checks.Counts{Warn: 1}); got != tr("需注意") {
		t.Errorf("opsVerdictWord(warn) = %q", got)
	}
	if got := opsVerdictWord(checks.Counts{Pass: 2}); got != tr("正常") {
		t.Errorf("opsVerdictWord(clean) = %q", got)
	}
	if got := opsConclusionLine(opsHostStatus{}, false); got != tr("还没体检过") {
		t.Errorf("opsConclusionLine(none) = %q", got)
	}
	line := opsConclusionLine(opsHostStatus{Counts: checks.Counts{Pass: 6, Fail: 3, Warn: 1}, At: time.Now().Add(-10 * time.Minute)}, true)
	if !strings.Contains(line, tr("有风险")) || !strings.Contains(line, "失败 3") || !strings.Contains(line, "10 分钟前") {
		t.Errorf("opsConclusionLine = %q", line)
	}
}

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

// ── wording helpers ────────────────────────────────────────────────────────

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
	if got := opsActionSummary("ssh_safe_service", fields, nil); !strings.Contains(got, "sshd") {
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
	stubScript(tb, nil)
	a.openOps()
	op := a.ops
	if info := op.runbookInfo("ssh-hardening"); !info.Changes || info.Steps == 0 || info.Title == "" || info.Desc == "" {
		t.Errorf("ssh-hardening info = %+v", info)
	}
	// A runbook with only facts and check steps never changes the host.
	if info := op.runbookInfo("ro-check"); info.Changes || info.Steps != 2 || info.Title != "只读巡检" {
		t.Errorf("ro-check info = %+v", info)
	}
}

// Every safe wrapper of the registry is offered by 直接做 under its purpose
// group, Chinese name first and the machine id small.
func TestScriptDirectListsEveryWrapper(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, nil)
	st.directOpen = true
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 2600)
	tt.Frame()
	for _, want := range []string{
		"检查包 / 配置档", "安全动作", "文件与配置", "服务与系统", "账号与安全",
		"安全写文件", "ssh_safe_write", "安全服务操作", "ssh_safe_service",
	} {
		if !tt.HasText(want) {
			t.Errorf("直接做 is missing %q: %v", want, tt.Texts())
		}
	}
	for _, n := range st.safeList {
		if _, ok := tt.Find(opsSafeDisplayName(n.Name)); !ok {
			t.Errorf("wrapper %s has no row (%q)", n.Name, opsSafeDisplayName(n.Name))
		}
	}
	_ = tb
}

// The runbook preview carries the source marker, the step count and whether it
// changes the host; 真实运行 asks in the pinned confirm bar and 取消 drops it.
func TestScriptRunbookMarkersAndConfirmCancel(t *testing.T) {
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
	seen := stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindRunbook, "ssh-hardening")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	for _, want := range []string{"内置·只读", "6 步"} {
		if !tt.HasText(want) {
			t.Errorf("the runbook preview is missing %q: %v", want, tt.Texts())
		}
	}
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
	if st.rbConfirm || len(*seen) != 0 {
		t.Fatalf("取消 left the runbook confirmation armed (confirm=%v, sent=%d)", st.rbConfirm, len(*seen))
	}
	// The user runbook's marker comes from its steps: a read-only one says so.
	if info := st.runbookInfo("ro-check"); info.Changes || info.Steps != 2 {
		t.Errorf("ro-check info = %+v", info)
	}
}

// The result card: conclusion line, the first 12 lines with 展开全部, then
// 体检一次 reruns the same pack and marks what changed.
func TestScriptResultExpandAndRecheck(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 20; i++ {
		if i > 1 {
			body.WriteString("\n")
		}
		body.WriteString("line-")
		body.WriteString(strings.Repeat("x", i%3))
		body.WriteString("-" + itoa(i))
	}
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	collects := 0
	stubScript(tb, func(req proto.Request) opsResult {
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
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	a.scriptChoose(tb, "safe", "ssh_safe_write")
	opsSetField(st, "path", "/etc/motd")
	opsSetField(st, "content", "welcome")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 2200)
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
	if st.target == "" {
		t.Fatal("the pane lost its target")
	}
	if err := tt.Click("体检一次"); err != nil {
		t.Fatalf("click 体检一次: %v", err)
	}
	tt.Frame()
	// The recheck is reported on the result card of the safe flow, which is
	// still showing; the target defaults to the baseline pack.
	if st.recheck == nil || st.recheck.Target != "ssh-baseline" {
		t.Fatalf("recheck = %+v", st.recheck)
	}
	if collects != 2 {
		t.Fatalf("体检一次 collected %d times in total, want 2", collects)
	}
	wantChange := "禁止 root 直接登录：失败 → 通过"
	if !strings.Contains(strings.Join(st.recheck.Changed, "|"), wantChange) {
		t.Fatalf("recheck changes = %v, want %q", st.recheck.Changed, wantChange)
	}
	if !tt.HasText("复检结果：") || !tt.HasText("✓ "+wantChange) {
		t.Fatalf("the recheck change is not marked on the page: %v", tt.Texts())
	}
}

// The facts grouping: five cards, each row in its Chinese label, value and
// status marker, and the audit line names the services and NTP.
func TestOpsFactsGroupsTexts(t *testing.T) {
	snap := facts.Facts{
		OS:    facts.OSFact{ID: "ubuntu", VersionID: "24.04", Kernel: "6.8.0-45-generic", Arch: "x86_64"},
		SSHd:  facts.SSHdFact{Version: "OpenSSH_9.6p1", ConfigTestRC: 0},
		Users: facts.UsersFact{EmptyPassword: []string{"guest"}, SudoNopasswd: []string{"deploy"}},
		Net:   facts.NetFact{Listening: []string{"tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*"}, Firewall: []string{"-A INPUT -p tcp --dport 22 -j ACCEPT"}},
	}
	ntp := true
	snap.Audit = facts.AuditFact{Services: map[string]string{"auditd": "active"}, NTPSynchronized: &ntp}
	groups := opsFactGroups(snap)
	if len(groups) != 5 {
		t.Fatalf("groups = %d, want 5", len(groups))
	}
	joined := ""
	for _, g := range groups {
		joined += g.Title + "|"
		for _, r := range g.Rows {
			joined += r.Label + "=" + r.Value + "|" + r.Badge + "|"
		}
	}
	for _, want := range []string{"系统", "ubuntu 24.04", "SSH", "sshd 配置 通过", "账号", "1 个：guest", "网络与服务", "由 sshd 在听", "审计与时钟", "NTP 已同步"} {
		if !strings.Contains(joined, want) {
			t.Errorf("facts groups are missing %q: %s", want, joined)
		}
	}
}

// ── no stale ops surfaces ──────────────────────────────────────────────────

// The 运维 window's old surfaces are gone: no overview/checks/fix/scene page,
// no host selector, no status dot. This guards against a silent return.
func TestNoOldOpsWindowSurfaces(t *testing.T) {
	a, op := libraryApp(t)
	_ = op
	tt := ui.NewTester(a.opsWindowView, 1200, 1200)
	tt.Frame()
	for _, gone := range []string{"概览", "整改", "场景", "按场景做…", "状态点"} {
		if tt.HasText(gone) {
			t.Errorf("the 脚本库 window still shows %q: %v", gone, tt.Texts())
		}
	}
}
