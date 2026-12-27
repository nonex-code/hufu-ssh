package gui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The 脚本库 window's view: one page, the script library. It is maintenance
// only — the list of every script (built-in read-only, custom and workspace),
// the category filter and the search box, the expanded item's full definition,
// copying as custom, the JSON editors and import / export. No host selector,
// no collection and no run button: execution is the session tab's 脚本 pane.

// ── shared widgets ─────────────────────────────────────────────────────────

// opsCard is one rounded, bordered box on the window's background: the card
// the library and the 脚本 pane both read alike at 1200×900 and 900×600.
func opsCard(c *ui.Context, t *ui.Theme, title string, fn func()) {
	ui.Column(c).FillWidth().Background(t.SurfaceHover).Border(1, t.Border).
		Radius(radiusCard).Padding(gapMid).Gap(gapSmall).Children(func() {
		if title != "" {
			section(c, t, title)
		}
		fn()
	})
}

// opsTint is a pale wash of one role colour: the badge backgrounds.
func opsTint(col ui.Color, t *ui.Theme) ui.Color { return col.Mix(t.Background, 0.84) }

// opsButton is one text button of the library and the 脚本 pane. ButtonBase
// paints only its children and .Label() is the accessible name, so the label
// has to be a Text child through buttonText (issue #30: without it every
// button here was an empty box).
func opsButton(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	buttonText(c, el, label, t.Text)
	if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	if el.Clicked() {
		on()
	}
}

// opsPrimary is opsButton for the action a screen exists for (运行脚本,
// 确认执行): the accent background makes it the one thing the eye finds first.
func opsPrimary(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Accent)
	buttonText(c, el, label, t.AccentText)
	if el.Hovered() {
		el.Background(t.AccentHover)
	}
	if el.Clicked() {
		on()
	}
}

// opsChip is a selectable label (a filter, a boolean, an enum value): the
// chosen one carries the accent border and a pressed background.
func opsChip(c *ui.Context, t *ui.Theme, key, label string, active bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(10, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	color := t.TextMuted
	if active {
		el.Background(t.SurfacePressed).BorderColor(t.Accent)
		color = t.Text
	} else if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	buttonText(c, el, label, color)
	if el.Clicked() && !active {
		on()
	}
}

// opsPickChip is a selectable chip whose Chinese title is the main text and
// whose machine name (a pack id, a profile id, a wrapper id) is the small
// subtitle: a user-facing title is never a machine id (issue #41 I).
func opsPickChip(c *ui.Context, t *ui.Theme, key, title, id string, active bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(title).Tooltip(title+" · "+id).
		Padding(10, 4).Radius(radiusTab).Gap(6).AlignItems(ui.Center).
		Background(t.Surface).Border(1, t.Border)
	if active {
		el.Background(t.SurfacePressed).BorderColor(t.Accent)
	} else if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	el.Children(func() {
		ui.Text(c, title).FontSize(fontSmall).SingleLine()
		ui.Text(c, id).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
	if el.Clicked() && !active {
		on()
	}
}

// opsRowAction is the small right-hand button of one row (查看详情, 一键整改).
// Its visible text is a short word; its accessible name says which row it
// belongs to, so a screen reader (and a test) can name the exact row.
func opsRowAction(c *ui.Context, t *ui.Theme, key, text, aria string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(aria).Tooltip(aria).
		Height(24).Padding(10, 2).Radius(radiusTab).Background(t.SurfacePressed)
	buttonText(c, el, text, t.Accent)
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		on()
	}
}

// opsBadge is the coloured verdict pill of one finding: the word on a wash of
// its own colour, so the list scans by colour before it reads.
func opsBadge(c *ui.Context, t *ui.Theme, text string, col ui.Color) {
	ui.Row(c).Width(opsResultW).Height(20).Radius(6).
		Background(opsTint(col, t)).AlignItems(ui.Center).Justify(ui.Center).
		Children(func() {
			ui.Text(c, text).FontSize(fontMicro).Bold().TextColor(col)
		})
}

// opsPill is an auto-width tinted marker: a category, a source, an AI badge.
func opsPill(c *ui.Context, t *ui.Theme, text string, col ui.Color) {
	ui.Row(c).Padding(3, 7).Radius(6).Background(opsTint(col, t)).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, text).FontSize(fontMicro).TextColor(col)
	})
}

