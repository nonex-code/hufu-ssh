package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// policyAgentApp opens the 命令策略 page on a real (temp) vault, so the policy
// the page edits is the one it reads back.
func policyAgentApp(t *testing.T, edit func(cfg *config.Config) error) (*App, *agent.Agent) {
	t.Helper()
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if edit != nil {
		if err := ag.UpdateConfig(edit); err != nil {
			t.Fatal(err)
		}
	}
	a := readyApp()
	attachTestServer(t, a, ep)
	a.openPolicy()
	return a, ag
}

// TestPolicyPageMovedOutOfSettingsOntoTheTitleBar: 命令策略 left the settings
// window and opens from the menu row's shield button as a page tab of its own.
func TestPolicyPageMovedOutOfSettingsOntoTheTitleBar(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	// It is a page opened from the new-tab menu now: the menu row is the
	// window's title bar (design #109 D2).
	if err := tt.Click("新建标签"); err != nil {
		t.Fatalf("click 新建标签: %v", err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("命令策略")); err != nil {
		t.Fatalf("choose 页面 → 命令策略: %v", err)
	}
	tt.Frame()
	if a.activePage != pagePolicy || !a.pageOpen(pagePolicy) {
		t.Fatalf("命令策略 did not open as a page tab: active=%q pages=%v", a.activePage, a.pages)
	}
	// A second click is the singleton: still one tab, still in front.
	a.openPolicy()
	if len(a.pages) != 1 {
		t.Fatalf("opening 命令策略 twice made %v", a.pages)
	}

	if got := pageTitle(pagePolicy); got != tr("命令策略") {
		t.Fatalf("page title = %q", got)
	}
	if got := pageIcon(pagePolicy); got != "shield" {
		t.Fatalf("page icon = %q, want shield", got)
	}
	if _, ok := iconSet["shield"]; !ok {
		t.Fatal("the icon set has no shield")
	}

	// The settings window no longer carries a row for it.
	for _, it := range settingsItems {
		if it.key == "policy" {
			t.Fatalf("settingsItems still lists %q: %+v", it.key, settingsItems)
		}
	}
	a.openSettings()
	tt.Frame()
	if tt.HasText("AI 命令安全策略") {
		t.Fatalf("the settings window still shows the policy row: %v", tt.Texts())
	}
}

// TestPolicyBuiltinTogglesWriteAnExplicitList: a fresh vault has Enabled == nil,
// which means the default set; the first toggle has to write that set as an
// explicit list before flipping one box, and 恢复默认 puts nil back.
func TestPolicyBuiltinTogglesWriteAnExplicitList(t *testing.T) {
	a, ag := policyAgentApp(t, nil)
	if p := ag.Config().Defaults.Policy; p != nil && p.Enabled != nil {
		t.Fatalf("the fresh vault already has an enabled list: %+v", p)
	}
	tt := ui.NewTester(a.policyView, 1200, 1600)
	tt.Frame()

	// 擦除文件系统签名（wipefs） is on by default: unchecking it keeps the other
	// three default policies on and writes the set explicitly.
	if err := tt.Click("擦除文件系统签名（wipefs）"); err != nil {
		t.Fatalf("click wipefs: %v", err)
	}
	tt.Frame()
	p := ag.Config().Defaults.Policy
	if p == nil || p.Enabled == nil {
		t.Fatalf("the first toggle did not write an explicit list: %+v", p)
	}
	if got := p.EnabledPolicyIDs(); len(got) != 3 {
		t.Fatalf("after unchecking wipefs the enabled set = %v, want the other three", got)
	}
	for _, want := range []string{"rm-rf-root", "mkfs", "dd-write-device"} {
		if !containsString(p.Enabled, want) {
			t.Errorf("unchecking wipefs dropped %q as well: %v", want, p.Enabled)
		}
	}
	if containsString(p.Enabled, "wipefs") {
		t.Fatalf("wipefs is still enabled: %v", p.Enabled)
	}

	// Checking a policy that is off by default adds it to the same list.
	if err := tt.Click("放开文件权限（chmod -R 777）"); err != nil {
		t.Fatalf("click chmod: %v", err)
	}
	tt.Frame()
	if got := ag.Config().Defaults.Policy.EnabledPolicyIDs(); len(got) != 4 || !containsString(got, "chmod-777") {
		t.Fatalf("after checking chmod-777 the enabled set = %v", got)
	}

	// 恢复默认 puts Enabled back to nil (the default set) and, with no rules of
	// the user's, drops the policy altogether rather than storing it empty.
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatalf("click 恢复默认: %v", err)
	}
	tt.Frame()
	if p := ag.Config().Defaults.Policy; p != nil {
		t.Fatalf("恢复默认 left a policy behind: %+v", p)
	}
}

