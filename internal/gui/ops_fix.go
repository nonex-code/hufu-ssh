package gui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The full definition of a script (its every step, check, args and raw JSON)
// and the custom-runbook JSON editor: the views the 脚本库 window's detail
// panel reads, and the runbook preview in the 脚本 pane renders through the
// very same functions, so a definition cannot drift from what a run sends.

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

// opsRunbookDetail is the full definition of the runbook the 脚本 pane is
// showing.
func opsRunbookDetail(c *ui.Context, t *ui.Theme, st *scriptState) {
	if st == nil {
		return
	}
	opsRunbookDetailFor(c, t, st.rb)
}

// opsRunbookDetailFor is the full definition of one runbook: every step's kind,
// target, args (pretty JSON) and what would really run — the script
// safeops.Plan builds for a safe step, the check pack's checks or the facts
// sections — then on_failure and the raw JSON. The 脚本库 window's detail
// panel and the 脚本 pane's preview both render through it, so a definition
// cannot drift from the one the run is planned from.
func opsRunbookDetailFor(c *ui.Context, t *ui.Theme, rb *runbook.Runbook) {
	if rb == nil {
		return
	}
	ui.Divider(c)
	for i, s := range rb.Steps {
		s := s
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, opsRunbookLine(i, s)).FontSize(fontSmall).Bold()
			opsRunbookStepDetail(c, t, s)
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
func opsRunbookStepDetail(c *ui.Context, t *ui.Theme, s runbook.Step) {
	switch s.Kind() {
	case runbook.KindSafe:
		opsRunbookArgs(c, t, s.Args)
		opsRunbookSafeScript(c, t, s)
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
// executes, and the backup/rollback the tool promises. The plan and both
// scripts come from runbook.PlanStep / runbook.StepScript — the very functions
// runbook.Executor.runSafeStep calls — so the preview cannot drift from what
// the run sends to the daemon. The host is a placeholder: the preview is a
// definition view, not a plan for one concrete host.
func opsRunbookSafeScript(c *ui.Context, t *ui.Theme, s runbook.Step) {
	const host = "host"
	dry, derr := runbook.PlanStep(s, host, true)
	real, rerr := runbook.PlanStep(s, host, false)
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
		for _, line := range strings.Split(runbook.StepScript(dry), "\n") {
			opsRunbookCode(c, line)
		}
	}
	if real != nil {
		ui.Text(c, tr("真实运行会执行的脚本")).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
		for _, line := range strings.Split(runbook.StepScript(real), "\n") {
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