// opsEmpty is a page with nothing in it yet: one sentence and what to press.
func opsEmpty(c *ui.Context, t *ui.Theme, title, hint string) {
	opsCard(c, t, "", func() {
		ui.Text(c, title).FontSize(fontBody)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// opsChips lays a set of chips out in a wrapping row: sixteen safe wrappers or
// five runbook titles do not fit on one line of a 900 pixel window.
func opsChips(c *ui.Context, fn func()) {
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(fn)
}

// opsLines splits an output block into its first max lines, so a chatty command
// cannot push the rest of the window away.
func opsLines(out string, max int) []string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = append(lines[:max], fmt.Sprintf(tr("… 其余 %d 行"), len(lines)-max))
	}
	return lines
}

// opsAllLines is the expanded form of opsLines: every line, capped so a huge
// output cannot hang the layout.
func opsAllLines(out string, max int) []string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = append(lines[:max], fmt.Sprintf(tr("… 其余 %d 行"), len(lines)-max))
	}
	return lines
}

// opsLineCount is how many lines an output block has.
func opsLineCount(out string) int {
	trimmed := strings.TrimRight(out, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// Column widths of the facts table and the finding table.
const (
	opsResultW  = 56
	opsFactKeyW = 130
	opsSceneW   = 260
)

// ── the 脚本库 window ──────────────────────────────────────────────────────

// opsWindowView is the 脚本库 window's whole content: the fixed header and one
// page, the script library.
func (a *App) opsWindowView(c *ui.Context) {
	t := a.applyTheme(c)
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeOps() })
	op := a.ensureOps()
	op.load()
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		a.opsHeader(c, t, op)
		ui.Divider(c)
		ui.Column(c).Grow(1).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).Children(func() {
			a.opsLibraryView(c, t, op)
		})
	})
}

// opsHeader is the fixed top bar: 脚本库, the one sentence saying what the
// window is for, and the three ways to add a script (新建流程 / 新建策略包 /
// 导入 JSON). There is no host selector and no run action here.
func (a *App) opsHeader(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Row(c).FillWidth().Padding(gapMid, gapWide).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("wrench")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("脚本库")).FontSize(fontPage).Bold()
		ui.Text(c, tr("只维护脚本：执行在会话的「脚本」页")).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine().Shrink(1)
		ui.Spacer(c)
		opsButton(c, t, "ops:rb:new", tr("新建自定义流程"), func() { a.opsRunbookNew() })
		opsButton(c, t, "ops:pack:new", tr("新建自定义策略包"), func() { a.opsPackNew() })
		opsButton(c, t, "ops:import", tr("导入 JSON"), func() { a.opsImportOpen() })
	})
}

// opsLibraryView is the whole page: the category chips, the search box, the
// messages, the script cards, the expanded definition and the editors.
func (a *App) opsLibraryView(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
		opsChip(c, t, "ops:cat:all", tr("全部"), op.sceneCat == "", func() { a.opsSetCat("") })
		for _, cat := range op.sceneCategories() {
			cat := cat
			opsChip(c, t, "ops:cat:"+cat, tr(cat), op.sceneCat == cat, func() { a.opsSetCat(cat) })
		}
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c.Key("ops:search"), &op.sceneQuery).
			Label(tr("搜索脚本")).
			Placeholder(tr("搜索脚本（标题、id、说明或标签）")).Grow(1)
	})
	if op.err != "" {
		ui.Text(c, op.err).FontSize(fontSmall).TextColor(t.Danger)
	}
	for _, msg := range []string{op.rbMsg, op.packMsg, op.importMsg} {
		if msg != "" {
			ui.Text(c, msg).FontSize(fontSmall).TextColor(t.Success)
		}
	}
	if op.exportMsg != "" {
		ui.Text(c, op.exportMsg).FontSize(fontSmall).TextColor(t.Success).SingleLine()
	}
	for _, msg := range []string{op.rbErr, op.packErr, op.importErr} {
		if msg != "" {
			ui.Text(c, msg).FontSize(fontSmall).TextColor(t.Danger)
		}
	}
	ui.Column(c).Grow(1).Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
			if op.importOpen {
				a.opsImportEditor(c, t, op)
			}
			scenes := op.visibleScenes(op.sceneCat, op.sceneQuery)
			if len(scenes) == 0 {
				opsEmpty(c, t, tr("这个筛选下没有脚本"), tr("换一个分类，或清空搜索再试。"))
			}
			ui.Row(c).FillWidth().Wrap().GapX(gapMid).GapY(gapMid).Children(func() {
				for _, sc := range scenes {
					sc := sc
					a.opsSceneCard(c, t, op, sc)
				}
			})
			if sc, ok := op.sceneByID(op.sceneSel); ok {
				a.opsSceneDetail(c, t, op, sc)
			}
			if op.packEdit != nil {
				a.opsPackEditor(c, t, op)
			}
			if op.rbEdit != nil {
				a.opsRunbookEditor(c, t, op)
			}
		})
	})
}

