package gui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The 命令策略 page (#962): the global shell command policy. It used to be a
// row of the settings window that only showed the two lists and told the reader
// to run `hufu-ssh config edit`; it is a page of its own now, opened from the
// title bar with a shield, and it is editable: the built-in policies are check
// boxes and the user's own rules can be added and removed. Every change goes
// through ag.UpdateConfig, so the daemon enforces it on the next command and
// the vault is re-encrypted on the way out.
//
// The page paints no background of its own: like every other page it sits in
// the main window's content area, whose column carries the page color (and the
// photograph of a picture theme).

// policyUIState is the page's own form state: the 添加规则 inputs, which list
// the rule goes to, and the last failure. Main thread only.
type policyUIState struct {
	cmd  string // 命令
	arg  string // 参数
	path string // 路径
	mode int    // 0 = 阻止, 1 = 审阅
	err  string // the last save failure, shown at the top of the page
}

// openPolicy shows the 命令策略 page, a tab of the main window (pages.go): a
// second click only brings the open tab to the front.
func (a *App) openPolicy() {
	a.policyUI.err = ""
	a.openPage(pagePolicy)
}

// policyEdit applies one change to the stored policy and puts the outcome on
// the page: a rule the config refuses (an empty one, say) must not look saved.
// The change is computed on a copy of the catalogue snapshot and sent as one
// config_edit (policy_save, or policy_delete when nothing is left to store):
// the policy lives in the vault with the server now, not in this process.
func (a *App) policyEdit(fn func(cfg *config.Config) error) {
	base := a.config()
	if base == nil {
		a.policyUI.err = tr("agent 未就绪")
		a.invalidatePage(pagePolicy)
		return
	}
	work := &config.Config{Defaults: base.Defaults}
	work.Defaults.Policy = clonePolicy(base.Defaults.Policy)
	if err := fn(work); err != nil {
		a.policyUI.err = tr("保存失败：") + err.Error()
		a.invalidatePage(pagePolicy)
		return
	}
	edit := proto.ConfigEdit{Action: proto.ConfigPolicySave}
	if work.Defaults.Policy == nil {
		edit.Action = proto.ConfigPolicyDelete
	} else {
		data, err := policyData(work.Defaults.Policy)
		if err != nil {
			a.policyUI.err = tr("保存失败：") + err.Error()
			a.invalidatePage(pagePolicy)
			return
		}
		edit.Data = data
	}
	if err := a.configEdit(edit); err != nil {
		a.policyUI.err = tr("保存失败：") + err.Error()
		a.invalidatePage(pagePolicy)
		return
	}
	a.policyUI.err = ""
	a.invalidatePage(pagePolicy)
}

// clonePolicy copies a policy so an edit computed on it never changes the
// snapshot the pages are drawing from.
func clonePolicy(p *config.Policy) *config.Policy {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Enabled = append([]string(nil), p.Enabled...)
	cp.Block = append([]config.PolicyRule(nil), p.Block...)
	cp.Review = append([]config.PolicyRule(nil), p.Review...)
	return &cp
}

// policyData renders a policy as the JSON payload of policy_save. Every rule
// carries cmd, arg and path explicitly (even when empty): the server decodes
// the payload onto the live policy, and a field an older rule had set would
// otherwise survive in the rule that replaced it at the same index (arg and
// path are omitempty, so a plain marshal drops the empty ones).
func policyData(p *config.Policy) (json.RawMessage, error) {
	rules := func(list []config.PolicyRule) []map[string]string {
		out := make([]map[string]string, 0, len(list))
		for _, r := range list {
			out = append(out, map[string]string{"cmd": r.Cmd, "arg": r.Arg, "path": r.Path})
		}
		return out
	}
	doc := map[string]any{
		"enabled": p.Enabled,
		"block":   rules(p.Block),
		"review":  rules(p.Review),
	}
	return json.Marshal(doc)
}

// policyNow is the policy the page draws: nil when there is none, which is the
// default set of built-in policies on and no rule of the user's.
func (a *App) policyNow() *config.Policy {
	cfg := a.config()
	if cfg == nil {
		return nil
	}
	return cfg.Defaults.Policy
}

// policyOf is cfg.Defaults.Policy, created on first edit so a callback never
// has to nil-check it. A fresh one has Enabled == nil, which means "the default
// set": adding a rule never changes which built-in policies are on.
func policyOf(cfg *config.Config) *config.Policy {
	if cfg.Defaults.Policy == nil {
		cfg.Defaults.Policy = &config.Policy{}
	}
	return cfg.Defaults.Policy
}

// policyEnabledList writes a set of enabled built-in ids in catalogue order, as
// an explicit, non-nil list: nil would mean "the default set" again, so an
// empty selection has to stay an empty list.
func policyEnabledList(set map[string]bool) []string {
	out := []string{}
	for _, bp := range config.BuiltinPolicies() {
		if set[bp.ID] {
			out = append(out, bp.ID)
		}
	}
	return out
}

// setBuiltin turns one built-in policy on or off. Enabled == nil means the
// default set, so the first toggle writes the set in force right now as an
// explicit list and then changes the one box: flipping one check box must never
// flip the others.
func (a *App) setBuiltin(id string, on bool) {
	cfg := a.config()
	if cfg == nil {
		a.policyUI.err = tr("agent 未就绪")
		a.invalidatePage(pagePolicy)
		return
	}
	set := map[string]bool{}
	for _, v := range cfg.Defaults.Policy.EnabledPolicyIDs() {
		set[v] = true
	}
	set[id] = on
	a.policyEdit(func(cfg *config.Config) error {
		policyOf(cfg).Enabled = policyEnabledList(set)
		return nil
	})
}

// resetBuiltin puts the built-in policies back on the default set: Enabled goes
// back to nil, which is what "default" means on disk. A policy left with no
// user rules is dropped altogether rather than stored empty.
func (a *App) resetBuiltin() {
	a.policyEdit(func(cfg *config.Config) error {
		p := policyOf(cfg)
		p.Enabled = nil
		if len(p.Block) == 0 && len(p.Review) == 0 {
			cfg.Defaults.Policy = nil
		}
		return nil
	})
}

// addPolicyRule appends the 添加规则 form's rule to the 阻止 or 审阅 list. A
// rule whose three fields are all empty is refused right here, without writing:
// it would match every command (the config's validate() refuses it too).
func (a *App) addPolicyRule() {
	st := &a.policyUI
	cmd, arg, path := strings.TrimSpace(st.cmd), strings.TrimSpace(st.arg), strings.TrimSpace(st.path)
	if cmd == "" && arg == "" && path == "" {
		st.err = tr("规则的命令、参数、路径不能全为空：空规则会匹配所有命令。")
		a.invalidatePage(pagePolicy)
		return
	}
	rule := config.PolicyRule{Cmd: cmd, Arg: arg, Path: path}
	review := st.mode == 1
	a.policyEdit(func(cfg *config.Config) error {
		p := policyOf(cfg)
		if review {
			p.Review = append(p.Review, rule)
		} else {
			p.Block = append(p.Block, rule)
		}
		return nil
	})
	if a.policyUI.err == "" {
		st.cmd, st.arg, st.path = "", "", ""
	}
}

// removePolicyRule drops one rule from the 阻止 or 审阅 list.
func (a *App) removePolicyRule(review bool, i int) {
	a.policyEdit(func(cfg *config.Config) error {
		p := policyOf(cfg)
		list := &p.Block
		if review {
			list = &p.Review
		}
		if i < 0 || i >= len(*list) {
			return nil
		}
		*list = append(append([]config.PolicyRule(nil), (*list)[:i]...), (*list)[i+1:]...)
		// Nothing left to store: the default set of built-ins is on again and
		// the user has no rules, so the policy goes away rather than staying
		// as an empty shell. An explicit Enabled list is a choice and stays.
		if len(p.Block) == 0 && len(p.Review) == 0 && p.Enabled == nil {
			cfg.Defaults.Policy = nil
		}
		return nil
	})
}

// policyRuleText is one rule in the short form the config writes: the fields
// that are set, joined by spaces. A rule with no command still reads as a rule
// — its empty command is written as * — so an argument-only rule cannot be
// mistaken for a command line.
func policyRuleText(r config.PolicyRule) string {
	parts := make([]string, 0, 3)
	switch {
	case r.Cmd != "":
		parts = append(parts, r.Cmd)
	case r.Arg != "" || r.Path != "":
		parts = append(parts, "*")
	}
	if r.Arg != "" {
		parts = append(parts, r.Arg)
	}
	if r.Path != "" {
		parts = append(parts, r.Path)
	}
	if len(parts) == 0 {
		return tr("（空规则）")
	}
	return strings.Join(parts, " ")
}

// policyRulesText is a built-in policy's rules on one line.
func policyRulesText(rules []config.PolicyRule) string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, policyRuleText(r))
	}
	return strings.Join(out, " · ")
}

