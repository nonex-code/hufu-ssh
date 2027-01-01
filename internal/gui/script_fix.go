package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// The two changing flows of the 脚本 pane: a single safe action (计划 →
// 只读预检 → 确认 → 执行 → 复检) and a runbook (预览 → 试运行 → 确认 → 真实运行
// → 报告). The stage bar says where the flow stands, the plan says in three
// Chinese paragraphs what changes, what it interrupts and how to roll back,
// the pre-check leads with its verdict, and the confirm strip is pinned at the
// bottom of the pane (scriptConfirmBar). Nothing here re-implements a kernel:
// every request still goes through scriptSafePlan / scriptSafeExecute /
// scriptRunbookStart with source=gui and RequireApproval for a changing run.

// opsStageNames are the five stages of a safe action's flow.
var opsStageNames = []string{"计划", "只读预检", "确认", "执行", "复检"}

// scriptRunbookStageNames are the five stages of a runbook's flow.
var scriptRunbookStageNames = []string{"预览", "试运行", "确认", "真实运行", "报告"}

// opsSafeStage is where the safe flow currently stands: 0 计划, 1 只读预检,
// 2 确认, 3 执行, 4 复检.
func opsSafeStage(st *scriptState) int {
	switch {
	case st.plan == nil:
		return 0
	case !st.safeAt.IsZero():
		return 4
	case st.awaitConfirm:
		return 2
	case !st.guardDone:
		return 1
	case st.busy:
		return 3
	}
	return 2
}

// scriptRunbookStage is where the runbook flow currently stands: 0 预览,
// 1 试运行, 2 确认, 3 真实运行, 4 报告.
func scriptRunbookStage(st *scriptState) int {
	switch {
	case st.rbPanel == nil:
		return 0
	case st.rbConfirm:
		return 2
	case st.rbRunning:
		if st.rbDry {
			return 1
		}
		return 3
	case st.rbDone:
		if st.rbDoneDry {
			return 2
		}
		return 4
	}
	return 1
}

// opsStageBar is the stage strip of a flow: the current stage is highlighted,
// the finished ones carry a check mark.
func opsStageBar(c *ui.Context, t *ui.Theme, names []string, cur int) {
	marks := []string{"①", "②", "③", "④", "⑤"}
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
		for i, name := range names {
			text := marks[i] + " " + tr(name)
			col := t.TextMuted
			done := false
			if i < cur {
				text = "✓ " + marks[i] + " " + tr(name)
				col = t.Success
				done = true
			} else if i == cur {
				col = t.Accent
			}
			el := ui.Text(c, text).FontSize(fontSmall).TextColor(col)
			if i == cur && !done {
				el = el.Bold()
			}
			if i < len(names)-1 {
				ui.Text(c, "→").FontSize(fontMicro).TextColor(t.TextMuted)
			}
		}
	})
}

// opsFieldLabelW is the label column of the form.
const opsFieldLabelW = 120

// scriptSafeFlow draws one safe action: its stage bar, the form → plan →
// 只读预检 → result.
func (a *App) scriptSafeFlow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	// A form edited after Plan invalidates the plan it was built from.
	a.scriptSafeDropStalePlan(tb)
	opsStageBar(c, t, opsStageNames, opsSafeStage(st))
	if st.safeSel == "" {
		opsEmpty(c, t, tr("先选择一个安全动作"),
			tr("按「直接做」挑一个 ssh_safe_* 安全动作：它先生成计划并跑只读预检，确认后才会改主机。"))
		scriptErrLine(c, t, st, scriptErrSafe)
		return
	}
	a.scriptSafeFormView(c, t, tb, st)
	a.scriptSafePlanView(c, t, st)
	a.scriptPrecheckView(c, t, st)
	a.scriptSafeResultView(c, t, tb, st)
}

