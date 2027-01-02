package gui

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
)

// validateSplit drops a pane reference that no longer points at a live tab: a
// session tab that left a.tabs (closed, torn out, replaced by a test) or a page
// that is no longer open. A stale reference would draw a dead tab; the pane
// falls back to the new-tab page instead. It also clamps an active index that
// went stale. Cheap, and it runs once per frame before the panes are drawn.
func (a *App) validateSplit() {
	if a.activeTab >= len(a.tabs) {
		a.activeTab = len(a.tabs) - 1
	}
	sp := a.split
	if sp == nil {
		return
	}
	if sp.other.tab != nil && !slices.Contains(a.tabs, sp.other.tab) {
		sp.other = tabPaneRef{}
	}
	if sp.other.page != "" && !a.pageOpen(sp.other.page) {
		sp.other = tabPaneRef{}
	}
	if a.activePage != "" && !a.pageOpen(a.activePage) {
		a.activePage = ""
	}
}

// The tab split.
//
// A tab is one thing (a session, a page, or the new-tab page) and the content
// area can hold two tabs at once, side by side or one above the other. It is
// the tabs that are split, not a session into panes: the global tab strip keeps
// listing every tab, and the tab in the ACTIVE pane is the active tab
// (a.activeTab / a.activePage) — so Esc, Ctrl+Tab, Ctrl+Shift+W, the menus, the
// page tabs, tear-out and syncTitle keep working exactly as they do unsplit.
//
// State: a.split == nil is the single pane (the plain tab view, unchanged — no
// pane bars, nothing). With a split, the active pane shows the active tab and
// a.split.other is what the other pane shows; moving the focus to the other
// pane swaps the two (swapPanes). There are never more than two panes.
//
// A tab lives in one pane at a time: choosing in a pane's ▾ menu the tab the
// other pane holds SWAPS the two panes instead of showing it twice.
//
// Closing a tab that sits in a pane takes that pane with it (the other pane's
// tab fills the area); closing a tab that is not in the split leaves the split
// alone. Tearing a tab in a pane out into a window does the same. Ctrl+Shift+X
// (撤掉当前格) closes the split only: the tab stays on the strip and the
// session is not closed.

// tabPaneRef is what one pane of the split shows: a session tab, a page, or —
// the zero value — the new-tab page.
type tabPaneRef struct {
	tab  *terminalTab
	page string
}

// empty reports whether the pane shows the new-tab page.
func (r tabPaneRef) empty() bool { return r.tab == nil && r.page == "" }

// samePaneRef reports whether two pane references show the same tab.
func samePaneRef(a, b tabPaneRef) bool {
	if a.tab != nil || b.tab != nil {
		return a.tab == b.tab
	}
	return a.page == b.page
}

// tabSplit is the two-pane split of the content area.
type tabSplit struct {
	dir    splitDir
	share  float32 // the first pane's percentage (ui.SplitPercent)
	other  tabPaneRef
	active int  // 0: the first (left/top) pane is active, 1: the second
	zoom   bool // the active pane drawn over the whole area (Ctrl+Shift+M)
	// activeWas is what the active pane showed last frame: when the tab in
	// front becomes the other pane's tab (a click on the strip, Ctrl+Tab, a
	// menu), the panes trade places with this so a tab is never shown twice.
	activeWas tabPaneRef
}

// paneTitleH is how tall a pane's own bar is while the content area is split.
const paneTitleH = 22

// activeRef is the tab in front as a pane reference: the page in front, the
// session tab, or the new-tab page when neither.
func (a *App) activeRef() tabPaneRef {
	if a.activePage != "" {
		return tabPaneRef{page: a.activePage}
	}
	if tb := a.activeTerminal(); tb != nil {
		return tabPaneRef{tab: tb}
	}
	return tabPaneRef{}
}

// setActiveRef makes r the tab in front. A session tab that is no longer on
// the strip (closed, torn out) falls back to the new-tab page instead of a
// dangling reference; a page that is not open is shown all the same (the pane
// was showing it a moment ago).
func (a *App) setActiveRef(r tabPaneRef) {
	switch {
	case r.page != "":
		a.activePage = r.page
		a.activeTab = -1
	case r.tab != nil:
		if i := slices.Index(a.tabs, r.tab); i >= 0 {
			a.activeTab = i
			a.activePage = ""
			return
		}
		a.activeTab = -1
		a.activePage = ""
	default:
		a.activeTab = -1
		a.activePage = ""
	}
}

