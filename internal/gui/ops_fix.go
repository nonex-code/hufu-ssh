package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// 整改 page (issue #41 E): the single remediation flow over the safe actions and
// the runbooks. The four-part layout is unchanged — 计划 → 只读预检 → 确认 →
// 执行 → 复检 — but it is written for a human: the stage bar says where the
// flow stands, the plan says in three Chinese paragraphs what changes, what it
// interrupts and how to roll back, the pre-check leads with its verdict, and
// the confirm strip is pinned at the bottom of the window (opsConfirmBar).
// Nothing here re-implements a kernel: every request still goes through
// opsSafePlan / opsSafeExecute / opsRunbookStart with source=gui and
// RequireApproval for a changing run.

// opsStageNames are the five stages of the remediation flow.
var opsStageNames = []string{"计划", "只读预检", "确认", "执行", "复检"}

// opsSafeStage is where the flow currently stands: 0 计划, 1 只读预检, 2 确认,
// 3 执行, 4 复检.
func opsSafeStage(op *opsState) int {
	switch {
	case op.plan == nil:
		return 0
	case !op.safeAt.IsZero():
		return 4
	case op.awaitConfirm:
		return 2
	case !op.guardDone:
		return 1
	case op.busy:
		return 3
	}
	return 2
}

// opsStageBar is the stage strip at the top of the page: the current stage is
// highlighted, the finished ones carry a check mark.
func (a *App) opsStageBar(c *ui.Context, t *ui.Theme, op *opsState) {
	cur := opsSafeStage(op)
	marks := []string{"①", "②", "③", "④", "⑤"}
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
		for i, name := range opsStageNames {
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
			if i < len(opsStageNames)-1 {
				ui.Text(c, "→").FontSize(fontMicro).TextColor(t.TextMuted)
			}
		}
	})
}

// opsFixView draws the whole 整改 page: the stage bar, the suggestions from the
// last check run, every action grouped by purpose, the selected action's
// form → plan → 只读预检 → result, and the runbooks.
func (a *App) opsFixView(c *ui.Context, t *ui.Theme, op *opsState) {
	// A form edited after Plan invalidates the plan it was built from.
	a.opsSafeDropStalePlan()
	a.opsStageBar(c, t, op)
	a.opsFixSuggestions(c, t, op)
	a.opsFixActions(c, t, op)
	if op.safeSel != "" {
		a.opsSafeFormView(c, t, op)
		a.opsSafePlanView(c, t, op)
		a.opsPrecheckView(c, t, op)
		a.opsSafeResultView(c, t, op)
	}
	a.opsRunbookSection(c, t, op)
}

// opsFixSuggestions is the top half: the failed findings mapped to the action
// or runbook that fixes them, each with 会改什么 / 怎么回滚 and 预览 (which only
// runs read-only work).
func (a *App) opsFixSuggestions(c *ui.Context, t *ui.Theme, op *opsState) {
	sugs := a.opsSuggestions(op)
	opsCard(c, t, tr("针对这次巡检的建议"), func() {
		if len(sugs) == 0 {
			hint := tr("这份巡检没有需要整改的失败项。")
			if op.counts == nil && len(op.currentFindings()) == 0 {
				hint = tr("先体检一次，这里会列出失败项对应的修法。")
			}
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		for _, s := range sugs {
			s := s
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, s.FindingTitle+" → "+s.Title).FontSize(fontSmall).Bold().SingleLine().Shrink(1)
					ui.Spacer(c)
					opsRowAction(c, t, "ops:fix:preview:"+s.Kind+":"+s.Target, tr("预览"),
						tr("预览")+"："+s.Title, func() { a.opsApplySuggestion(s) })
				})
				ui.Text(c, tr("会改什么：")+s.What).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.Text(c, tr("怎么回滚：")+s.Rollback).FontSize(fontMicro).TextColor(t.TextMuted)
			})
		}
	})
}

// opsFixActions is the lower half: every safe wrapper by purpose, Chinese name
// first and the wrapper id as the small subtitle.
func (a *App) opsFixActions(c *ui.Context, t *ui.Theme, op *opsState) {
	if len(op.safeList) == 0 {
		ui.Text(c, tr("没有可用的安全动作")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, tr("所有动作"), func() {
		for _, group := range opsSafeGroupOrder {
			var names []string
			for _, n := range op.safeList {
				if opsSafeGroupKey(n.Name) == group {
					names = append(names, n.Name)
				}
			}
			if len(names) == 0 {
				continue
			}
			ui.Text(c, tr(group)).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				for _, name := range names {
					name := name
					opsPickChip(c, t, "ops:safe:"+name, opsSafeDisplayName(name), name,
						op.safeSel == name, func() { a.opsSelectSafe(name) })
				}
			})
		}
	})
}