// scriptSafeFormView is the selected action: Chinese field labels with hints
// and required stars, and the two buttons that build the plan and arm the run.
func (a *App) scriptSafeFormView(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	desc, _ := safeops.Describe(st.safeSel)
	opsCard(c, t, "", func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, opsSafeDisplayName(st.safeSel)).FontSize(fontCard).Bold()
			ui.Text(c, st.safeSel).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		if desc != "" {
			ui.Text(c, desc).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		for i := range st.fields {
			f := &st.fields[i]
			label := opsFieldLabel(*f)
			if f.required {
				label += " *"
			}
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, label).Width(opsFieldLabelW).FontSize(fontSmall).
						TextColor(t.TextMuted).SingleLine()
					switch {
					case f.kind == "boolean":
						text := tr("否")
						if strings.TrimSpace(f.value) == "true" {
							text = tr("是")
						}
						idx := i
						opsChip(c, t, "script:safe:bool:"+f.name, text, strings.TrimSpace(f.value) == "true", func() {
							if st.fields[idx].value == "true" {
								st.fields[idx].value = "false"
							} else {
								st.fields[idx].value = "true"
							}
						})
					case len(f.enum) > 0:
						idx := i
						opsChips(c, func() {
							for _, v := range f.enum {
								v := v
								opsChip(c, t, "script:safe:enum:"+f.name+":"+v, v, strings.TrimSpace(f.value) == v, func() {
									st.fields[idx].value = v
								})
							}
						})
					default:
						ui.TextInput(c.Key("script:safe:f:"+f.name), &f.value).
							Placeholder(opsFieldHint(*f)).Grow(1)
					}
				})
				if hint := opsFieldHint(*f); hint != "" && f.kind != "boolean" && len(f.enum) == 0 {
					ui.Text(c, hint).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				}
			})
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "script:safe:plan", tr("计划（Plan）"), func() { a.scriptSafePlan(tb) })
			if opsRealScript(st.plan) != "" && !st.awaitConfirm {
				opsButton(c, t, "script:safe:ask", tr("准备执行"), func() { a.scriptSafeAskReal(tb) })
			}
		})
		// The form's own errors (a missing argument, a plan built from other
		// arguments) are stated under the buttons of this very card.
		scriptErrLine(c, t, st, scriptErrSafe)
	})
}

// opsFixWhat is the 会改什么 sentence of the plan: the Chinese action name and
// the target it changes.
func opsFixWhat(st *scriptState) string {
	return opsSafeDisplayName(st.safeSel) + " · " + opsActionSummary(st.safeSel, st.fields, st.plan)
}