// paneRef is what pane p shows: the active pane holds the active tab, the
// other holds a.split.other.
func (a *App) paneRef(p int) tabPaneRef {
	if a.split == nil {
		return a.activeRef()
	}
	if p == a.split.active {
		return a.activeRef()
	}
	return a.split.other
}

// --- opening, closing and moving between the panes ---

// splitArea splits the content area: the tab in front keeps one pane and the
// other starts on the new-tab page, which takes the keyboard at once — the new
// pane is where the next session or page is opened. Already split, the key only
// sets the direction: there are never more than two panes.
func (a *App) splitArea(dir splitDir) {
	if a.split != nil {
		a.split.dir = dir
		a.split.zoom = false
		a.invalidate()
		return
	}
	a.split = &tabSplit{
		dir:    dir,
		share:  50,
		other:  a.activeRef(), // the tab in front keeps the first pane
		active: 1,             // the new pane is the second one, and it is active
	}
	a.activeTab = -1
	a.activePage = ""
	// The new pane is the new-tab page and takes the keyboard at once: its
	// quick-connect field gets the focus, so typing starts a session there.
	a.focusQuick = true
	a.invalidate()
}

// unsplitArea takes the active pane away (Ctrl+Shift+X, the menu's 关闭当前分屏):
// the split closes and the active pane's tab fills the area. The tabs stay on
// the strip and no session is closed. With one pane it does nothing.
func (a *App) unsplitArea() {
	if a.split == nil {
		return
	}
	a.split = nil
	a.askTerminalFocus()
	a.invalidate()
}

// removePane takes pane p away: the split closes and the other pane's tab
// fills the area (and becomes the tab in front when the removed pane was the
// active one). No tab is closed.
func (a *App) removePane(p int) {
	if a.split == nil {
		return
	}
	other := a.paneRef(1 - p)
	wasActive := a.split.active == p
	a.split = nil
	if wasActive {
		a.setActiveRef(other)
	}
	a.askTerminalFocus()
	a.invalidate()
}

// dropSplitFor collapses the split when tb was one of its panes: that pane goes
// and the other pane's tab fills the area. A tab that is not in the split
// leaves the split alone.
func (a *App) dropSplitFor(tb *terminalTab) {
	if a.split == nil || tb == nil {
		return
	}
	switch {
	case a.split.other.tab == tb:
		a.removePane(1 - a.split.active)
	case a.activeTerminal() == tb:
		a.removePane(a.split.active)
	}
}

// dropSplitForPage is dropSplitFor for a page tab.
func (a *App) dropSplitForPage(id string) {
	if a.split == nil || id == "" {
		return
	}
	switch {
	case a.split.other.page == id:
		a.removePane(1 - a.split.active)
	case a.activePage == id:
		a.removePane(a.split.active)
	}
}

// swapPanes makes the other pane the active one: the tab it showed becomes the
// tab in front and the one that was in front becomes the other pane's.
func (a *App) swapPanes() {
	if a.split == nil {
		return
	}
	cur := a.activeRef()
	other := a.split.other
	a.split.other = cur
	a.split.active = 1 - a.split.active
	a.setActiveRef(other)
	// The keyboard goes to the new active pane's terminal — and stays asked
	// for even when the swap comes from a pointer press, whose handler runs
	// while the frame is being built (see refocusNext).
	a.refocusTerm = true
	a.refocusNext = true
	a.invalidate()
}

// focusPane moves the keyboard to the other pane of the split. The direction is
// the axis the split lies on (the two panes are the two ends of it), so a key
// across the split does nothing. While one pane is enlarged there is nothing
// else to move to. It reports whether the active pane changed.
func (a *App) focusPane(dir splitDir, forward bool) bool {
	if a.split == nil || a.split.zoom || a.split.dir != dir {
		return false
	}
	a.swapPanes()
	return true
}