// opsSceneCard is one card of the library: its title (a click expands the
// definition), category and source pills, the AI badge, the size, one sentence
// and the 查看完整定义 / 复制为自定义 actions. It is not a button itself: a
// button cannot hold two buttons, so the title is one and the actions others.
func (a *App) opsSceneCard(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	selected := op.sceneSel == sc.id
	border := t.Border
	if selected {
		border = t.Accent
	}
	ui.Column(c).Width(opsSceneW).Radius(radiusCard).Padding(gapMid).Gap(gapSmall).
		AlignItems(ui.Start).Background(t.Surface).Border(1, border).Children(func() {
		title := ui.ButtonBase(c.Key("ops:card:"+sc.id)).Label(sc.titleText()).
			Tooltip(tr("点开看这个脚本的完整定义")).Radius(radiusTab).Padding(0, 0)
		title.Children(func() {
			ui.Text(c, sc.titleText()).FontSize(fontBody).Bold().TextColor(t.Text).SingleLine()
		})
		if title.Clicked() {
			a.opsSceneToggle(sc.id)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(2).AlignItems(ui.Center).Children(func() {
			opsPill(c, t, tr(sc.category), t.Accent)
			opsPill(c, t, tr(opsSceneSourceLabel(sc.source)), opsSceneSourceTone(t, sc.source))
			opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
			ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Text(c, sc.descText()).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			label := tr("查看完整定义")
			if selected {
				label = tr("收起")
			}
			opsRowAction(c, t, "ops:detail:"+sc.id, label,
				label+"："+sc.titleText(), func() { a.opsSceneToggle(sc.id) })
			if sc.kind == opsSceneKindPack || sc.kind == opsSceneKindRunbook {
				opsRowAction(c, t, "ops:copy:"+sc.id, tr("复制为自定义"),
					tr("复制为自定义")+"："+sc.titleText(), func() {
						op.sceneSel = sc.id
						if sc.kind == opsSceneKindRunbook {
							a.opsRunbookCopy()
							return
						}
						a.opsPackCopy()
					})
			}
		})
	})
}

// opsSceneDetail is the definition of the expanded item: the description,
// category, tags and what it applies to, then the definition itself — a pack's
// every check (id, title, severity, operator, value) and raw JSON, a profile's
// member packs and raw JSON, or the runbook's full definition (every step's
// args, script preview, checks, facts, on_failure and raw JSON) through
// opsRunbookDetailFor. The source pill says whether it is read-only; only a
// custom pack or runbook offers 编辑 / 删除, and 导出 JSON exports the document.
func (a *App) opsSceneDetail(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	opsCard(c, t, sc.titleText(), func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPill(c, t, tr(sc.category), t.Accent)
			opsPill(c, t, tr(opsSceneSourcePill(sc.source)), opsSceneSourceTone(t, sc.source))
			opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
			ui.Text(c, sc.id).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Text(c, sc.descText()).FontSize(fontSmall).TextColor(t.TextMuted)
		opsSceneMetaRows(c, t, sc)
		switch sc.kind {
		case opsSceneKindPack:
			a.opsScenePackDetail(c, t, sc)
		case opsSceneKindProfile:
			a.opsSceneProfileDetail(c, t, &op.opsCatalogue, sc)
		default:
			rb, err := runbook.LoadByName(sc.id)
			if err != nil {
				ui.Text(c, fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error())).
					FontSize(fontSmall).TextColor(t.Danger)
				return
			}
			opsRunbookDetailFor(c, t, &rb)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "ops:detail:export", tr("导出 JSON"), func() { a.opsExportScriptJSON() })
			if sc.kind == opsSceneKindPack || sc.kind == opsSceneKindRunbook {
				opsButton(c, t, "ops:detail:copy", tr("复制为自定义"), func() {
					if sc.kind == opsSceneKindRunbook {
						a.opsRunbookCopy()
						return
					}
					a.opsPackCopy()
				})
			}
			if sc.source == opsSceneSourceUser {
				if sc.kind == opsSceneKindRunbook {
					opsButton(c, t, "ops:rb:edit", tr("编辑"), func() { a.opsRunbookEdit() })
					opsButton(c, t, "ops:rb:del", tr("删除"), func() { a.opsRunbookAskDelete() })
				} else if sc.kind == opsSceneKindPack {
					opsButton(c, t, "ops:pack:edit", tr("编辑"), func() { a.opsPackEdit() })
					opsButton(c, t, "ops:pack:del", tr("删除"), func() { a.opsPackAskDelete() })
				}
			}
		})
		if sc.kind == opsSceneKindRunbook && op.rbDel {
			ui.Text(c, fmt.Sprintf(tr("确认删除自定义流程 %s？删除后不能恢复。"), sc.id)).
				FontSize(fontSmall).Bold().TextColor(t.Warning)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				opsPrimary(c, t, "ops:rb:del:yes", tr("确认删除"), func() { a.opsRunbookDelete() })
				opsButton(c, t, "ops:rb:del:no", tr("取消"), func() { a.opsRunbookCancelDelete() })
			})
		}
		if sc.kind == opsSceneKindPack && op.packDel {
			ui.Text(c, fmt.Sprintf(tr("确认删除自定义策略包 %s？删除后不能恢复。"), sc.id)).
				FontSize(fontSmall).Bold().TextColor(t.Warning)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				opsPrimary(c, t, "ops:pack:del:yes", tr("确认删除"), func() { a.opsPackDelete() })
				opsButton(c, t, "ops:pack:del:no", tr("取消"), func() { a.opsPackCancelDelete() })
			})
		}
	})
}