// TestPolicyAddRuleRefusesEmptyAndWritesTheRule: the form refuses an all-empty
// rule on the page (it would match every command), and a real one lands in the
// list the segmented control chose.
func TestPolicyAddRuleRefusesEmptyAndWritesTheRule(t *testing.T) {
	a, ag := policyAgentApp(t, nil)
	tt := ui.NewTester(a.policyView, 1200, 1600)
	tt.Frame()

	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click 添加: %v", err)
	}
	tt.Frame()
	if !tt.HasText("规则的命令、参数、路径不能全为空") {
		t.Fatalf("the empty rule was not refused on the page: %v", tt.Texts())
	}
	if p := ag.Config().Defaults.Policy; p != nil {
		t.Fatalf("an empty rule was written to the config: %+v", p)
	}

	// 阻止 (the default choice) appends to the block list.
	a.policyUI.cmd, a.policyUI.arg, a.policyUI.path = "chown", "-R", "/srv"
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click 添加: %v", err)
	}
	tt.Frame()
	p := ag.Config().Defaults.Policy
	if p == nil || len(p.Block) != 1 || p.Block[0] != (config.PolicyRule{Cmd: "chown", Arg: "-R", Path: "/srv"}) {
		t.Fatalf("the added rule is not in the block list: %+v", p)
	}
	if a.policyUI.cmd != "" || a.policyUI.arg != "" || a.policyUI.path != "" {
		t.Fatalf("the form kept its text after 添加: %+v", a.policyUI)
	}
	if !tt.HasText("chown -R /srv") {
		t.Fatalf("the rule is not on the page: %v", tt.Texts())
	}

	// 审阅 appends to the review list, leaving the block list alone.
	a.policyUI.mode = 1
	a.policyUI.cmd = "shred"
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click 添加 (审阅): %v", err)
	}
	tt.Frame()
	p = ag.Config().Defaults.Policy
	if p == nil || len(p.Review) != 1 || p.Review[0].Cmd != "shred" {
		t.Fatalf("the review rule is not in the review list: %+v", p)
	}
	if len(p.Block) != 1 {
		t.Fatalf("adding a review rule touched the block list: %+v", p.Block)
	}
}