// toggleZoom enlarges the active pane over the whole content area, or puts the
// split back (Ctrl+Shift+M). With one pane there is nothing to enlarge.
func (a *App) toggleZoom() {
	if a.split == nil {
		return
	}
	a.split.zoom = !a.split.zoom
	a.askTerminalFocus()
	a.invalidate()
}

// setPaneTab puts ref in pane p and makes that pane the active one — what a
// pane's ▾ menu does. A tab is in one pane only: choosing the tab the other pane
// holds swaps the two panes (the tab that was here takes the other pane).
func (a *App) setPaneTab(p int, ref tabPaneRef) {
	if a.split == nil {
		return
	}
	otherPane := 1 - p
	wasThere := a.paneRef(otherPane)
	here := a.paneRef(p)
	if samePaneRef(ref, wasThere) {
		// The tab is the other pane's: the two panes trade places.
		wasThere = here
	}
	a.split.active = p
	a.split.other = wasThere
	a.split.zoom = false
	a.setActiveRef(ref)
	a.askTerminalFocus()
	a.invalidate()
}

// closeSplitPane closes the tab pane p shows (the ✕ on its bar): a session goes
// through closeTabByID, a page through closePage — each takes its pane with it
// — and the new-tab page just takes the pane away. The other pane's tab fills
// the area.
func (a *App) closeSplitPane(p int) {
	if a.split == nil {
		return
	}
	r := a.paneRef(p)
	switch {
	case r.tab != nil:
		a.closeTabByID(r.tab.id)
	case r.page != "":
		a.closePage(r.page)
	default:
		a.removePane(p)
	}
}

// --- the view ---

// splitView draws the content area while it is split: the two panes through
// mygo's split boxes (the divider drags, and a double click resets it to half),
// or only the active pane while it is enlarged.
func (a *App) splitView(c *ui.Context, t *ui.Theme, s uiState) {
	a.validateSplit()
	sp := a.split
	if sp == nil {
		return
	}
	if sp.share == 0 {
		sp.share = 50
	}
	// A tab that came to the front through the strip (or Ctrl+Tab, or the menus)
	// may be the tab the other pane holds: the panes trade places, so a tab is
	// never shown twice.
	cur := a.activeRef()
	if samePaneRef(cur, sp.other) && !samePaneRef(sp.activeWas, sp.other) {
		sp.other = sp.activeWas
	}
	sp.activeWas = cur
	if sp.zoom {
		a.splitPaneView(c, t, sp.active, s)
		return
	}
	first := func() { a.splitPaneView(c, t, 0, s) }
	second := func() { a.splitPaneView(c, t, 1, s) }
	if sp.dir == splitTB {
		ui.SplitVerticalPercent(c, &sp.share, first, second).Grow(1).FillWidth().SplitReset(50)
		return
	}
	ui.SplitPercent(c, &sp.share, first, second).Grow(1).FillWidth().SplitReset(50)
}

// splitPaneView draws one pane of the split: its own thin bar (the tab's icon
// and title, the ▾ that puts another tab here, the ✕ that closes this tab) and
// below it the tab itself. A click inside the pane makes it the active one.
func (a *App) splitPaneView(c *ui.Context, t *ui.Theme, p int, s uiState) {
	sp := a.split
	if sp == nil {
		return
	}
	active := sp.active == p
	ref := a.paneRef(p)
	el := ui.Column(c.Key(fmt.Sprintf("split:pane:%d", p))).Grow(1).FillHeight()
	if active {
		el = el.BorderWidth(0, 0, 2, 0).BorderColor(t.Accent)
	}
	el.Children(func() {
		a.splitPaneBar(c, t, p, ref, active)
		a.paneContentView(c, t, ref, s)
	})
	// A pointer press anywhere inside this pane (its terminal, its page, a
	// button, its own bar) makes it the pane in front, and its tab the active
	// tab. A press is what counts, not where the keyboard happens to sit: a
	// pane that has just been opened or swapped keeps no stale focus over the
	// new layout.
	if !active && el.PressedInside() {
		a.swapPanes()
	}
}

