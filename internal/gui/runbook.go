package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The runbook panel is a read-only step list for one runbook run (plan-3
// §2.6 block 1). It deliberately reuses what the window already has instead of
// adding a widget: the step cards follow the same collapsed-card language as
// aiToolCardView (icon + name + duration, then fields), and the approval
// dialog is the existing approvalView, untouched.
//
// There is no "approve the whole runbook" button: every changing step is an
// ordinary exec carrying proto.RequireApproval, so the daemon asks once per
// step and a human answers each one. Recording an AI session into a runbook is
// not part of this batch (plan-3 §4.3).
//
// Wiring the panel into a tab needs a line in app.go; the model, the card and
// the step text below are complete on their own and covered by
// runbook_test.go. The English of these tr() keys lives in lang_ops.go with the
// rest of the ops pane (issue #14), which is where the panel is wired in.

// runbookCard is the open/closed state of one step card.
type runbookCard struct {
	open bool
}

// runbookPanel is the view state of one runbook run.
type runbookPanel struct {
	report runbook.Report
	cards  []runbookCard
	// live holds per-step states pushed while the run is in progress; the
	// finished report replaces them.
	live map[int]string
}

func newRunbookPanel() *runbookPanel {
	return &runbookPanel{live: map[int]string{}}
}

// setReport stores the finished report and keeps one card per step.
func (p *runbookPanel) setReport(rep runbook.Report) {
	p.report = rep
	p.live = map[int]string{}
	p.cards = make([]runbookCard, len(rep.Steps))
	// A failed check is the reason a run stopped, so open every failed step.
	for i, sr := range rep.Steps {
		p.cards[i].open = sr.State == runbook.StateFailed
	}
}

// setStepState updates one step while the run is still going.
func (p *runbookPanel) setStepState(index int, state string) {
	if p.live == nil {
		p.live = map[int]string{}
	}
	p.live[index] = state
}

// runbookStepKindLabel is the human label of a step kind.
func runbookStepKindLabel(kind string) string {
	switch kind {
	case runbook.KindSafe:
		return tr("安全动作")
	case runbook.KindCheck:
		return tr("合规检查")
	case runbook.KindFacts:
		return tr("事实采集")
	}
	return kind
}

// runbookStepTitle is the card header: index, kind and what it acts on.
func runbookStepTitle(sr runbook.StepReport) string {
	target := sr.Safe
	if sr.Kind == runbook.KindCheck {
		target = sr.Check
	}
	if sr.Name != "" {
		return fmt.Sprintf("%d · %s", sr.Index+1, sr.Name)
	}
	if target == "" {
		return fmt.Sprintf("%d · %s", sr.Index+1, runbookStepKindLabel(sr.Kind))
	}
	return fmt.Sprintf("%d · %s · %s", sr.Index+1, runbookStepKindLabel(sr.Kind), target)
}

// runbookStepStatus maps a step state to the card icon name and colour role.
// The colours are the same three the AI tool cards use.
func runbookStepStatus(state string) (status, iconName string) {
	switch state {
	case runbook.StateFailed:
		return "error", "x"
	case runbook.StateDryRun:
		return "dry", "pencil"
	case runbook.StateOK:
		return "done", "check"
	case runbook.StateRunning:
		return "running", "refresh"
	}
	return "idle", "server"
}

// runbookStepArgs is the "参数" field: what the step would do.
func runbookStepArgs(sr runbook.StepReport) string {
	var b strings.Builder
	if sr.DryRun {
		b.WriteString(tr("dry-run：只跑只读 guard，不改主机") + "\n")
	}
	switch sr.Kind {
	case runbook.KindSafe:
		for _, line := range sr.Plan {
			b.WriteString("· " + line + "\n")
		}
	case runbook.KindCheck:
		b.WriteString(tr("策略包") + ": " + sr.Check)
	}
	return strings.TrimRight(b.String(), "\n")
}

// runbookStepResult is the "结果" field: the guard/real output, the findings
// of a check step, and the backup/rollback facts a human needs to undo it.
func runbookStepResult(sr runbook.StepReport) string {
	var parts []string
	if out := strings.TrimSpace(sr.Output); out != "" {
		parts = append(parts, out)
	}
	if sr.Counts != nil {
		parts = append(parts, fmt.Sprintf(tr("通过 %d / 失败 %d / 警告 %d / 跳过 %d"),
			sr.Counts.Pass, sr.Counts.Fail, sr.Counts.Warn, sr.Counts.Skip))
	}
	for _, f := range sr.Findings {
		if f.Result == "PASS" {
			continue
		}
		line := fmt.Sprintf("%s %s", f.Result, f.ID)
		if f.Evidence != "" {
			line += " — " + f.Evidence
		}
		parts = append(parts, line)
	}
	if sr.BackupPath != "" {
		parts = append(parts, tr("备份")+": "+sr.BackupPath)
	} else if sr.Backup != "" {
		parts = append(parts, tr("备份")+": "+sr.Backup)
	}
	if sr.Rollback != "" {
		parts = append(parts, tr("回滚")+": "+sr.Rollback)
	}
	switch sr.RollbackState {
	case runbook.RollbackStepDone:
		parts = append(parts, tr("已自动回滚"))
	case runbook.RollbackStepFailed:
		parts = append(parts, tr("回滚失败，需要人工处理"))
	case runbook.RollbackStepManual:
		parts = append(parts, tr("需要人工回滚（未自动执行）"))
	}
	if sr.Err != "" {
		parts = append(parts, tr("错误")+": "+sr.Err)
	}
	return strings.Join(parts, "\n")
}

// runbookFooter is the one-line summary of the whole run: result, rollback
// status and the audit label. Rollback is one of none|partial|failed|manual,
// so the window never has to guess whether something is still left to undo.
func runbookFooter(rep runbook.Report) string {
	result := rep.Result
	if result == "" {
		// The skeleton a run starts from has no result yet.
		result = tr("运行中")
	}
	parts := []string{tr("结果") + ": " + result}
	if rep.DryRun {
		parts = append(parts, tr("dry-run"))
	}
	parts = append(parts, tr("回滚")+": "+string(rep.Rollback))
	if rep.RunID != "" {
		parts = append(parts, tr("运行 ID")+": "+rep.RunID)
	}
	return strings.Join(parts, " · ")
}

// view renders the step cards. It reuses the AI tool card structure (collapsed
// by default, header toggles the fields) and adds nothing new to the window.
func (p *runbookPanel) view(c *ui.Context, t *ui.Theme, key string) {
	if len(p.report.Steps) == 0 && p.report.Runbook == "" {
		ui.Text(c, tr("还没有 runbook 运行记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	ui.Column(c).Gap(gapSmall).Children(func() {
		ui.Text(c, runbookFooter(p.report)).FontSize(fontMicro).TextColor(t.TextMuted)
		for i := range p.report.Steps {
			sr := p.report.Steps[i]
			state := sr.State
			if live, ok := p.live[sr.Index]; ok {
				state = live
			}
			if i >= len(p.cards) {
				p.cards = append(p.cards, runbookCard{})
			}
			card := &p.cards[i]
			status, statusIcon := runbookStepStatus(state)
			statusColor := t.TextMuted
			switch status {
			case "done":
				statusColor = t.Success
			case "error":
				statusColor = t.Danger
			}
			chevron := "chevron-right"
			if card.open {
				chevron = "chevron-down"
			}
			ui.Column(c).Background(t.SurfaceHover).Border(1, t.Border).
				Radius(radiusTab).Children(func() {
				head := ui.ButtonBase(c.Key(fmt.Sprintf("%s:step:%d", key, sr.Index))).
					Label(runbookStepTitle(sr)).Tooltip(runbookStepTitle(sr)).Padding(9, 10)
				head.Children(func() {
					ui.Row(c).FillWidth().Justify(ui.Start).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
						ui.Icon(c, icon(chevron)).Size(12, 12).TextColor(t.TextMuted)
						ui.Icon(c, icon(statusIcon)).Size(iconSize, iconSize).TextColor(statusColor)
						ui.Text(c, runbookStepTitle(sr)).Font(mono).FontSize(fontSmall).Bold().TextColor(t.Text)
						ui.Spacer(c)
						if sr.DurationMs > 0 {
							ui.Text(c, fmt.Sprintf("%dms", sr.DurationMs)).FontSize(fontMicro).TextColor(t.TextMuted)
						}
					})
				})
				if head.Hovered() {
					head.Background(t.SurfacePressed)
				}
				if head.Clicked() {
					card.open = !card.open
				}
				if card.open {
					ui.Column(c).Padding(9, 10).Gap(6).BorderWidth(1, 0, 0, 0).
						BorderColor(t.Border).Children(func() {
						if args := runbookStepArgs(sr); args != "" {
							aiToolField(c, t, tr("参数"), args)
						}
						if result := runbookStepResult(sr); result != "" {
							aiToolField(c, t, tr("结果"), result)
						}
						if runbookStepArgs(sr) == "" && runbookStepResult(sr) == "" {
							ui.Text(c, tr("暂无详情")).FontSize(fontMicro).TextColor(t.TextMuted)
						}
					})
				}
			})
		}
	})
}