// opsFieldLabelW is the label column of the form.
const opsFieldLabelW = 120

// opsSafeFormView is the selected action: Chinese field labels with hints and
// required stars, and the two buttons that build the plan and arm the run.
func (a *App) opsSafeFormView(c *ui.Context, t *ui.Theme, op *opsState) {
	desc, _ := safeops.Describe(op.safeSel)
	opsCard(c, t, "", func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, opsSafeDisplayName(op.safeSel)).FontSize(fontCard).Bold()
			ui.Text(c, op.safeSel).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		if desc != "" {
			ui.Text(c, desc).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		for i := range op.fields {
			f := &op.fields[i]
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
							Placeholder(opsFieldHint(*f)).Grow(1)
					}
				})
				if hint := opsFieldHint(*f); hint != "" && f.kind != "boolean" && len(f.enum) == 0 {
					ui.Text(c, hint).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				}
			})
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:safe:plan", tr("计划（Plan）"), func() { a.opsSafePlan() })
			if opsRealScript(op.plan) != "" && !op.awaitConfirm {
				opsButton(c, t, "ops:safe:ask", tr("准备执行"), func() { a.opsSafeAskReal() })
			}
		})
	})
}

// opsFixWhat is the 会改什么 sentence of the plan: the Chinese action name and
// the target it changes.
func opsFixWhat(op *opsState) string {
	return opsSafeDisplayName(op.safeSel) + " · " + opsActionSummary(op.safeSel, op.fields, op.plan)
}