// scriptSafePlanView is 计划（Plan）: 会改什么 / 影响 / 怎么回滚 in three
// Chinese sentences, with the raw plan lines folded under 技术细节.
func (a *App) scriptSafePlanView(c *ui.Context, t *ui.Theme, st *scriptState) {
	if st.plan == nil {
		return
	}
	opsCard(c, t, tr("计划（Plan）"), func() {
		ui.Text(c, tr("会改什么")+"："+opsFixWhat(st)).FontSize(fontSmall)
		ui.Text(c, tr("影响")+"："+opsActionImpact(st.safeSel, st.fields)).FontSize(fontSmall)
		ui.Text(c, tr("怎么回滚")+"："+opsActionRollback(st.plan)).FontSize(fontSmall)
		opsButton(c, t, "script:safe:detailplan", tr("技术细节"), func() { st.detailPlan = !st.detailPlan })
		if !st.detailPlan {
			return
		}
		if len(st.plan.Plan) == 0 {
			ui.Text(c, tr("（没有计划说明）")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		for _, line := range st.plan.Plan {
			ui.Text(c, "· "+line).Font(mono).FontSize(fontMicro).SingleLine()
		}
		if st.plan.Backup != "" {
			ui.Text(c, tr("备份")+"："+st.plan.Backup).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		if st.plan.Rollback != "" {
			ui.Text(c, tr("回滚")+"："+st.plan.Rollback).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
	})
}

// scriptPrecheckView is 只读预检（guard）: the verdict first, the raw guard
// output folded under 原始输出.
func (a *App) scriptPrecheckView(c *ui.Context, t *ui.Theme, st *scriptState) {
	if st.plan == nil {
		return
	}
	verdict, col := tr("还没有跑只读预检"), t.TextMuted
	switch {
	case st.planErr != "":
		verdict, col = tr("只读预检不通过：")+st.planErr, t.Danger
	case !st.guardDone:
		if st.busy {
			verdict = tr("只读预检运行中…")
		}
	case strings.TrimSpace(st.planOut) != "":
		verdict, col = tr("只读预检通过：没有阻塞项"), t.Success
	default:
		verdict, col = tr("只读预检通过：这个动作没有只读 guard"), t.Success
	}
	opsCard(c, t, tr("只读预检（guard）"), func() {
		ui.Text(c, verdict).FontSize(fontSmall).Bold().TextColor(col)
		if strings.TrimSpace(st.planOut) == "" {
			return
		}
		opsButton(c, t, "script:safe:detailpre", tr("原始输出"), func() { st.detailPrecheck = !st.detailPrecheck })
		if !st.detailPrecheck {
			return
		}
		for _, line := range opsLines(st.planOut, 40) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
		}
	})
}

// scriptSafeResultView is the result card: a one-line conclusion, the first 12
// lines with 展开全部, and 体检一次 which reruns the same pack and marks what
// changed.
func (a *App) scriptSafeResultView(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	if st.safeAt.IsZero() && st.safeOut == "" && st.safeApproval == "" {
		return
	}
	opsCard(c, t, tr("执行结果"), func() {
		concl, col := tr("执行完成"), t.Success
		if st.err != "" {
			concl, col = tr("执行失败：")+st.err, t.Danger
		}
		ui.Text(c, concl).FontSize(fontSmall).Bold().TextColor(col)
		if st.safeApproval != "" {
			ui.Text(c, tr("审批")+"："+st.safeApproval).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(st.safeOut) == "" {
			ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
		} else {
			lines := opsLines(st.safeOut, 12)
			if st.expandResult {
				lines = opsAllLines(st.safeOut, 200)
			}
			for _, line := range lines {
				ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
			}
			if opsLineCount(st.safeOut) > 12 {
				label := tr("展开全部")
				if st.expandResult {
					label = tr("收起")
				}
				opsButton(c, t, "script:safe:expand", label, func() { st.expandResult = !st.expandResult })
			}
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "script:safe:recheck", tr("体检一次"), func() { a.scriptRecheck(tb) })
		})
		a.scriptRecheckView(c, t, st)
	})
}

// ── a runbook script: preview → dry run → confirm → real run → report ─────

// scriptRunbookFlow draws the selected runbook: its stage bar, the preview (or
// the full definition), the 试运行 / 真实运行 buttons and the live run panel.
func (a *App) scriptRunbookFlow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	opsStageBar(c, t, scriptRunbookStageNames, scriptRunbookStage(st))
	if st.rb == nil {
		ui.Text(c, tr("选一个处置流程（Runbook）预览它的步骤，先试运行（dry-run）再决定是否真跑。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		scriptErrLine(c, t, st, scriptErrRunbook)
		return
	}
	info := st.runbookInfo(st.rbSel)
	entry, hasEntry := st.opsRunbookEntry(st.rbSel)
	opsCard(c, t, tr(info.Title), func() {
		if st.rb.Description != "" {
			ui.Text(c, tr(st.rb.Description)).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			if hasEntry {
				opsPill(c, t, tr(opsRunbookSourcePill(entry)), opsRunbookSourceTone(t, entry))
			}
			marker, col := tr("只读"), t.Success
			if info.Changes {
				marker, col = tr("会改主机"), t.Warning
			}
			opsPill(c, t, marker, col)
			ui.Text(c, fmt.Sprintf(tr("%d 步"), info.Steps)).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, st.rbSel).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Spacer(c)
			label := tr("查看完整定义")
			if st.rbDetail {
				label = tr("收起完整定义")
			}
			opsButton(c, t, "script:rb:detail", label, func() { st.rbDetail = !st.rbDetail })
		})
		// The preview lists the steps until a run exists: after that the
		// report cards say the same thing with each step's state. The full
		// definition stays reachable either way.
		if st.rbDetail {
			opsRunbookDetail(c, t, st)
		} else if st.rbPanel == nil {
			for i, s := range st.rb.Steps {
				ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).SingleLine()
			}
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "script:rb:dry", tr("试运行（dry-run）"), func() { a.scriptRunbookStart(tb, true) })
			opsButton(c, t, "script:rb:real", tr("真实运行"), func() { a.scriptRunbookAskReal(tb) })
		})
		// A runbook that would not load or start says so under these buttons.
		scriptErrLine(c, t, st, scriptErrRunbook)
	})
	if st.rbPanel == nil {
		ui.Text(c, tr("还没有处置流程运行记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	st.rbPanel.view(c, t, "script:rb")
}