// TestPolicyRuleDeleteRemovesIt: the ✕ of a rule removes that rule and writes
// the list back; deleting the last one leaves nothing to store.
func TestPolicyRuleDeleteRemovesIt(t *testing.T) {
	a, ag := policyAgentApp(t, func(cfg *config.Config) error {
		cfg.Defaults.Policy = &config.Policy{
			Block:  []config.PolicyRule{{Cmd: "chown", Arg: "-R", Path: "/srv"}, {Cmd: "shred"}},
			Review: []config.PolicyRule{{Arg: "TRUNCATE TABLE"}},
		}
		return nil
	})
	tt := ui.NewTester(a.policyView, 1200, 1600)
	tt.Frame()
	for _, want := range []string{"chown -R /srv", "shred", "* TRUNCATE TABLE"} {
		if !tt.HasText(want) {
			t.Fatalf("the stored rule %q is not on the page: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("删除规则 chown -R /srv"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	tt.Frame()
	p := ag.Config().Defaults.Policy
	if p == nil || len(p.Block) != 1 || p.Block[0].Cmd != "shred" {
		t.Fatalf("the block list after the delete is %+v", p)
	}
	if len(p.Review) != 1 || p.Review[0].Arg != "TRUNCATE TABLE" {
		t.Fatalf("deleting a block rule touched the review list: %+v", p.Review)
	}
	if tt.HasText("chown -R /srv") {
		t.Fatalf("the deleted rule is still on the page: %v", tt.Texts())
	}

	for _, label := range []string{"删除规则 shred", "删除规则 * TRUNCATE TABLE"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
	}
	if p := ag.Config().Defaults.Policy; p != nil {
		t.Fatalf("the empty policy is still stored: %+v", p)
	}
	if !tt.HasText("（空）") {
		t.Fatalf("the empty lists are not shown as empty: %v", tt.Texts())
	}
}

// TestPolicyPageShowsSemanticsAndEveryBuiltin: the page states what a rule
// matches and what happens to a command nothing matches, lists every built-in
// policy with its mode, and is fully translated.
func TestPolicyPageShowsSemanticsAndEveryBuiltin(t *testing.T) {
	a, _ := policyAgentApp(t, nil)
	tt := ui.NewTester(a.policyView, 1200, 1600)
	tt.Frame()
	for _, want := range []string{
		"命令策略", "内置策略", "自定义规则", "添加规则", "匹配语义",
		"删除破坏", "磁盘与文件系统", "关机重启", "权限与所有权", "远程访问自锁", "容器与数据库",
		"命令精确匹配、参数子串、路径前缀", "=/ 只匹配根目录", "* 不跨 /",
		"没命中的命令直接放行", "阻止列表", "审阅列表", "（空）", "恢复默认",
		"阻止", "审阅",
	} {
		if !tt.HasText(want) {
			t.Errorf("the policy page is missing %q", want)
		}
	}
	for _, bp := range config.BuiltinPolicies() {
		if !tt.HasText(bp.Title) {
			t.Errorf("the built-in policy %q (%s) is not on the page", bp.ID, bp.Title)
		}
	}

	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	setLanguage("en")
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English policy page leaked Chinese: %q", text)
		}
	}
	for _, want := range []string{"Command policy", "Built-in policies", "Block list", "Review list", "Restore defaults", "Add a rule"} {
		if !tt.HasText(want) {
			t.Errorf("the English policy page is missing %q: %v", want, tt.Texts())
		}
	}
}

// TestPolicyPageFitsANarrowWindow: the add form and the buttons stay inside
// the page at the narrowest page width.
func TestPolicyPageFitsANarrowWindow(t *testing.T) {
	a, _ := policyAgentApp(t, nil)
	tt := ui.NewTester(a.policyView, 820, 1500)
	tt.Frame()
	for _, label := range []string{"添加", "恢复默认", "命令策略"} {
		r, ok := tt.Find(label)
		if !ok || r.W == 0 || r.H == 0 || r.X < 0 || r.X+r.W > 820 {
			t.Fatalf("%q is not inside the window at 820 DIPs: %+v (found=%v)", label, r, ok)
		}
	}
}

// TestPolicyRuleTextSpellsARule: an argument-only rule still reads as a rule
// (its empty command is written as *), and the rule fields follow the short
// `cmd arg path` form the config writes.
func TestPolicyRuleTextSpellsARule(t *testing.T) {
	cases := []struct {
		rule config.PolicyRule
		want string
	}{
		{config.PolicyRule{Cmd: "rm", Arg: "-rf", Path: "=/"}, "rm -rf =/"},
		{config.PolicyRule{Cmd: "wipefs"}, "wipefs"},
		{config.PolicyRule{Arg: "DROP TABLE"}, "* DROP TABLE"},
		{config.PolicyRule{Path: "/etc"}, "* /etc"},
		{config.PolicyRule{}, "（空规则）"},
	}
	for _, c := range cases {
		if got := policyRuleText(c.rule); got != c.want {
			t.Errorf("policyRuleText(%+v) = %q, want %q", c.rule, got, c.want)
		}
	}
	if got := policyRulesText([]config.PolicyRule{{Cmd: "reboot"}, {Cmd: "halt"}}); !strings.Contains(got, "reboot") || !strings.Contains(got, "halt") {
		t.Errorf("policyRulesText = %q", got)
	}
}