// opsSafePlanView is 计划（Plan）: 会改什么 / 影响 / 怎么回滚 in three Chinese
// sentences, with the raw plan lines folded under 技术细节.
func (a *App) opsSafePlanView(c *ui.Context, t *ui.Theme, op *opsState) {
	if op.plan == nil {
		return
	}
	opsCard(c, t, tr("计划（Plan）"), func() {
		ui.Text(c, tr("会改什么")+"："+opsFixWhat(op)).FontSize(fontSmall)
		ui.Text(c, tr("影响")+"："+opsActionImpact(op.safeSel, op.fields)).FontSize(fontSmall)
		ui.Text(c, tr("怎么回滚")+"："+opsActionRollback(op.plan)).FontSize(fontSmall)
		opsButton(c, t, "ops:safe:detailplan", tr("技术细节"), func() { op.detailPlan = !op.detailPlan })
		if !op.detailPlan {
			return
		}
		if len(op.plan.Plan) == 0 {
			ui.Text(c, tr("（没有计划说明）")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		for _, line := range op.plan.Plan {
			ui.Text(c, "· "+line).Font(mono).FontSize(fontMicro).SingleLine()
		}
		if op.plan.Backup != "" {
			ui.Text(c, tr("备份")+"："+op.plan.Backup).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		if op.plan.Rollback != "" {
			ui.Text(c, tr("回滚")+"："+op.plan.Rollback).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
	})
}

// opsPrecheckView is 只读预检（guard）: the verdict first, the raw guard output
// folded under 原始输出.
func (a *App) opsPrecheckView(c *ui.Context, t *ui.Theme, op *opsState) {
	if op.plan == nil {
		return
	}
	verdict, col := tr("还没有跑只读预检"), t.TextMuted
	switch {
	case op.planErr != "":
		verdict, col = tr("只读预检不通过：")+op.planErr, t.Danger
	case !op.guardDone:
		if op.busy {
			verdict = tr("只读预检运行中…")
		}
	case strings.TrimSpace(op.planOut) != "":
		verdict, col = tr("只读预检通过：没有阻塞项"), t.Success
	default:
		verdict, col = tr("只读预检通过：这个动作没有只读 guard"), t.Success
	}
	opsCard(c, t, tr("只读预检（guard）"), func() {
		ui.Text(c, verdict).FontSize(fontSmall).Bold().TextColor(col)
		if strings.TrimSpace(op.planOut) == "" {
			return
		}
		opsButton(c, t, "ops:safe:detailpre", tr("原始输出"), func() { op.detailPrecheck = !op.detailPrecheck })
		if !op.detailPrecheck {
			return
		}
		for _, line := range opsLines(op.planOut, 40) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
		}
	})
}

// opsSafeResultView is the result card: a one-line conclusion, the first 12
// lines with 展开全部, and 体检一次 which reruns the same pack and marks what
// changed.
func (a *App) opsSafeResultView(c *ui.Context, t *ui.Theme, op *opsState) {
	if op.safeAt.IsZero() && op.safeOut == "" && op.safeApproval == "" {
		return
	}
	opsCard(c, t, tr("执行结果"), func() {
		concl, col := tr("执行完成"), t.Success
		if op.err != "" {
			concl, col = tr("执行失败：")+op.err, t.Danger
		}
		ui.Text(c, concl).FontSize(fontSmall).Bold().TextColor(col)
		if op.safeApproval != "" {
			ui.Text(c, tr("审批")+"："+op.safeApproval).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(op.safeOut) == "" {
			ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
		} else {
			lines := opsLines(op.safeOut, 12)
			if op.expandResult {
				lines = opsAllLines(op.safeOut, 200)
			}
			for _, line := range lines {
				ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
			}
			if opsLineCount(op.safeOut) > 12 {
				label := tr("展开全部")
				if op.expandResult {
					label = tr("收起")
				}
				opsButton(c, t, "ops:safe:expand", label, func() { op.expandResult = !op.expandResult })
			}
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "ops:safe:recheck", tr("体检一次"), func() { a.opsRecheck() })
		})
		if op.recheck != nil {
			ui.Text(c, fmt.Sprintf(tr("复检结果：%s · %s"), opsCountsText(op.recheck.Counts), shortAgo(op.recheck.At))).
				FontSize(fontSmall).TextColor(t.TextMuted)
			if len(op.recheck.Changed) == 0 {
				ui.Text(c, tr("检查项结果没有变化。")).FontSize(fontMicro).TextColor(t.TextMuted)
			}
			for _, ch := range op.recheck.Changed {
				ui.Text(c, "✓ "+ch).FontSize(fontMicro).TextColor(t.Success).SingleLine()
			}
		}
	})
}

// opsRunbookSection is 处置流程（Runbook）: Chinese name + one sentence + step
// count + the 只读 / 会改主机 marker, then the selected runbook's preview, its
// 试运行（dry-run） / 真实运行 buttons, the live progress and the finished report
// (the runbook panel's own capabilities, unchanged).
func (a *App) opsRunbookSection(c *ui.Context, t *ui.Theme, op *opsState) {
	if len(op.runbooks) == 0 {
		ui.Text(c, tr("没有可用的处置流程（Runbook）")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	op.loadRunbookInfo()
	opsCard(c, t, tr("处置流程（Runbook）"), func() {
		for _, e := range op.runbooks {
			e := e
			info := op.runbookInfo(e.ID)
			btn := ui.ButtonBase(c.Key("ops:rb:"+e.ID)).Label(tr(info.Title)).
				Tooltip(tr(info.Title)+" · "+e.ID).
				Grow(1).Padding(10, 4).Radius(radiusTab).
				Background(t.Surface).Border(1, t.Border)
			if op.rbSel == e.ID {
				btn.Background(t.SurfacePressed).BorderColor(t.Accent)
			} else if btn.Hovered() {
				btn.Background(t.SurfaceHover)
			}
			btn.Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tr(info.Title)).FontSize(fontSmall).SingleLine().Shrink(1)
						ui.Text(c, fmt.Sprintf(tr("%d 步"), info.Steps)).FontSize(fontMicro).TextColor(t.TextMuted)
						marker, col := tr("只读"), t.Success
						if info.Changes {
							marker, col = tr("会改主机"), t.Warning
						}
						opsPill(c, t, marker, col)
						ui.Spacer(c)
						ui.Text(c, e.ID).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
					})
					if info.Desc != "" {
						ui.Text(c, tr(info.Desc)).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
					}
				})
			})
			if btn.Clicked() && op.rbSel != e.ID {
				a.opsSelectRunbook(e.ID)
			}
		}
	})
	if op.rb == nil {
		ui.Text(c, tr("选一个处置流程（Runbook）预览它的步骤，先试运行（dry-run）再决定是否真跑。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	info := op.runbookInfo(op.rbSel)
	opsCard(c, t, tr(info.Title), func() {
		if op.rb.Description != "" {
			ui.Text(c, tr(op.rb.Description)).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		// The preview lists the steps until a run exists: after that the
		// report cards say the same thing with each step's state.
		if op.rbPanel == nil {
			for i, s := range op.rb.Steps {
				ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).SingleLine()
			}
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:rb:dry", tr("试运行（dry-run）"), func() { a.opsRunbookStart(true) })
			opsButton(c, t, "ops:rb:real", tr("真实运行"), func() { a.opsRunbookAskReal() })
		})
	})
	if op.rbPanel == nil {
		ui.Text(c, tr("还没有处置流程运行记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	op.rbPanel.view(c, t, "ops:rb")
}
