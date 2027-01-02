package gui

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// opsFactsGolden is one complete collector answer (the shape facts.Parse reads
// from a Debian/Ubuntu host): root can log in and passwords are allowed, so the
// baseline pack has something to fail on.
const opsFactsGolden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8.0-45-generic
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1 Ubuntu-3ubuntu13.5, OpenSSL 3.0.13 30 Jan 2024
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
passwordauthentication yes
maxauthenticationtries 6
## hufu-facts:sshd-files
644 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1-3ubuntu13.5
## hufu-facts:reboot
/var/run/reboot-required
rc=1
## hufu-facts:users
empty:guest
%deploy ALL=(ALL) NOPASSWD: /bin/systemctl restart nginx
## hufu-facts:audit
auditd=active
rsyslog=active
systemd-journald=active
NTPSynchronized=yes
## hufu-facts:listen
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*
## hufu-facts:firewall
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
## hufu-facts:end
`

// opsGoldenPassing is the golden host after the root login is closed, so a
// re-check shows one finding change.
func opsGoldenPassing() string {
	return strings.Replace(opsFactsGolden, "permitrootlogin yes", "permitrootlogin no", 1)
}

// opsHome points the facts cache and the policy/runbook directories at a temp
// directory, so a test never reads or writes the developer's home.
func opsHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	return dir
}

func opsTab() *terminalTab {
	return &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
}

func opsApp(tb *terminalTab) *App {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

// stubScript replaces the daemon with a canned answer on this tab's 脚本 pane
// and records every request, so a test can assert what would have been sent
// (and with which RequireApproval). It creates the pane when it does not exist
// yet; showScript then keeps it.
func stubScript(tb *terminalTab, answer func(proto.Request) opsResult) *[]proto.Request {
	if tb.scriptPane == nil {
		tb.scriptPane = &scriptPane{}
	}
	st := tb.scriptPane.state()
	st.host = tb.host
	seen := &[]proto.Request{}
	st.hooks = &opsHooks{call: func(_ context.Context, req proto.Request) opsResult {
		*seen = append(*seen, req)
		if answer == nil {
			return opsResult{}
		}
		return answer(req)
	}}
	return seen
}

// opsAnswerFacts answers the collection script with the golden output and every
// other command with ok, the way a live host would.
func opsAnswerFacts(req proto.Request) opsResult {
	if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
		return opsResult{stdout: opsFactsGolden}
	}
	return opsResult{stdout: "ok\n"}
}

// opsSetField sets one form field on the pane.
func opsSetField(st *scriptState, name, value string) bool {
	for i := range st.fields {
		if st.fields[i].name == name {
			st.fields[i].value = value
			return true
		}
	}
	return false
}

// scriptViewer renders one tab's 脚本 pane on its own, the way terminalPane embeds
// it in the window.
func scriptViewer(a *App, tb *terminalTab) func(*ui.Context) {
	return func(c *ui.Context) {
		a.scriptView(c, a.applyTheme(c), tb)
	}
}

// opsExactLabel reports whether a label with exactly this text is drawn.
func opsExactLabel(tt *ui.Tester, want string) bool {
	for _, txt := range tt.Texts() {
		if txt == want {
			return true
		}
	}
	return false
}

// scriptTestApp opens the session's 脚本 pane on prod with a canned host answer.
func scriptTestApp(t *testing.T, answer func(proto.Request) opsResult) (*App, *terminalTab, *scriptState, *[]proto.Request) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, answer)
	a.showScript(tb)
	return a, tb, tb.scriptPane.state(), seen
}

// libraryApp opens the 脚本库 window with a temp home.
func libraryApp(t *testing.T) (*App, *opsState) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.openOps()
	return a, a.ops
}

// ── entry A: the title bar's 脚本库 window ──────────────────────────────────

// The title bar's 脚本库 button opens the library window: a plain button on the
// menu row, with no status dot and no right-click conclusion menu (those spoke
// for a host, and the library acts on none). The library shows no host selector
// and no run button, and the session toolbar has gained the 脚本 pane.
func TestTitleBarScriptLibraryOpensAndNeverRuns(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.showTerminal(tb)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	// 脚本库 is a page, not a button on the menu row any more (design #109
	// D2): it appears nowhere until a page tab carries it, and it opens from
	// the new-tab menu's 页面 submenu.
	n := 0
	for _, txt := range tt.Texts() {
		if txt == tr("脚本库") {
			n++
		}
	}
	if n != 0 {
		t.Fatalf("脚本库 appears %d times before any page is open, want 0: %v", n, tt.Texts())
	}
	// The session toolbar carries the 脚本 pane button beside the five modes.
	for _, mode := range []string{"终端", "文件", "转发", "详情", "容器", "系统", "脚本"} {
		if _, ok := tt.Find(mode); !ok {
			t.Fatalf("the session toolbar lost %q: %v", mode, tt.Texts())
		}
	}
	// No status dot on the button and no right-click menu: both were removed
	// with the host split.
	if _, ok := tt.Find("主机状态"); ok {
		t.Fatalf("the title bar still paints the ops status dot: %v", tt.Texts())
	}

	// 新建标签 → 页面 → 脚本库 opens the library page and leaves the tab on its
	// terminal.
	if err := tt.Click("新建标签"); err != nil {
		t.Fatalf("click 新建标签: %v", err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("脚本库")); err != nil {
		t.Fatalf("choose 页面 → 脚本库: %v", err)
	}
	tt.Frame()
	if a.ops == nil || !a.ops.open {
		t.Fatal("clicking the title bar 脚本库 button did not open the page")
	}
	if a.activePage != pageOps || !a.pageOpen(pageOps) {
		t.Fatalf("the 脚本库 page is not in front as a tab: active=%q pages=%v", a.activePage, a.pages)
	}
	if tb.mode() != modeTerminal {
		t.Fatalf("the click switched the tab to %v: 脚本库 is not a tab pane", tb.mode())
	}

	// The library has no host selector, no collection and no run button: only
	// the maintenance actions.
	lib := ui.NewTester(a.opsWindowView, 1200, 900)
	lib.Frame()
	for _, banned := range []string{"体检", "只读采集事实", "导出报告…", "运行脚本", "试运行（dry-run）", "真实运行", "确认执行", "立即执行"} {
		if lib.HasText(banned) {
			t.Fatalf("the 脚本库 window offers %q, which it must not: %v", banned, lib.Texts())
		}
	}
	for _, want := range []string{"脚本库", "新建自定义流程", "新建自定义策略包", "导入 JSON", "全部", "搜索脚本"} {
		if !lib.HasText(want) {
			t.Fatalf("the 脚本库 window is missing %q: %v", want, lib.Texts())
		}
	}
	// No 概览 / 巡检 / 整改 / 场景 tabs any more.
	for _, gone := range []string{"概览", "整改", "场景"} {
		if lib.HasText(gone) {
			t.Fatalf("the old tab %q is still there: %v", gone, lib.Texts())
		}
	}

	// The other panes keep working and never close the library window.
	for name, show := range map[string]func(*terminalTab){
		"monitor":  a.showMonitor,
		"forward":  a.showForward,
		"files":    a.showFiles,
		"terminal": a.showTerminal,
	} {
		show(tb)
		if a.ops == nil || !a.ops.open {
			t.Fatalf("show%s closed the library window", name)
		}
	}
}

// The library opens without any remote session, and a local shell tab still
// offers no 脚本 pane: the pane acts on a remote host.
func TestScriptLibraryOpensWithoutARemoteSession(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	sh := localshell.Shell{Key: "cmd", Label: "命令提示符 (cmd)"}
	lt := &terminalTab{
		id: 1, host: sh.Label, label: sh.Label, status: tabLive,
		forwardPane: newForwardPane(), localShell: &sh,
	}
	a.tabs = []*terminalTab{lt}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if err := tt.Click("新建标签"); err != nil {
		t.Fatalf("click 新建标签 from a local shell tab: %v", err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("脚本库")); err != nil {
		t.Fatalf("choose 页面 → 脚本库: %v", err)
	}
	tt.Frame()
	if a.ops == nil || !a.ops.open {
		t.Fatalf("library window state = %+v, want open", a.ops)
	}
	// A local shell has no remote panes: no 脚本 button, showScript is inert.
	if _, ok := tt.Find("脚本"); ok {
		t.Fatalf("the local tab's toolbar offers 脚本: %v", tt.Texts())
	}
	a.showScript(lt)
	if lt.mode() != modeTerminal {
		t.Fatalf("showScript switched a local tab to %v", lt.mode())
	}
}

// Ctrl+Shift+6 opens the 脚本库 window (it took the sixth slot of the digits).
func TestScriptLibraryShortcutOpensIt(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.showTerminal(tb)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	press(tt, ui.Ctrl|ui.Shift, ui.Key6)
	if a.ops == nil || !a.ops.open {
		t.Fatal("Ctrl+Shift+6 did not open the 脚本库 window")
	}
	if tb.mode() != modeTerminal {
		t.Fatalf("Ctrl+Shift+6 switched the tab to %v", tb.mode())
	}
}

// The old host-scoped entries are gone: the server manager row has no 运维…
// action, and a session tab's right-click menu has no 对这台主机运维… item.
func TestNoHostScopedOpsEntries(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	a.activeTab = 0
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	if tt.HasText("运维…") || tt.HasText("运维 prod") {
		t.Fatalf("the server manager still offers a host-scoped ops action: %v", tt.Texts())
	}
	vt := ui.NewTester(a.view, 1000, 700)
	vt.Frame()
	if err := vt.RightClick("prod"); err != nil {
		t.Fatal(err)
	}
	vt.Frame()
	if vt.HasText("对这台主机运维…") {
		t.Fatalf("the tab menu still offers 对这台主机运维…: %v", vt.Texts())
	}
	if !vt.HasText("新会话（复制标签）") || !vt.HasText("断开") {
		t.Fatalf("the tab menu lost its other items: %v", vt.Texts())
	}
}

// ── entry B: the 脚本库 window's catalogue ─────────────────────────────────

// The library lists every script of this machine — the packs, profiles and
// runbooks, built-in and custom — named by its own title, with its category,
// source, size and AI badge, and the *-post re-checks and the duplicate profile
// are no items of their own.
func TestScriptLibraryListsTheBuiltInScripts(t *testing.T) {
	a, op := libraryApp(t)
	_ = a
	want := []struct{ id, title, kind, category string }{
		{"cve-baseline", "漏洞基线：已装包版本对照漏洞清单", opsSceneKindPack, checks.CategoryVuln},
		{"dengbao-l3", "等保 2.0 三级 · 主机与 OpenSSH 基线", opsSceneKindPack, checks.CategoryCompliance},
		{"net-firewall", "端口与防火墙放行巡检", opsSceneKindPack, checks.CategoryPatrol},
		{"ssh-baseline", "OpenSSH 与基础主机基线", opsSceneKindPack, checks.CategoryPatrol},
		{"account-rotate", "账户轮换：停用默认/临时账户的口令（单机）", opsSceneKindRunbook, checks.CategoryAccount},
		{"cve-remediate", "CVE 修复：升级 OpenSSL / OpenSSH 并 reload sshd（单机）", opsSceneKindRunbook, checks.CategoryVuln},
		{"openssh-upgrade", "OpenSSH 升级与复检（单机）", opsSceneKindRunbook, checks.CategoryUpgrade},
		{"ssh-hardening", "OpenSSH 加固（单机）", opsSceneKindRunbook, checks.CategoryHardening},
	}
	if len(op.scripts) != len(want) {
		t.Fatalf("%d scripts, want %d: %+v", len(op.scripts), len(want), op.scripts)
	}
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	tt.Frame()
	badges := 0
	for _, txt := range tt.Texts() {
		if txt == tr("内置") {
			badges++
		}
	}
	if badges != len(want) {
		t.Fatalf("%d 内置 badges, want one per script (%d)", badges, len(want))
	}
	for _, w := range want {
		sc, ok := op.sceneByID(w.id)
		if !ok {
			t.Fatalf("script %q is not in the catalogue: %+v", w.id, op.scripts)
		}
		if sc.title != w.title || sc.kind != w.kind || sc.category != w.category {
			t.Errorf("script %q = %+v, want title %q kind %q category %q", w.id, sc, w.title, w.kind, w.category)
		}
		if sc.source != opsSceneSourceBuiltin {
			t.Errorf("script %q source = %q, want built-in", w.id, sc.source)
		}
		if _, ok := tt.Find(sc.titleText()); !ok {
			t.Fatalf("script %q is not on the window: %v", w.id, tt.Texts())
		}
		if enCatalog[sc.title] == "" || enCatalog[sc.descText()] == "" {
			t.Errorf("script %q has no English text for its title or description", w.id)
		}
		if !tt.HasText(sc.descText()) {
			t.Fatalf("script %q does not show its description: %q", w.id, sc.descText())
		}
		if !tt.HasText(tr(sc.category)) {
			t.Fatalf("script %q does not show its category %q", w.id, tr(sc.category))
		}
		if !tt.HasText(sc.itemsText()) {
			t.Fatalf("script %q does not show its size %q", w.id, sc.itemsText())
		}
	}
	// The *-post packs are closing re-checks, not items of their own.
	if _, ok := op.sceneByID("ssh-hardening-post"); ok {
		t.Error("a *-post pack is listed as a script")
	}
}

// The category chips and the search box narrow the list; clearing brings
// everything back.
func TestScriptLibraryFilterAndSearch(t *testing.T) {
	a, op := libraryApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 1600)
	tt.Frame()

	a.opsSetCat(checks.CategoryHardening)
	tt.Frame()
	if !tt.HasText("OpenSSH 加固（单机）") {
		t.Fatalf("the 加固 filter lost its runbook: %v", tt.Texts())
	}
	if tt.HasText("漏洞基线：已装包版本对照漏洞清单") {
		t.Fatalf("the 加固 filter kept a 漏洞 pack: %v", tt.Texts())
	}
	a.opsSetCat("")
	op.sceneQuery = "防火墙"
	tt.Frame()
	if !tt.HasText("端口与防火墙放行巡检") {
		t.Fatalf("searching 防火墙 did not keep its pack: %v", tt.Texts())
	}
	if tt.HasText("OpenSSH 加固（单机）") {
		t.Fatalf("searching 防火墙 kept an unrelated script: %v", tt.Texts())
	}
	if len(op.visibleScenes("", op.sceneQuery)) != 1 {
		t.Fatalf("visible = %d, want 1", len(op.visibleScenes("", op.sceneQuery)))
	}
	op.sceneQuery = ""
	a.opsSetCat("")
	tt.Frame()
	if len(op.visibleScenes("", "")) != len(op.scripts) {
		t.Fatalf("clearing the filters left %d of %d", len(op.visibleScenes("", "")), len(op.scripts))
	}
}

// ── terminology ────────────────────────────────────────────────────────────

// No user-visible string of the script subsystem says 场景 or 运维 any more: the
// two entries are 脚本 (the session pane) and 脚本库 (the library window).
func TestScriptTerminologyHasNoSceneOrOps(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	for _, file := range []string{"ops.go", "ops_bench.go", "ops_view.go", "ops_library.go", "ops_fix.go", "ops_trends.go", "script.go", "script_view.go", "script_fix.go", "runbook.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			key := m[1]
			if strings.Contains(key, "场景") || strings.Contains(key, "运维") {
				t.Errorf("%s: user-visible string %q still says 场景 / 运维", file, key)
			}
		}
	}
	// The rendered windows agree: no 场景 in the library or the pane, and the
	// pane is titled 脚本.
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 900)
	tt.Frame()
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "场景") {
			t.Fatalf("the 脚本 pane still says 场景: %q", txt)
		}
	}
	if st.kind != opsSceneKindPack {
		t.Fatalf("kind = %q", st.kind)
	}
	lib := ui.NewTester(a.opsWindowView, 1200, 900)
	lib.Frame()
	for _, txt := range lib.Texts() {
		if strings.Contains(txt, "场景") || strings.Contains(txt, "运维") {
			t.Fatalf("the 脚本库 window still says 场景 / 运维: %q", txt)
		}
	}
}

// ── English coverage ───────────────────────────────────────────────────────

// Every tr("…") literal in the script subsystem and runbook.go has an English
// entry, the tables the view translates by variable are covered too, and no
// lang file contradicts another.
func TestOpsLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	for _, file := range []string{"ops.go", "ops_bench.go", "ops_view.go", "ops_library.go", "ops_fix.go", "ops_trends.go", "script.go", "script_view.go", "script_fix.go", "runbook.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		keys := re.FindAllStringSubmatch(string(src), -1)
		if len(keys) == 0 {
			t.Fatalf("no tr() literal found in %s; the scan is broken", file)
		}
		for _, m := range keys {
			if enCatalog[m[1]] == "" {
				t.Errorf("%s: missing English text for tr(%q)", file, m[1])
			}
		}
	}
	// The keys the views pass through tr() as a variable (the script list,
	// the flow stages, the filters, the action groups and names, the field
	// labels and hints, the plan wording) cannot be found by the scan, so
	// they are walked from the tables themselves.
	need := []string{"脚本库", "脚本", "直接做", "选择脚本", "确认真实运行：", "确认", "运行脚本", "查看事实"}
	need = append(need, opsStageNames...)
	need = append(need, scriptRunbookStageNames...)
	for _, f := range opsCheckFilters {
		need = append(need, f.label)
	}
	need = append(need, opsSafeGroupOrder...)
	for _, m := range opsSafeMetas {
		need = append(need, m.Group, m.Name)
	}
	for _, f := range opsFieldTexts {
		need = append(need, f.Label, f.Hint)
	}
	for _, r := range opsRemedyRules {
		need = append(need, r.what, r.rollback)
	}
	// The script list: every item's own title, category and description, the
	// built-in fallbacks and the source markers, plus the AI badges.
	opsHome(t)
	c := &opsCatalogue{runbooks: runbook.List()}
	c.load()
	for _, sc := range c.scripts {
		need = append(need, sc.title, sc.category)
		if sc.desc != "" {
			need = append(need, sc.desc)
		}
	}

	need = append(need, slices.Collect(maps.Values(opsSceneCategoryDefaults))...)
	need = append(need, slices.Collect(maps.Values(opsSceneDescDefaults))...)
	need = append(need, "内置", "自定义", "工作区", "内置·只读", "工作区·只读")
	need = append(need, "AI 可执行", "仅人处理", "需人确认")
	need = append(need, checks.Categories...)
	for _, zh := range need {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}

	// A lang file only adds keys the shared catalog does not already have,
	// and never contradicts another one: two different English texts for one
	// key would silently lose to whichever init() ran first.
	entryRe := regexp.MustCompile(`"((?:[^"\\]|\\.)*)":\s+"((?:[^"\\]|\\.)*)"`)
	for _, ownFile := range []string{"lang_ops_bench.go", "lang_ops_scenario.go", "lang_ops_library.go", "lang_script.go"} {
		ownSrc, err := os.ReadFile(ownFile)
		if err != nil {
			t.Fatalf("read %s: %v", ownFile, err)
		}
		own := map[string]string{}
		for _, m := range entryRe.FindAllStringSubmatch(string(ownSrc), -1) {
			own[m[1]] = m[2]
		}
		if len(own) == 0 {
			t.Fatalf("no entry found in %s; the scan is broken", ownFile)
		}
		others, err := filepath.Glob("lang*.go")
		if err != nil {
			t.Fatalf("glob lang*.go: %v", err)
		}
		for _, f := range others {
			if f == ownFile || strings.HasSuffix(f, "_test.go") {
				continue
			}
			text, rerr := os.ReadFile(f)
			if rerr != nil {
				t.Fatalf("read %s: %v", f, rerr)
			}
			for _, m := range entryRe.FindAllStringSubmatch(string(text), -1) {
				if en, ok := own[m[1]]; ok && en != m[2] {
					t.Errorf("%s translates %q as %q, but %s already says %q", ownFile, m[1], en, f, m[2])
				}
			}
		}
	}
}

// The English 脚本库 window shows no Chinese of its own.
func TestScriptLibraryEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	opsHome(t)
	work := t.TempDir()
	t.Chdir(work)
	tb := opsTab()
	a := opsApp(tb)
	a.openOps()
	setLanguage("en")
	a.ops.load()
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English 脚本库 leaked Chinese: %q", text)
		}
	}
	for _, want := range []string{
		"Script library", "All", "Built in", "Import JSON",
		"Compliance", "Hardening", "Vulnerability",
		"New custom policy pack", "OpenSSH hardening (single host)",
		"CVE fix: upgrade OpenSSL / OpenSSH and reload sshd (single host)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English 脚本库 is missing %q: %v", want, tt.Texts())
		}
	}
	// The item's 查看完整定义 opens the definition in English too; the pack's
	// own check titles are document content and stay as authored.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	for _, want := range []string{"Check", "Raw JSON", "Copy as custom", "Export JSON", "13 checks", "Built in · read-only"} {
		if !tt.HasText(want) && !strings.Contains(strings.Join(tt.Texts(), "|"), want) {
			t.Fatalf("English detail is missing %q: %v", want, tt.Texts())
		}
	}
}

// The English session 脚本 pane shows no Chinese of its own, in every state:
// empty, picker, assessment findings, safe flow and runbook flow. Fixtures are
// ASCII so only the pane's chrome is measured.
func TestScriptPaneEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	setLanguage("en")
	st := tb.scriptPane.state()
	st.load()
	st.loadSafeList()

	check := func(where string, h int) {
		t.Helper()
		tt := ui.NewTester(scriptViewer(a, tb), 1200, h)
		tt.Frame()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("%s leaked Chinese: %q", where, text)
			}
		}
	}
	check("empty pane", 900)

	// The picker: fixtures are built-in scripts; their titles are content and
	// carry English entries, so nothing of the chrome may be Chinese.
	st.pickOpen = true
	check("picker", 1400)
	st.pickOpen = false
	st.directOpen = true
	check("direct", 1400)
	st.directOpen = false

	// An assessment result with ASCII findings.
	snap := facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		OS:            facts.OSFact{ID: "ubuntu", VersionID: "24.04", Kernel: "6.8.0-45-generic", Arch: "x86_64"},
		SSHd:          facts.SSHdFact{Version: "OpenSSH_9.6p1", ConfigTestRC: 0},
		Reboot:        facts.RebootFact{Required: true},
		Users:         facts.UsersFact{EmptyPassword: []string{}, SudoNopasswd: []string{"deploy"}},
		Net:           facts.NetFact{Listening: []string{"tcp 0.0.0.0:22"}},
	}
	st.facts = &snap
	st.factsAt = snap.CollectedAt
	counts := checks.Counts{Pass: 3, Fail: 1}
	st.kind, st.sel = opsSceneKindPack, "ssh-baseline"
	st.target, st.findingsFor = "ssh-baseline", "ssh-baseline"
	st.counts = &counts
	st.findings = []checks.Finding{
		{ID: "ssh.no-root-login", Title: "No root login", Result: checks.Fail, Evidence: `sshd.effective.permitrootlogin = "yes"`},
		{ID: "ssh.config-valid", Title: "Config valid", Result: checks.Pass, Evidence: "sshd -t ok"},
		{ID: "ssh.no-password-auth", Title: "No password auth", Result: checks.Warn, Evidence: "warn"},
		{ID: "ssh.pkg", Title: "Package", Result: checks.Skip, Evidence: "skipped"},
	}
	check("assessment", 1800)
	// 查看事实 opens the facts block in English too.
	st.showFacts = true
	check("facts", 2200)
	st.showFacts = false

	// The runbook preview and the run panel.
	rb := runbook.Runbook{ID: "rb-en", Title: "Runbook en", Description: "Two steps", Steps: []runbook.Step{
		{Name: "collect", Facts: []string{"os"}},
		{Name: "write", Safe: "ssh_safe_write"},
	}}
	st.kind, st.sel = opsSceneKindRunbook, "rb-en"
	st.rbSel, st.rb = "rb-en", &rb
	st.rbPanel = newRunbookPanel()
	st.rbPanel.setReport(runbook.Report{
		Runbook: "rb-en", Host: "prod", Result: runbook.ResultOK, Rollback: runbook.RollbackNone,
		Steps: []runbook.StepReport{
			{Index: 0, Name: "collect", Kind: runbook.KindFacts, State: runbook.StateOK},
			{Index: 1, Name: "write", Kind: runbook.KindSafe, Safe: "ssh_safe_write", State: runbook.StateDryRun, DryRun: true},
		},
	})
	check("runbook", 1800)
	st.rb = nil
	st.rbPanel = nil
	st.kind, st.sel = "", ""

	// The safe flow: the wrapper's Chinese description is kernel content, so
	// only the pane's own words are checked here.
	st.kind, st.sel = "safe", "ssh_safe_write"
	st.safeSel = "ssh_safe_write"
	st.fields = []opsField{{name: "path", kind: "string", required: true, desc: "remote file"}}
	st.plan = &safeops.Spec{
		Tool: "ssh_safe_write", Plan: []string{"write /etc/motd"},
		Backup: "/var/backups/motd", Rollback: "cp -a /var/backups/motd /etc/motd",
		Guard: "true", Real: "echo hi", Dry: "echo dry",
	}
	st.planOut = "guard ok"
	st.guardDone = true
	st.planArgs = opsArgsKey(st.fields, "prod", false, true)
	st.safeOut = "wrote /etc/motd"
	st.safeApproval = "approved"
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()
	for _, want := range []string{
		"Plan (Plan)", "Prepare to run", "What changes", "Impact", "How to roll back",
		"Read-only pre-check (guard)", "Read-only pre-check passed: nothing blocks the run",
		"Result", "Approval", "approved", "wrote /etc/motd",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English safe view is missing %q: %v", want, tt.Texts())
		}
	}
	st.awaitConfirm = true
	tt.Frame()
	if !tt.HasText("Cancel") || !tt.HasText("Run \"write /etc/motd\" on prod (10.0.0.5)?") {
		t.Fatalf("the English confirm strip is incomplete: %v", tt.Texts())
	}
}

// ── helpers shared with the other ops tests ────────────────────────────────

// writeSceneFile writes one fixture file, creating its directory.
func writeSceneFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// opsManifest decodes one exported JSON document for assertions.
func opsManifest(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s is not JSON: %v", path, err)
	}
	return out
}