// policyModeBadge is the block / review badge beside a policy: red for a
// command that is refused, amber for one a human has to confirm.
func policyModeBadge(c *ui.Context, t *ui.Theme, mode string) {
	label, color := tr("阻止"), t.Danger
	if mode == config.PolicyModeReview {
		label, color = tr("审阅"), t.Warning
	}
	serversBadge(c, t, label, color)
}

// policyView draws the 命令策略 page.
func (a *App) policyView(c *ui.Context) {
	t := a.applyTheme(c)
	st := &a.policyUI

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).Padding(24, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("shield")).Size(iconSize, iconSize).TextColor(t.TextMuted)
			ui.Text(c, tr("命令策略")).FontSize(fontPage).Bold()
			ui.Text(c, tr("AI 与脚本执行的每条 shell 命令都过这道闸；对象是所有主机。")).
				FontSize(fontSmall).TextColor(t.TextMuted).SingleLine().Shrink(1)
		})
		ui.Divider(c)
		if st.err != "" {
			ui.Row(c).Padding(gapSmall, 24).Children(func() {
				ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger)
			})
		}
		ui.Scroll(c).Grow(1).Padding(24).Gap(gapWide).Children(func() {
			a.policyBuiltinPane(c, t)
			a.policyCustomPane(c, t)
			a.policyAddPane(c, t)
			a.policySemanticsPane(c, t)
		})
	})
}