// splitPaneBar is the thin strip over a pane of the split: the tab's icon and
// title, a ▾ listing every tab (and the new-tab page), and a ✕ that closes this
// pane's tab.
func (a *App) splitPaneBar(c *ui.Context, t *ui.Theme, p int, ref tabPaneRef, active bool) {
	title := a.paneRefTitle(ref)
	color := t.TextMuted
	if active {
		color = t.Text
	}
	barLabel := fmt.Sprintf("%s %d", tr("分屏格"), p+1)
	bar := ui.Row(c.Key(fmt.Sprintf("split:bar:%d", p))).Label(barLabel).Tooltip(barLabel).
		FillWidth().Height(paneTitleH).Padding(8, 0).Gap(gapSmall).AlignItems(ui.Center)
	if active {
		bar = bar.Background(t.SurfaceHover)
	}
	bar.Children(func() {
		ui.Icon(c, icon(a.paneRefIcon(ref))).Size(12, 12).TextColor(color)
		ui.Text(c, title).FontSize(fontMicro).TextColor(color).SingleLine().Grow(1).Tooltip(title)

		// ▾: the tabs that can sit in this pane.
		pickLabel := fmt.Sprintf("%s %d", tr("切换这一格的标签"), p+1)
		pick := ui.ButtonBase(c.Key(fmt.Sprintf("split:pick:%d", p))).Label(pickLabel).Tooltip(pickLabel).
			Width(18).Height(16).Radius(3)
		pick.Children(func() {
			ui.Text(c, "▾").FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
		})
		if pick.Hovered() {
			pick.Background(t.SurfacePressed)
		}
		pick.PopoverMenuButton(func(m *ui.Menu) {
			for i := range a.tabs {
				tb := a.tabs[i]
				if tb == nil {
					continue
				}
				item := "● " + tabTitle(tb)
				if m.Item(item).Checked(ref.tab == tb).Chosen() {
					a.setPaneTab(p, tabPaneRef{tab: tb})
				}
			}
			for _, id := range a.pages {
				if m.Item(pageTitle(id)).Checked(ref.page == id).Chosen() {
					a.setPaneTab(p, tabPaneRef{page: id})
				}
			}
			m.Separator()
			if m.Item(tr("新建标签页")).Checked(ref.empty()).Chosen() {
				a.setPaneTab(p, tabPaneRef{})
			}
		})

		// ✕: close this pane's tab (the pane goes with it; the other pane's
		// tab fills the area).
		closeLabel := tr("关闭 ") + title
		closeBtn := ui.ButtonBase(c.Key(fmt.Sprintf("split:close:%d", p))).Label(closeLabel).
			Tooltip(closeLabel).Width(16).Height(16).Radius(3)
		closeBtn.Children(func() {
			ui.Text(c, "✕").FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		})
		if closeBtn.Hovered() {
			closeBtn.Background(t.SurfacePressed)
		}
		if closeBtn.Clicked() {
			a.closeSplitPane(p)
		}
	})
	// The bar is a click target too: clicking it gives the pane the keyboard.
	if bar.Clicked() {
		if a.split != nil && a.split.active != p {
			a.swapPanes()
		}
	}
}

// paneContentView draws what a pane holds: the session tab (its toolbar and
// body), the page, or the new-tab page.
func (a *App) paneContentView(c *ui.Context, t *ui.Theme, ref tabPaneRef, s uiState) {
	switch {
	case ref.page != "":
		ui.Column(c.Key("split:page")).Grow(1).FillWidth().Children(func() {
			a.pageView(c, t, ref.page)
		})
	case ref.tab != nil:
		a.tabView(c, t, ref.tab)
	default:
		a.startPage(c, t, s)
	}
}

// paneRefTitle is the name a pane's bar shows: the session's title, the page's
// name, or 新建标签页.
func (a *App) paneRefTitle(ref tabPaneRef) string {
	switch {
	case ref.page != "":
		return pageTitle(ref.page)
	case ref.tab != nil:
		return tabTitle(ref.tab)
	}
	return tr("新建标签页")
}

// paneRefIcon is the glyph a pane's bar shows beside the title.
func (a *App) paneRefIcon(ref tabPaneRef) string {
	switch {
	case ref.page != "":
		return pageIcon(ref.page)
	case ref.tab != nil:
		return "terminal"
	}
	return "newtab"
}