// opsSceneAILabel is the AI badge of a script: what the effective declaration
// — the script's (or runbook steps') own `ai`, else the global AI
// participation — allows the in-app AI to do. It is a label only: the
// enforcement stays in opstools and the AI write tools.
func opsSceneAILabel(mode string) string {
	switch mode {
	case checks.AIModeAllow:
		return "AI 可执行"
	case checks.AIModeDeny:
		return "仅人处理"
	}
	return "需人确认"
}

// opsSceneAITone is the badge colour: allow green, deny red, ask amber.
func opsSceneAITone(t *ui.Theme, mode string) ui.Color {
	switch mode {
	case checks.AIModeAllow:
		return t.Success
	case checks.AIModeDeny:
		return t.Danger
	}
	return t.Warning
}

// opsSceneMetaRows is the optional metadata of the expanded script beyond the
// description: its tags and what it applies to (stored and shown only).
func opsSceneMetaRows(c *ui.Context, t *ui.Theme, sc opsScene) {
	if len(sc.tags) > 0 {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("标签")+"：").FontSize(fontMicro).TextColor(t.TextMuted)
			for _, tag := range sc.tags {
				opsPill(c, t, tag, t.Accent)
			}
		})
	}
	if sc.applies == nil {
		return
	}
	if len(sc.applies.OS) > 0 {
		ui.Text(c, fmt.Sprintf(tr("适用系统：%s"), strings.Join(sc.applies.OS, ", "))).
			FontSize(fontMicro).TextColor(t.TextMuted)
	}
	if len(sc.applies.Requires) > 0 {
		ui.Text(c, fmt.Sprintf(tr("依赖：%s"), strings.Join(sc.applies.Requires, ", "))).
			FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// opsScenePackDetail is the pack half of the detail panel: every check as id,
// title, severity, operator and value, then the raw JSON.
func (a *App) opsScenePackDetail(c *ui.Context, t *ui.Theme, sc opsScene) {
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		ui.Text(c, fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))).
			FontSize(fontSmall).TextColor(t.Danger)
		return
	}
	ui.Text(c, tr("检查项")).FontSize(fontSmall).Bold()
	for _, ck := range pk.Checks {
		for i, line := range opsPackCheckLines(ck) {
			if i == 0 {
				ui.Text(c, "· "+line).FontSize(fontSmall)
				continue
			}
			ui.Text(c, "  "+line).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	}
	ui.Text(c, tr("原始 JSON")).FontSize(fontSmall).Bold()
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		ui.Text(c, err.Error()).FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		opsRunbookCode(c, line)
	}
}

