package gui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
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

// opsRunbookEditorH is the height of the custom-runbook JSON editor: enough
// for a runbook's whole definition to be read at a glance without pushing the
// rest of the page away.
const opsRunbookEditorH float32 = 180

// opsRunbookSourceLabel is the short list marker of where a runbook lives:
// built in (read-only), custom in ~/.hufu-ssh/runbooks, or the project level
// ./.hufu/runbooks (read-only too).
func opsRunbookSourceLabel(e runbook.Entry) string {
	switch {
	case runbook.IsBuiltin(e):
		return "内置"
	case runbook.InUserDir(e):
		return "自定义"
	}
	return "工作区"
}

// opsRunbookSourcePill is the source marker of the selected runbook's card.
func opsRunbookSourcePill(e runbook.Entry) string {
	switch {
	case runbook.IsBuiltin(e):
		return "内置·只读"
	case runbook.InUserDir(e):
		return "自定义"
	}
	return "工作区·只读"
}

// opsRunbookSourceTone is the pill colour: the writable user level is the
// green one, the read-only levels are muted.
func opsRunbookSourceTone(t *ui.Theme, e runbook.Entry) ui.Color {
	if runbook.InUserDir(e) {
		return t.Success
	}
	return t.TextMuted
}

// opsRunbookSection is 处置流程（Runbook）: the list (built-in and custom), the
// 新建自定义流程 editor, and the selected runbook's step summary, its full
// definition (查看完整定义), the 试运行（dry-run） / 真实运行 buttons,
// 复制为自定义 / 编辑 / 删除, the live progress and the finished report (the
// runbook panel's own capabilities, unchanged).
func (a *App) opsRunbookSection(c *ui.Context, t *ui.Theme, op *opsState) {
	op.loadRunbookInfo()
	opsCard(c, t, tr("处置流程（Runbook）"), func() {
		if len(op.runbooks) == 0 {
			ui.Text(c, tr("没有可用的处置流程（Runbook）")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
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
						opsPill(c, t, tr(opsRunbookSourceLabel(e)), opsRunbookSourceTone(t, e))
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
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "ops:rb:new", tr("新建自定义流程"), func() { a.opsRunbookNew() })
			ui.Text(c, tr("自定义流程保存在 ~/.hufu-ssh/runbooks，内置流程只读。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
		if op.rbMsg != "" {
			ui.Text(c, op.rbMsg).FontSize(fontSmall).TextColor(t.Success)
		}
		if op.rbErr != "" {
			ui.Text(c, op.rbErr).FontSize(fontSmall).TextColor(t.Danger)
		}
	})
	if op.rbEdit != nil {
		a.opsRunbookEditor(c, t, op)
	}
	if op.rb == nil {
		ui.Text(c, tr("选一个处置流程（Runbook）预览它的步骤，先试运行（dry-run）再决定是否真跑。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	info := op.runbookInfo(op.rbSel)
	entry, hasEntry := op.opsRunbookEntry(op.rbSel)
	editable := hasEntry && runbook.InUserDir(entry)
	opsCard(c, t, tr(info.Title), func() {
		if op.rb.Description != "" {
			ui.Text(c, tr(op.rb.Description)).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			if hasEntry {
				opsPill(c, t, tr(opsRunbookSourcePill(entry)), opsRunbookSourceTone(t, entry))
			}
			ui.Text(c, op.rbSel).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Spacer(c)
			label := tr("查看完整定义")
			if op.rbDetail {
				label = tr("收起完整定义")
			}
			opsButton(c, t, "ops:rb:detail", label, func() { op.rbDetail = !op.rbDetail })
		})
		// The preview lists the steps until a run exists: after that the
		// report cards say the same thing with each step's state. The full
		// definition stays reachable either way.
		if op.rbDetail {
			opsRunbookDetail(c, t, op)
		} else if op.rbPanel == nil {
			for i, s := range op.rb.Steps {
				ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).SingleLine()
			}
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:rb:dry", tr("试运行（dry-run）"), func() { a.opsRunbookStart(true) })
			opsButton(c, t, "ops:rb:real", tr("真实运行"), func() { a.opsRunbookAskReal() })
		})
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "ops:rb:copy", tr("复制为自定义"), func() { a.opsRunbookCopy() })
			if editable {
				opsButton(c, t, "ops:rb:edit", tr("编辑"), func() { a.opsRunbookEdit() })
				opsButton(c, t, "ops:rb:del", tr("删除"), func() { a.opsRunbookAskDelete() })
			}
		})
		if op.rbDel {
			ui.Text(c, fmt.Sprintf(tr("确认删除自定义流程 %s？删除后不能恢复。"), op.rbSel)).
				FontSize(fontSmall).Bold().TextColor(t.Warning)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				opsPrimary(c, t, "ops:rb:del:yes", tr("确认删除"), func() { a.opsRunbookDelete() })
				opsButton(c, t, "ops:rb:del:no", tr("取消"), func() { a.opsRunbookCancelDelete() })
			})
		}
	})
	if op.rbPanel == nil {
		ui.Text(c, tr("还没有处置流程运行记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	op.rbPanel.view(c, t, "ops:rb")
}

// opsRunbookEditor is the custom-runbook JSON editor: a multi-line input, the
// 校验并保存 / 关闭编辑器 buttons and the Chinese reason the last save was
// refused. Nothing is written until 校验并保存 accepted the document.
func (a *App) opsRunbookEditor(c *ui.Context, t *ui.Theme, op *opsState) {
	ed := op.rbEdit
	title := tr("新建自定义流程")
	switch ed.mode {
	case "copy":
		title = tr("复制为自定义流程")
	case "edit":
		title = tr("编辑自定义流程")
	}
	opsCard(c, t, title, func() {
		ui.Text(c, fmt.Sprintf(tr("写一份 runbook（schema %d）：每一步只能是 safe、check 或 facts 之一；保存前会先校验。"), runbook.Schema)).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextArea(c.Key("ops:rb:editor"), &ed.text).Height(opsRunbookEditorH)
		if ed.err != "" {
			ui.Text(c, ed.err).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:rb:editor:save", tr("校验并保存"), func() { a.opsRunbookSave() })
			opsButton(c, t, "ops:rb:editor:close", tr("关闭编辑器"), func() { a.opsRunbookEditorClose() })
			ui.Text(c, tr("保存到 ~/.hufu-ssh/runbooks/<id>.json；内置流程和仓库里的流程不会被改动。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
}

// opsRunbookDetail is the full definition of the selected runbook: every
// step's kind, target, args (pretty JSON) and what would really run — the
// script safeops.Plan builds for a safe step, the check pack's checks or the
// facts sections — then on_failure and the raw JSON.
func opsRunbookDetail(c *ui.Context, t *ui.Theme, op *opsState) {
	rb := op.rb
	if rb == nil {
		return
	}
	ui.Divider(c)
	for i, s := range rb.Steps {
		s := s
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).Bold()
			opsRunbookStepDetail(c, t, op, s)
		})
	}
	ui.Divider(c)
	ui.Text(c, tr("失败处理（on_failure）")+"："+opsRunbookOnFailure(rb.OnFailure)).FontSize(fontSmall)
	ui.Text(c, tr("原始 JSON")).FontSize(fontSmall).Bold()
	b, err := json.MarshalIndent(rb, "", "  ")
	if err != nil {
		ui.Text(c, err.Error()).FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		opsRunbookCode(c, line)
	}
}

// opsRunbookStepDetail is one step of the full definition, by kind.
func opsRunbookStepDetail(c *ui.Context, t *ui.Theme, op *opsState, s runbook.Step) {
	switch s.Kind() {
	case runbook.KindSafe:
		opsRunbookArgs(c, t, s.Args)
		opsRunbookSafeScript(c, t, op, s)
	case runbook.KindCheck:
		pack, err := checks.LoadPack(s.Check)
		if err != nil {
			ui.Text(c, fmt.Sprintf(tr("检查包打不开：%s"), err.Error())).FontSize(fontMicro).TextColor(t.Danger)
			return
		}
		ui.Text(c, tr("检查包")+"："+tr(pack.Title)).FontSize(fontMicro).TextColor(t.TextMuted)
		for _, ck := range pack.Checks {
			ui.Text(c, "· "+opsRunbookCheckLine(ck)).FontSize(fontMicro)
		}
	case runbook.KindFacts:
		ui.Text(c, tr("采集段")+"："+strings.Join(s.Facts, ", ")).FontSize(fontMicro)
		ui.Text(c, tr("采集命令")+"：facts.CollectCommand（"+tr("一次往返采集全部段")+"）").
			FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// opsRunbookCheckLine is one check item of a pack: the id and the title.
func opsRunbookCheckLine(ck checks.Check) string {
	switch {
	case ck.ID != "" && ck.Title != "":
		return ck.ID + " — " + tr(ck.Title)
	case ck.Title != "":
		return tr(ck.Title)
	}
	return ck.ID
}

// opsRunbookArgs is the 参数（args）block: pretty-printed JSON, or a note that
// the step takes none.
func opsRunbookArgs(c *ui.Context, t *ui.Theme, raw json.RawMessage) {
	if len(bytes.TrimSpace(raw)) == 0 {
		ui.Text(c, tr("没有参数")).FontSize(fontMicro).TextColor(t.TextMuted)
		return
	}
	ui.Text(c, tr("参数（args）")).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
	pretty, err := opsRunbookPrettyJSON(raw)
	if err != nil {
		ui.Text(c, string(raw)).Font(mono).FontSize(fontMicro)
		return
	}
	for _, line := range strings.Split(pretty, "\n") {
		opsRunbookCode(c, line)
	}
}

// opsRunbookPrettyJSON indents one args object for reading.
func opsRunbookPrettyJSON(raw json.RawMessage) (string, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(raw), "", "  "); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// opsRunbookSafeScript shows what a safe step would run: the plan lines, the
// script the dry run executes (the read-only guard), the script the real run
// executes, and the backup/rollback the tool promises. Both scripts come from
// safeops.Plan with the same host/dry_run/confirm merge runbook.execute.go
// uses (mergeStepArgs), so the preview and the run cannot drift apart.
func opsRunbookSafeScript(c *ui.Context, t *ui.Theme, op *opsState, s runbook.Step) {
	host := op.host
	if host == "" {
		host = "host"
	}
	dry, derr := opsRunbookSafeSpec(s, host, true)
	real, rerr := opsRunbookSafeSpec(s, host, false)
	if derr != nil && rerr != nil {
		ui.Text(c, fmt.Sprintf(tr("参数还不完整，生成不了计划：%s"), rerr.Error())).
			FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	if real != nil {
		for _, line := range real.Plan {
			ui.Text(c, "· "+line).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	}
	if dry != nil {
		ui.Text(c, tr("试运行会执行的脚本")).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
		for _, line := range strings.Split(opsRunbookScript(dry), "\n") {
			opsRunbookCode(c, line)
		}
	}
	if real != nil {
		ui.Text(c, tr("真实运行会执行的脚本")).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
		for _, line := range strings.Split(opsRunbookScript(real), "\n") {
			opsRunbookCode(c, line)
		}
		if real.Backup != "" {
			ui.Text(c, tr("备份")+"："+real.Backup).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if real.Rollback != "" {
			ui.Text(c, tr("回滚")+"："+real.Rollback).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	}
}

// opsRunbookSafeSpec plans one safe step the way the executor does: the step's
// args plus the run's host and the dry_run/confirm pair.
func opsRunbookSafeSpec(s runbook.Step, host string, dry bool) (*safeops.Spec, error) {
	m := map[string]any{}
	if len(s.Args) > 0 {
		if err := json.Unmarshal(s.Args, &m); err != nil {
			return nil, fmt.Errorf("args must be a JSON object: %w", err)
		}
	}
	m["host"] = host
	m["dry_run"] = dry
	m["confirm"] = !dry
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return safeops.Plan(s.Safe, raw)
}

// opsRunbookScript is the one script runbook.execute.go would hand the daemon
// for a planned safe step: the real script behind the Linux guard when the
// step executes, the read-only guard for a dry run, the plan echo otherwise.
func opsRunbookScript(spec *safeops.Spec) string {
	execute := spec.Confirm && !spec.DryRun
	script := spec.Dry
	switch {
	case execute:
		script = safeops.LinuxGuard + spec.Real
	case spec.Guard != "":
		script = safeops.LinuxGuard + spec.Guard
	}
	return script
}

// opsRunbookCode is one line of a script or JSON block: monospace and wrapped,
// so a long command is still read whole in a 900 pixel window.
func opsRunbookCode(c *ui.Context, line string) {
	ui.Text(c, line).Font(mono).FontSize(fontMicro)
}

// opsRunbookOnFailure says what happens when a step fails, in words.
func opsRunbookOnFailure(v string) string {
	switch v {
	case "":
		return tr("stop（默认：失败即停）")
	case runbook.OnFailureStop:
		return tr("stop（失败即停）")
	case runbook.OnFailureRollback:
		return tr("rollback（失败时回滚已执行的步骤）")
	}
	return v
}