// policyBuiltinPane is the built-in catalogue, grouped as the config groups it:
// one check box per policy, its mode badge and the rule it fires on.
func (a *App) policyBuiltinPane(c *ui.Context, t *ui.Theme) {
	section(c, t, tr("内置策略"))
	if a.config() == nil {
		ui.Text(c, tr("请先解锁 vault")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	p := a.policyNow()
	on := map[string]bool{}
	for _, id := range p.EnabledPolicyIDs() {
		on[id] = true
	}
	catalogue := config.BuiltinPolicies()
	enabled := 0
	for _, bp := range catalogue {
		if on[bp.ID] {
			enabled++
		}
	}
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("勾上即生效；一个都没勾过时用默认集（只开删除破坏与磁盘类）。")).
			FontSize(fontSmall).TextColor(t.TextMuted).Grow(1).Shrink(1)
		ui.Textf(c, tr("已启用 %d / %d"), enabled, len(catalogue)).
			FontSize(fontSmall).TextColor(t.TextMuted)
		if ui.Button(c.Key("policy:reset"), tr("恢复默认")).
			Tooltip(tr("回到默认集：只开默认项，去掉改过的勾选")).Clicked() {
			a.resetBuiltin()
		}
	})

	// The catalogue is ordered by group, so the groups show up in its order.
	var groups []string
	byGroup := map[string][]config.BuiltinPolicy{}
	for _, bp := range catalogue {
		if _, ok := byGroup[bp.Group]; !ok {
			groups = append(groups, bp.Group)
		}
		byGroup[bp.Group] = append(byGroup[bp.Group], bp)
	}
	for _, g := range groups {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, tr(g)).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			for _, bp := range byGroup[g] {
				bp := bp
				checked := on[bp.ID]
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					if ui.Checkbox(c.Key("policy:builtin:"+bp.ID), &checked, tr(bp.Title)).Changed() {
						a.setBuiltin(bp.ID, checked)
					}
					policyModeBadge(c, t, bp.Mode)
					ui.Text(c, policyRulesText(bp.Rules)).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Shrink(1)
				})
			}
		})
	}
}