// opsPackCheckLines is one check of a pack as the detail panel reads it: id and
// title, severity, then path, operator and value; a combined check (all / any)
// lists its children below it.
func opsPackCheckLines(ck checks.Check) []string {
	head := opsRunbookCheckLine(ck)
	if ck.Severity != "" {
		head += " · " + tr("级别") + " " + ck.Severity
	}
	switch {
	case len(ck.All) > 0:
		out := []string{head + " · all"}
		for _, child := range ck.All {
			out = append(out, opsPackCheckLines(child)...)
		}
		return out
	case len(ck.Any) > 0:
		out := []string{head + " · any"}
		for _, child := range ck.Any {
			out = append(out, opsPackCheckLines(child)...)
		}
		return out
	}
	op := ck.Op
	if op == "" {
		op = "eq"
	}
	head += fmt.Sprintf(" · %s %s %s", ck.Path, op, checks.Stringify(ck.Value))
	return []string{head}
}

// opsSceneProfileDetail is the profile half of the detail panel: the packs it
// runs together (title and id) and the raw JSON.
func (a *App) opsSceneProfileDetail(c *ui.Context, t *ui.Theme, cat *opsCatalogue, sc opsScene) {
	pf, err := checks.LoadProfile(sc.id)
	if err != nil {
		ui.Text(c, fmt.Sprintf(tr("打不开这个配置档：%s"), opsPackErrText(err))).
			FontSize(fontSmall).TextColor(t.Danger)
		return
	}
	ui.Text(c, tr("包含的策略包")).FontSize(fontSmall).Bold()
	for _, name := range pf.Packs {
		ui.Text(c, "· "+fmt.Sprintf("%s（%s）", cat.packLabel(name), name)).FontSize(fontSmall)
	}
	ui.Text(c, tr("原始 JSON")).FontSize(fontSmall).Bold()
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		ui.Text(c, err.Error()).FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		opsRunbookCode(c, line)
	}
}

// opsPackEditor is the custom-pack JSON editor: one multi-line input, the
// 校验并保存 / 关闭编辑器 buttons and the Chinese reason the last save was
// refused. Nothing is written until checks.SavePack accepted the document.
func (a *App) opsPackEditor(c *ui.Context, t *ui.Theme, op *opsState) {
	ed := op.packEdit
	title := tr("新建自定义策略包")
	switch ed.mode {
	case "copy":
		title = tr("复制为自定义策略包")
	case "edit":
		title = tr("编辑自定义策略包")
	}
	opsCard(c, t, title, func() {
		ui.Text(c, fmt.Sprintf(tr("写一份策略包（schema %d）：每条检查是 path、all 或 any 加 op / value；保存前会先校验。"), checks.Schema)).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextArea(c.Key("ops:pack:editor"), &ed.text).Height(opsRunbookEditorH)
		if ed.err != "" {
			ui.Text(c, ed.err).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:pack:editor:save", tr("校验并保存"), func() { a.opsPackSave() })
			opsButton(c, t, "ops:pack:editor:close", tr("关闭编辑器"), func() { a.opsPackEditorClose() })
			ui.Text(c, tr("保存到 ~/.hufu-ssh/policies/<id>.json；内置策略包和仓库里的文件不会被改动。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
}

// opsImportEditor is the 导入 JSON editor: paste one runbook or pack document,
// 校验并导入 saves it into the user directory after validation.
func (a *App) opsImportEditor(c *ui.Context, t *ui.Theme, op *opsState) {
	opsCard(c, t, tr("导入 JSON"), func() {
		ui.Text(c, tr("粘贴一份脚本（runbook 或策略包）的 JSON；校验通过后保存到 ~/.hufu-ssh 的用户目录。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextArea(c.Key("ops:import:text"), &op.importText).Height(opsRunbookEditorH)
		if op.importErr != "" {
			ui.Text(c, op.importErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:import:save", tr("校验并导入"), func() { a.opsImportSave() })
			opsButton(c, t, "ops:import:close", tr("关闭"), func() { a.opsImportClose() })
		})
	})
}
