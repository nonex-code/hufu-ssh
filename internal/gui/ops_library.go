package gui

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

// The 脚本库 window reads as two columns once it is wide enough: the list of
// scripts on the left, the selected script's full definition — with its
// actions, and its editors when one is open — on the right. A narrow window
// falls back to one column in a single scroll: the list, and the selected
// script's definition right under its row. The user reported that clicking a
// card in the old grid opened its definition far down the page, out of sight:
// the definition now shows beside the list (or right under the row clicked).
const (
	// opsLibListW is the left list's fixed width.
	opsLibListW float32 = 300
	// opsLibBreakW is the narrowest room the two columns take: the list, the
	// gap and a readable definition (300 + 12 + ~400). The page pads the
	// window 20 DIP on either side, so the window threshold is about 760 DIP
	// and the smallest window the 脚本库 opens at (720×480) gets the single
	// column.
	opsLibBreakW float32 = 720
)

// opsLibRoom remembers, per library window, the room the last build laid the
// columns out in. A view learns its room by being laid out, so the first frame
// and a resize ask for one more frame: the columns then follow the window at
// once instead of a frame late. Both columns fill the width either way, so the
// room they report is the room they took and the rebuild settles.
var opsLibRoom sync.Map // *opsState -> float32

// opsLibWide reports whether the room takes the two columns. avail is the
// column row's own width as the previous frame laid it out: 0 on the first
// frame, before the window has been laid out once.
func opsLibWide(c *ui.Context, op *opsState, avail float32) bool {
	if avail <= 0 {
		c.Invalidate()
		return true
	}
	if prev, ok := opsLibRoom.Load(op); !ok || prev.(float32) != avail {
		opsLibRoom.Store(op, avail)
		c.Invalidate()
	}
	return avail >= opsLibBreakW
}

// opsLibList is the left column of the wide window: one row per script,
// scrolling on its own so a long list never pushes the definition away.
func (a *App) opsLibList(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Column(c).Width(opsLibListW).Shrink(0).FillHeight().Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Gap(gapSmall).Children(func() {
			a.opsLibRows(c, t, op)
		})
	})
}

// opsLibRows is the filtered scripts, one row each, or the sentence saying
// that nothing matched the filter.
func (a *App) opsLibRows(c *ui.Context, t *ui.Theme, op *opsState) {
	scenes := op.visibleScenes(op.sceneCat, op.sceneQuery)
	if len(scenes) == 0 {
		opsEmpty(c, t, tr("这个筛选下没有脚本"), tr("换一个分类，或清空搜索再试。"))
		return
	}
	for _, sc := range scenes {
		a.opsLibRow(c, t, op, sc)
	}
}

// opsLibRow is one script of the list: its title, a line of its description,
// then its category, source and AI pills and its size. The whole row is one
// button (ops:card:<id>, the key the cards had), so a click anywhere on it
// selects the script and the right column shows its definition. A click on the
// row already selected changes nothing: in this shape the definition sits
// beside the list rather than under a card, so there is no 收起 to click.
func (a *App) opsLibRow(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	selected := op.sceneSel == sc.id
	bg, border := t.Surface, t.Border
	if selected {
		bg, border = t.SurfaceHover, t.Accent
	}
	row := ui.ButtonBase(c.Key("ops:card:"+sc.id)).Label(sc.titleText()).
		Tooltip(tr("点开看这个脚本的完整定义")).
		Column().AlignItems(ui.Start).Gap(2).FillWidth().
		Padding(gapSmall, gapMid).Radius(radiusCard).
		Background(bg).Border(1, border)
	row.Children(func() {
		ui.Text(c, sc.titleText()).FontSize(fontBody).Bold().TextColor(t.Text).SingleLine()
		ui.Text(c, sc.descText()).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(2).AlignItems(ui.Center).Children(func() {
			opsPill(c, t, tr(sc.category), t.Accent)
			opsPill(c, t, tr(opsSceneSourceLabel(sc.source)), opsSceneSourceTone(t, sc.source))
			opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
			ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
	if row.Hovered() && !selected {
		row.Background(t.SurfacePressed)
	}
	if row.Clicked() && !selected {
		a.opsSceneToggle(sc.id)
	}
}

// opsLibDetailPane is the right column of the wide window: the definition, its
// actions and its editors, scrolling on its own.
func (a *App) opsLibDetailPane(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Column(c).Grow(1).FillHeight().Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
			a.opsLibDetailBody(c, t, op)
		})
	})
}

// opsLibDetailBody is what the right column of a wide window shows: the
// 导入 JSON editor while it is open, the pack and runbook editors while they
// are, then the selected script's definition — and the hint to pick one when
// nothing is selected and nothing is being edited. Editors come first so that
// opening one scrolls the eye to it, not past the definition to it.
func (a *App) opsLibDetailBody(c *ui.Context, t *ui.Theme, op *opsState) {
	if op.importOpen {
		a.opsImportEditor(c, t, op)
		return
	}
	editing := a.opsLibEditors(c, t, op)
	if sc, ok := op.sceneByID(op.sceneSel); ok {
		a.opsSceneDetail(c, t, op, sc)
		return
	}
	if !editing {
		opsEmpty(c, t, tr("还没有选中脚本"), tr("点列表里的一个脚本，这里显示它的完整定义、操作和编辑器。"))
	}
}

// opsLibEditors draws the pack and runbook editors that are open and reports
// whether there was one.
func (a *App) opsLibEditors(c *ui.Context, t *ui.Theme, op *opsState) bool {
	open := op.packEdit != nil || op.rbEdit != nil
	if op.packEdit != nil {
		a.opsPackEditor(c, t, op)
	}
	if op.rbEdit != nil {
		a.opsRunbookEditor(c, t, op)
	}
	return open
}

// opsLibNarrowPage is the one-column page of a narrow window: the list, and
// the selected script's definition directly under the row it belongs to, so a
// click shows its result where the eye already is. An editor opened from the
// header — 导入 JSON, 新建 — comes first, above the list, because it is what
// the button that opened it promised.
func (a *App) opsLibNarrowPage(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
		if op.importOpen {
			a.opsImportEditor(c, t, op)
			a.opsLibRows(c, t, op)
			return
		}
		sel, selected := op.sceneByID(op.sceneSel)
		editing := op.packEdit != nil || op.rbEdit != nil
		if editing && !selected {
			a.opsLibEditors(c, t, op)
			a.opsLibRows(c, t, op)
			return
		}
		scenes := op.visibleScenes(op.sceneCat, op.sceneQuery)
		if len(scenes) == 0 {
			opsEmpty(c, t, tr("这个筛选下没有脚本"), tr("换一个分类，或清空搜索再试。"))
		}
		placed := false
		for _, sc := range scenes {
			a.opsLibRow(c, t, op, sc)
			if sc.id != op.sceneSel {
				continue
			}
			placed = true
			a.opsLibEditors(c, t, op)
			a.opsSceneDetail(c, t, op, sc)
		}
		if selected && !placed {
			// The filter hides the selected row: its definition still shows,
			// right under the list that hid it.
			a.opsLibEditors(c, t, op)
			a.opsSceneDetail(c, t, op, sel)
		}
		if !selected && !editing {
			opsEmpty(c, t, tr("还没有选中脚本"), tr("点列表里的一个脚本，这里显示它的完整定义、操作和编辑器。"))
		}
	})
}