// policyCustomPane is the user's own rules: the block list and the review list,
// each rule with its ✕.
func (a *App) policyCustomPane(c *ui.Context, t *ui.Theme) {
	section(c, t, tr("自定义规则"))
	ui.Text(c, tr("你自己加的规则：阻止的直接拒绝，审阅的弹审批窗口让人确认。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
	if a.config() == nil {
		return
	}
	p := a.policyNow()
	var block, review []config.PolicyRule
	if p != nil {
		block, review = p.Block, p.Review
	}
	lists := []struct {
		review bool
		title  string
		rules  []config.PolicyRule
	}{
		{false, tr("阻止列表"), block},
		{true, tr("审阅列表"), review},
	}
	for _, l := range lists {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, l.title).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			if len(l.rules) == 0 {
				ui.Text(c, tr("（空）")).FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			for i, r := range l.rules {
				i, r, rv := i, r, l.review
				text := policyRuleText(r)
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, text).Font(mono).FontSize(fontSmall).Grow(1)
					label := tr("删除规则 ") + text
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("policy:del:%v:%d", rv, i))).
						Label(label).Tooltip(label).Width(22).Height(22).Radius(3)
					btn.Children(func() {
						ui.Icon(c, icon("x")).Size(10, 10).TextColor(t.TextMuted)
					})
					if btn.Hovered() {
						btn.Background(t.SurfacePressed)
					}
					if btn.Clicked() {
						a.removePolicyRule(rv, i)
					}
				})
			}
		})
	}
}

// policyAddPane is the form that adds one rule: the command, argument and path
// fields, which list it goes to, and 添加.
func (a *App) policyAddPane(c *ui.Context, t *ui.Theme) {
	section(c, t, tr("添加规则"))
	st := &a.policyUI
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("policy:add:cmd"), &st.cmd).
				Placeholder(tr("命令（如 rm，或 mkfs*）")).Grow(1).Height(controlH)
			ui.TextInput(c.Key("policy:add:arg"), &st.arg).
				Placeholder(tr("参数（子串，如 -rf）")).Grow(1).Height(controlH)
			ui.TextInput(c.Key("policy:add:path"), &st.path).
				Placeholder(tr("路径（前缀，如 /etc 或 =/）")).Grow(1).Height(controlH)
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Segmented(c.Key("policy:add:mode"), &st.mode, tr("阻止"), tr("审阅"))
			if ui.PrimaryButton(c.Key("policy:add:go"), tr("添加")).Height(controlH).Clicked() {
				a.addPolicyRule()
			}
			ui.Spacer(c)
		})
	})
	preview := config.PolicyRule{Cmd: strings.TrimSpace(st.cmd), Arg: strings.TrimSpace(st.arg), Path: strings.TrimSpace(st.path)}
	ui.Text(c, tr("将添加：")+policyRuleText(preview)).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Text(c, tr("三项可以只填一部分，但不能全空：空规则会匹配所有命令。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
}

// policySemanticsPane states what a rule matches and what happens to a command
// nothing matches: the same three forms shellast.Rule understands.
func (a *App) policySemanticsPane(c *ui.Context, t *ui.Theme) {
	section(c, t, tr("匹配语义"))
	for _, line := range []string{
		tr("命令精确匹配、参数子串、路径前缀；以 = 开头表示精确匹配（=/ 只匹配根目录），含 * 表示通配（* 不跨 /）。"),
		tr("一条规则里同时填了命令、参数、路径时，三项都要对上才算命中。"),
		tr("先看阻止列表再看审阅列表：命中的命令直接拒绝，或弹出审批窗口让人确认。"),
		tr("没命中的命令直接放行；含变量或子 shell 的动态命令一律转人工审阅。"),
	} {
		ui.Text(c, line).FontSize(fontSmall).TextColor(t.TextMuted)
	}
}
