package gui

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// view is the whole window. The layout is the one a browser uses: a tab strip
// across the top, and below it whatever the active tab shows — a terminal, or
// the "new tab" page with the servers.
func (a *App) view(c *ui.Context) {
	t := a.applyTheme(c)
	a.shortcuts(c)
	s := a.snapshot()

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		// The picture themes lay their photograph under everything (issue
		// #34); the page color above stays as the fallback beneath it.
		themeBackdrop(c, a.prefs.normalized().Theme)
		if s.phase != phaseReady {
			a.unlockPane(c, t, s.phase, s.needsVault, s.errMsg)
			return
		}
		// A stale active index / pane reference / page in front is put right
		// before anything reads it (split.go: validateSplit).
		a.validateSplit()
		a.syncTitle()
		a.tabStrip(c, t, s)
		// The connection state is the first thing a page shows: no page paints
		// an empty list for "cannot connect" (connstate.go, statusband.go).
		a.statusBand(c, t)

		// The content area split between two tabs (split.go): each pane draws
		// its own thin bar and its tab; the active one is the tab in front.
		if a.split != nil {
			a.splitView(c, t, s)
			if a.refocusNext {
				a.refocusNext = false
				a.refocusTerm = true
			} else {
				a.refocusTerm = false
			}
			return
		}

		// A page in front takes the room the sessions would show. The AI side
		// panel belongs to the session side: it is drawn with the sessions, not
		// over a page.
		if a.activePage != "" {
			a.pageView(c, t, a.activePage)
			if a.refocusNext {
				a.refocusNext = false
				a.refocusTerm = true
			} else {
				a.refocusTerm = false
			}
			return
		}

		// When the AI panel is open, split the main area.
		aiOpen := a.aiPanel.open && a.copilotReady()
		mainArea := func() {
			if tb := a.activeTerminal(); tb != nil {
				a.tabView(c, t, tb)
			} else {
				a.startPage(c, t, s)
			}
		}

		if aiOpen {
			// SplitPercent gives its first pane, the main area, a percentage of
			// the room: the divider between the panes drags to resize the panel.
			// Grow(1) takes the height left under the tab strip; Fill() would
			// make the split as tall as the whole window, and the panel's input
			// row would fall off the bottom as soon as messages arrived.
			if a.aiPanel.mainShare == 0 {
				a.aiPanel.mainShare = aiPanelDefaultMainShare
			}
			ui.SplitPercent(c, &a.aiPanel.mainShare, mainArea, func() {
				a.aiPanelView(c, t)
			}).Grow(1).FillWidth().SplitReset(aiPanelDefaultMainShare)
		} else {
			mainArea()
		}
		// The frame had its chance to hand the keyboard over (issue #20): a
		// request made now is for the next frame's build. One made during this
		// build (a pane switch from a press) is carried over to it.
		if a.refocusNext {
			a.refocusNext = false
			a.refocusTerm = true
		} else {
			a.refocusTerm = false
		}
	})
}

// syncTitle puts the active session (or the page in front) in the window
// title, as a terminal app does.
func (a *App) syncTitle() {
	w := a.window()
	if w == nil {
		return
	}
	want := "hufu-ssh"
	switch {
	case a.activePage != "":
		want = "hufu-ssh — " + pageTitle(a.activePage)
	case a.activeTerminal() != nil:
		want = "hufu-ssh — " + a.activeTerminal().host
	}
	if want != a.lastTitle {
		a.lastTitle = want
		w.SetTitle(want)
	}
}

// shortcuts are registered every frame, at window level, so they work whatever
// has the focus. The table lives in shortcuts.go; the keys in it stay out of a
// shell's way: no Ctrl+W or Ctrl+R, no Ctrl+C/D/Z/\, nothing the terminal
// widget binds itself, and no plain Esc or F5 while the terminal is showing.
//
// A window shortcut claims its key before the focused element sees it (mygo
// checks claimed before delivering to the focus handler). Binding Esc while a
// live terminal is on screen therefore stole Esc from vi, vim, less and every
// other full-screen program; the same went for F5 in htop and mc. Only bind
// them while another pane, whose own controls use them, is showing.
func (a *App) shortcuts(c *ui.Context) {
	if a.curPhase() == phaseReady {
		for _, sc := range guiShortcutList {
			run := sc.run
			c.OnWindowShortcut(sc.mods, sc.key, func() { run(a) })
		}
	}

	// A page tab in front owns Esc: it steps back to the session side and
	// leaves the page's tab open (the tab's ✕ is what closes it). The binding
	// stops here — the session behind the page is not on screen, so its
	// terminal must not see the key; click back to it and the keys below apply
	// again.
	if a.activePage != "" {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { a.dismissPage() })
		return
	}

	// The terminal gets these keys itself; a shell or a TUI needs them.
	if tb := a.activeTerminal(); tb != nil && tb.mode() == modeTerminal {
		return
	}

	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if tb := a.activeTerminal(); tb != nil && tb.mode() != modeTerminal {
			a.showTerminal(tb)
			a.askTerminalFocus()
		}
	})
	c.OnWindowShortcut(0, ui.KeyF5, func() {
		a.shortcutRefresh()
	})
}

// cycleTab moves through every tab the strip holds, in the strip's own order:
// the start page, the sessions, then the page tabs in the order they were
// opened, and around to the start page again. A page the user opened is a tab
// of the window like a session, so Ctrl+Tab reaches it (user, 2027-02: 标签切换
// 只能切换会话标签，页面标签切不到) — Ctrl+Alt+N still counts sessions only.
func (a *App) cycleTab(step int) {
	n := len(a.tabs) + len(a.pages) + 1 // the start page sits at 0
	if n <= 1 || step == 0 {
		return
	}
	cur := (a.tabPos() + step) % n
	if cur < 0 {
		cur += n
	}
	a.showTabPos(cur)
}

// tabPos is where the tab in front sits in the strip's order: 0 for the start
// page, 1..len(tabs) for a session, then the page tabs. A page in front is the
// one activePage names — that is what the window shows — so it answers before
// activeTab, which is the session the page is covering.
func (a *App) tabPos() int {
	if a.activePage != "" {
		if i := a.pageIndex(a.activePage); i >= 0 {
			return len(a.tabs) + 1 + i
		}
	}
	if a.activeTab >= 0 && a.activeTab < len(a.tabs) {
		return a.activeTab + 1
	}
	return 0
}

// showTabPos puts the tab at a place in that order in front. The start page and
// a session both leave a page in front and ask the keyboard back to the
// terminal; a page tab only names the page, so the session behind it stays
// where it was — which is where Esc (dismissPage) and Ctrl+Shift+T come back to.
func (a *App) showTabPos(pos int) {
	switch {
	case pos <= 0:
		a.activeTab = -1
		a.activePage = ""
		a.askTerminalFocus()
	case pos <= len(a.tabs):
		a.activeTab = pos - 1
		a.activePage = ""
		a.askTerminalFocus()
	case pos <= len(a.tabs)+len(a.pages):
		a.activePage = a.pages[pos-len(a.tabs)-1]
	default:
		return
	}
	a.invalidate()
}

// --- tab strip ---------------------------------------------------------------
//
// The strip is the whole navigation: the home tab and the open sessions, the
// way a browser keeps only open pages as tabs. The utilities at the far right
// are icon-only buttons, left of the native window buttons.

func (a *App) tabStrip(c *ui.Context, t *ui.Theme, s uiState) {
	// Two rows (#25). The menu row is on top and is also the window's title
	// bar: on a window with a hidden title bar it keeps clear of the native
	// window buttons and drags the window. The tab row beneath it belongs to
	// the sessions, so it never drags the window (tabs are clicked and dragged
	// to reorder). One row held both until the app buttons and the open
	// sessions outgrew it.
	bar := c.TitleBar()
	menuH := bar.Height
	if menuH < titleBarH {
		menuH = titleBarH
	}
	menu := ui.Row(c.Key("strip:menu")).FillWidth().Height(menuH).
		Padding(0, bar.Right+10, 0, bar.Left+10).
		AlignItems(ui.Center).Gap(gapSmall)
	menu.DragWindow()
	menu.Children(func() {
		// The brand at the left end of the menu row.
		ui.Row(c.Key("strip:brand")).Gap(6).AlignItems(ui.Center).Children(func() {
			logoMark(c, 18)
			ui.Text(c, tr("虎符 hufu-ssh")).FontSize(fontBody).Bold()
		})
		// The server switcher sits next to the brand: one place in the window
		// says which server it is talking to (design: 当前服务端).
		a.serverPicker(c, t)
		ui.Spacer(c)
		// The menu items, one stripGroup per kind so the hairline separates
		// them: 服务器 | 工作台 | 记录与审批 | AI | 集成 | 外观 | 系统.
		//
		// The pages are buttons on this row again: they open a page tab
		// (openPageByID, the same opener the new-tab menu used), and each one
		// is drawn only when this device may open it (pageOffered).
		a.stripPageGroup(c, t, pageServer, pageServers)
		a.stripPageGroup(c, t, pageOps, pagePolicy, pageMonitor)
		a.stripPageGroup(c, t, pageActivity, pageCompleter, pageInbox)
		a.stripPageGroup(c, t, pageCopilot)
		a.stripGroup(c, t, func() {
			copyIcon := "mcp"
			if s.copied {
				copyIcon = "check"
			}
			a.stripButton(c, t, "mcp", copyIcon, tr("复制 MCP 配置"), t.TextMuted, func() { a.copyMCPConfig() })
		})
		a.stripGroup(c, t, func() {
			a.themeButton(c, t)
		})
		a.stripGroup(c, t, func() {
			a.stripButton(c, t, "settings", "gear", tr("设置"), t.TextMuted, func() { a.openSettings() })
			a.stripButton(c, t, "help", "help", tr("帮助"), t.TextMuted, func() { a.openHelp() })
			if a.updateAvailable() {
				a.stripButton(c, t, "update", "download", tr("有新版本 ")+a.upd.Version, t.Accent, func() {
					a.settingsTab = "about"
					a.openSettings()
				})
			} else if a.updDone {
				a.stripButton(c, t, "update", "refresh", tr("更新已就绪，重启生效"), t.Success, func() {
					a.settingsTab = "about"
					a.openSettings()
				})
			}
			a.stripButton(c, t, "lock", "lock", tr("锁定"), t.TextMuted, func() { a.lock() })
		})
	})

	// Row 2 holds the pinned home tab and the sessions: the tabs shrink to fit
	// the window; past their narrowest the row scrolls, with an arrow at each
	// end that overflows and an all-tabs menu to jump straight to any of them
	// (issue #33).
	rowW, _ := c.Size()
	if rowW <= 0 {
		rowW = 1200
	}
	// The row holds the session tabs first and the page tabs after them, so the
	// overflow layout counts both.
	// Only the current server's sessions are on the strip; the other servers'
	// stay open and are reachable from the all-tabs menu (workspace.go).
	vis := a.visibleTabs()
	n := len(vis) + len(a.pages)
	cols := tabLabelMaxCols
	maxNat := tabMinW
	for _, i := range vis {
		if w := tabNaturalW(tabTitle(a.tabs[i]), cols); w > maxNat {
			maxNat = w
		}
	}
	for _, id := range a.pages {
		if w := pageTabNaturalW(pageTitle(id), cols); w > maxNat {
			maxNat = w
		}
	}
	l := tabRowLayoutFor(rowW, n, maxNat)
	a.tabRow = l
	// pos is where the tab in front sits in the row: a session's index, or the
	// sessions plus a page's index; -1 is the home tab.
	pos := -1
	for j, i := range vis {
		if i == a.activeTab {
			pos = j
			break
		}
	}
	if a.activePage != "" {
		if i := a.pageIndex(a.activePage); i >= 0 {
			pos = len(vis) + i
		}
	}
	// Bring the active tab into view when what is shown changes (another tab,
	// another count, a resized window); the user's own scrolling is left alone.
	shown := tabRowShown{tab: pos, n: n, w: rowW}
	changed := shown != a.tabShown
	a.tabShown = shown
	x := a.tabScroll.X
	if changed && pos >= 0 {
		x0 := float32(pos) * (l.tabW + tabGap)
		x1 := x0 + l.tabW
		if x1 > x+l.viewportW {
			x = x1 - l.viewportW
		}
		if x0 < x {
			x = x0
		}
	}
	x = min(max(x, 0), l.maxScroll)
	a.tabScroll.X = x
	ui.Row(c.Key("strip:tabs")).FillWidth().Height(controlH+8).
		Padding(0, 10, 0, 10).Gap(tabGap).AlignItems(ui.Center).Children(func() {
		a.homeTab(c, t)
		if l.overflow {
			a.tabNavButton(c, t, "tab:left", "chevron-left", tr("向左滚动标签"), x > 0, func() { a.scrollTabRow(-1) })
		}
		tabs := ui.ScrollHorizontal(c).Grow(1).Height(controlH).Scrollbars(false).Gap(tabGap).
			TrackScroll(&a.tabScroll)
		tabs.Children(func() {
			for _, i := range vis {
				a.sessionTab(c, t, i, l.tabW)
			}
			// Over a copy: closing a page tab cuts a.pages while the row is
			// still being built.
			for _, id := range append([]string(nil), a.pages...) {
				a.pageTab(c, t, id, l.tabW)
			}
			a.newTabButton(c, t, s)
		})
		if l.overflow {
			a.tabNavButton(c, t, "tab:right", "chevron-right", tr("向右滚动标签"), x < l.maxScroll, func() { a.scrollTabRow(1) })
			a.allTabsButton(c, t)
		}
	})
	// A tab dragged past the window's edge leaves here, once the row is built.
	if r := a.pendingTear; r != nil {
		a.pendingTear = nil
		switch {
		case r.page != "":
			a.tearOffPage(r.page, r.at)
		default:
			if i := a.tabIndex(r.tabID); i >= 0 {
				a.tearOffSession(i, r.at)
			}
		}
	}
	// The one hairline under the whole strip.
	ui.Divider(c)
}

// Tab row metrics (issue #33): the tabs shrink from what they want down to
// tabMinW to stay in the window; when even that does not fit, the row overflows
// and scrolls, and its arrows and the all-tabs menu take their room out of the
// viewport.
const (
	tabMinW         float32 = 56           // narrowest a session tab gets before the row scrolls
	tabMaxW         float32 = 180          // widest a session tab grows
	tabGap          float32 = 4            // between tabs, and between the row's parts
	tabHomeW        float32 = 36           // the pinned home tab at the left
	tabRowPad       float32 = 20           // the row's own left + right padding
	tabNewW         float32 = controlH     // the "+" at the end of the tabs
	tabNavW         float32 = controlH     // one overflow arrow
	tabAllW         float32 = controlH + 4 // the all-tabs menu
	tabLabelMaxCols         = 14           // labels are capped at this many columns, as before
)

// tabNaturalW is the width a tab wants for a label drawn in at most cols columns:
// its padding, the status dot, the text (about 7.4 DIPs a column) and the room
// the active tab's close button needs, so switching tabs never shifts the row.
func tabNaturalW(label string, cols int) float32 {
	c := labelCols(label)
	if c > cols {
		c = cols
	}
	return 16 + 11 + float32(c)*7.4 + 17
}

// pageTabNaturalW is the width a page tab wants: its padding, the page's icon,
// the name and the ✕ that closes it, in the same 7.4 DIPs a column the session
// labels use.
func pageTabNaturalW(label string, cols int) float32 {
	c := labelCols(label)
	if c > cols {
		c = cols
	}
	return 16 + 13 + 4 + float32(c)*7.4 + 4 + 14
}

// tabRowShown is what the tab row last showed: which tab was active, how many
// there were and how wide the window was. A change in any of them brings the
// active tab back into view.
type tabRowShown struct {
	tab int
	n   int
	w   float32
}

// tabRowLayout is one frame's tab row: how wide a session tab is, whether the
// row overflows, and how far it can scroll.
type tabRowLayout struct {
	tabW      float32
	overflow  bool
	viewportW float32
	contentW  float32
	maxScroll float32
}

// tabRowLayoutFor works out the tab row for a window w DIPs wide with n session
// tabs whose widest natural width is maxNat. The tabs compress down to tabMinW;
// when even that leaves no room, the row overflows: it scrolls, with two arrows
// and the all-tabs menu taking their width from the viewport.
func tabRowLayoutFor(w float32, n int, maxNat float32) tabRowLayout {
	free := w - tabRowPad - tabHomeW - tabGap // the scrolling part, with nothing else in the row
	var l tabRowLayout
	if n <= 0 {
		l.viewportW = max(free, tabMinW)
		return l
	}
	fit := (free - tabNewW - float32(n)*tabGap) / float32(n)
	l.tabW = min(max(fit, tabMinW), max(maxNat, tabMinW))
	l.overflow = fit < tabMinW
	l.viewportW = max(free, tabMinW)
	if l.overflow {
		l.viewportW = max(w-tabRowPad-tabHomeW-2*tabNavW-tabAllW-4*tabGap, tabMinW)
	}
	l.contentW = float32(n)*l.tabW + tabNewW + float32(n)*tabGap
	l.maxScroll = max(l.contentW-l.viewportW, 0)
	return l
}

// scrollTabRow scrolls the tab row one tab over, never past its ends: what the
// row's overflow arrows do (issue #33).
func (a *App) scrollTabRow(dir int) {
	l := a.tabRow
	step := l.tabW + tabGap
	a.tabScroll.X = min(max(a.tabScroll.X+float32(dir)*step, 0), l.maxScroll)
	a.invalidate()
}

// tabNavButton is one of the tab row's overflow arrows. The side with nothing
// more to show is drawn faint and does nothing.
func (a *App) tabNavButton(c *ui.Context, t *ui.Theme, key, name, label string, enabled bool, on func()) {
	color := t.TextMuted
	if !enabled {
		color = t.Border
	}
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Width(tabNavW).Height(controlH).Radius(radiusTab)
	el.Children(func() {
		ui.Icon(c, icon(name)).Size(iconSize, iconSize).TextColor(color)
	})
	if el.Hovered() && enabled {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() && enabled {
		on()
	}
}

// allTabsButton is the all-tabs menu at the right of an overflowing row: every
// open tab with its status dot, name and host, the active one checked, and a
// click switches to it (issue #33).
func (a *App) allTabsButton(c *ui.Context, t *ui.Theme) {
	label := tr("全部标签")
	btn := ui.ButtonBase(c.Key("tab:all")).Label(label).Tooltip(label).
		Width(tabAllW).Height(controlH).Radius(radiusTab)
	btn.Children(func() {
		ui.Icon(c, icon("tabs")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Icon(c, icon("chevron-down")).Size(7, 7).TextColor(t.TextMuted)
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		// The other servers' sessions stay open off the strip; picking one here
		// switches the server (its workspace comes back first) and brings the
		// session forward.
		for i := range a.tabs {
			tb := a.tabs[i]
			if tb == nil {
				continue
			}
			title := tabTitle(tb)
			text := "● " + title
			if srv := a.tabServer(tb); srv != a.curServerID() {
				text = a.serverName(srv) + " › " + text
			} else if tb.host != "" && tb.host != title {
				text += " · " + tb.host
			}
			if m.Item(text).Checked(a.activePage == "" && a.activeTab == i).Chosen() {
				a.jumpToTab(i)
			}
		}
		// The page tabs come after the sessions, in the row's own order.
		for _, id := range a.pages {
			title := pageTitle(id)
			if m.Item(title).Checked(a.activePage == id).Chosen() {
				a.activePage = id
				a.invalidate()
			}
		}
	})
}

// tabTitle is the name a tab goes by: the remote title when the shell set one,
// else the host alias (the same rule the strip and the all-tabs menu use).
func tabTitle(tb *terminalTab) string {
	if tb == nil {
		return ""
	}
	if tb.label != "" {
		return tb.label
	}
	return tb.host
}

// addServerButton is the + right after the quick connect field. With nothing
// typed it opens the empty connection form, as it always did; with text in the
// field it saves that text as a configuration (opening the form prefilled), or
// edits the saved connection the text already names.
func (a *App) addServerButton(c *ui.Context, t *ui.Theme, hosts []proto.HostInfo) {
	label := tr("添加服务器")
	switch classifyQuick(a.quick, hosts).kind {
	case quickSavedAlias, quickSavedAddr:
		label = tr("编辑连接")
	case quickTemp, quickBad:
		label = tr("保存为配置")
	}
	el := ui.ButtonBase(c.Key("strip:add")).Label(label).Tooltip(label).
		Width(inputH).Height(inputH).Radius(radiusCard)
	el.Children(func() {
		ui.Icon(c, icon("plus")).Size(20, 20).TextColor(t.TextMuted)
	})
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		a.quickPlus()
	}
}

// newTabButton is the + after the last tab: it pops up the saved servers, and
// choosing one opens its session in a new tab.
func (a *App) newTabButton(c *ui.Context, t *ui.Theme, s uiState) {
	btn := ui.ButtonBase(c.Key("strip:newtab")).Label(tr("新建标签")).
		Tooltip(tr("新建标签：选择已保存的服务器")).Width(controlH).Height(controlH).Radius(radiusTab)
	btn.Children(func() {
		ui.Icon(c, icon("newtab")).Size(iconSize, iconSize).TextColor(t.TextMuted)
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	// Dropping an open tab here puts it after the last one.
	if _, over := ui.DragOver[int](btn); over {
		btn.Background(t.SurfaceHover)
	}
	if id, ok := ui.Drop[int](btn); ok {
		a.moveTabToEnd(id)
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		hosts := favoriteOrder(s.hosts, a.bookmarkOrder())
		if len(hosts) == 0 {
			m.Item(tr("还没有保存的连接")).Disabled(true)
		}
		// Group the servers, so a long catalogue stays findable. With no named
		// groups at all, keep the old flat list: nesting would only add a
		// pointless submenu.
		sections := groupSections(s.groups, hosts, false)
		named := false
		for _, g := range sections {
			if g.name != "" {
				named = true
				break
			}
		}
		for _, g := range sections {
			if len(g.hosts) == 0 {
				continue
			}
			if !named {
				for _, h := range g.hosts {
					if m.Item(h.Alias).Trailing(h.User + "@" + h.Addr).Chosen() {
						a.openTerminal(h.Alias)
					}
				}
				continue
			}
			m.Submenu(fmt.Sprintf("%s (%d)", groupLabel(g.name), len(g.hosts)), func(sub *ui.Menu) {
				for _, h := range g.hosts {
					if sub.Item(h.Alias).Trailing(h.User + "@" + h.Addr).Chosen() {
						a.openTerminal(h.Alias)
					}
				}
			})
		}
		if len(hosts) > 0 {
			m.Separator()
		}
		for _, sh := range a.localShellChoices() {
			if m.Item(tr("本地 · ") + tr(sh.Label)).Chosen() {
				a.openLocalTerminal(sh)
			}
		}
		// The pages are not in this menu: they are buttons on the title bar
		// (views.go tabStrip, grouped), so this menu stays the connections.
		m.Separator()
		if m.Item(tr("添加服务器…")).Chosen() {
			a.openEditor("")
		}
		if m.Item(tr("管理服务器…")).Chosen() {
			a.openServers()
		}
		if m.Item(tr("导入 ~/.ssh/config")).Chosen() {
			a.importSSHConfig()
		}
		m.Separator()
		if m.Item(tr("设置…")).Chosen() {
			a.openSettings()
		}
	})
}

// stripGroup wraps a few actions with a hairline on the left, so the strip
// reads as groups instead of one row of icons.
func (a *App) stripGroup(c *ui.Context, t *ui.Theme, build func()) {
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(1).Height(16).Background(t.Border).Margin(0, gapTight)
		ui.Row(c).Gap(gapTight).AlignItems(ui.Center).Children(build)
	})
}

// stripButton is a flat icon control: no plate, no border, just the glyph.
// The label carries the meaning for assistive technology and tests; the tooltip
// adds the key when the action has a shortcut.
//
// It is the menu row's icon control — a flat glyph on the title bar, not an
// inline text button of a panel: the four button states of ctButton (plain,
// primary, row, row danger) are for the actions inside panels, so this one
// keeps its own shape (audit P2-3 boundary).
func (a *App) stripButton(c *ui.Context, t *ui.Theme, id, name, label string, color ui.Color, on func()) {
	el := ui.ButtonBase(c.Key("strip:" + id)).Label(label).Tooltip(withShortcut(label, "strip:"+id)).
		Width(controlH).Height(controlH).Radius(radiusTab)
	el.Children(func() {
		ui.Icon(c, icon(name)).Size(iconSize, iconSize).TextColor(color)
	})
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		on()
		// A strip button opens a page tab: the terminal keeps the keyboard
		// for when the human comes back to it (issue #20) — while a page is
		// in front the request simply lapses at the end of the frame.
		a.askTerminalFocus()
	}
}

// pageOffered reports whether the menu row draws a button for the page: the
// same gate the page list always had (pageMenuIDs: the device's caps, and the
// Copilot only when it is usable).
func (a *App) pageOffered(id string) bool {
	for _, pid := range a.pageMenuIDs() {
		if pid == id {
			return true
		}
	}
	return false
}

// stripPageKey is the strip button's id for a page: the id its shortcut uses
// (strip:ops, strip:audit, ...), so the tooltip names the same key.
func stripPageKey(id string) string {
	if k := pageShortcutID(id); k != "" {
		const p = "strip:"
		if len(k) > len(p) && k[:len(p)] == p {
			return k[len(p):]
		}
		return k
	}
	return id
}

// stripPageButton is one page's button on the menu row: the page's icon and
// title, the accent colour while the page is in front, and openPageByID — the
// same opener the new-tab menu's page list called.
func (a *App) stripPageButton(c *ui.Context, t *ui.Theme, id string) {
	color := t.TextMuted
	if a.activePage == id {
		color = t.Accent
	}
	a.stripButton(c, t, stripPageKey(id), pageIcon(id), pageTitle(id), color, func() { a.openPageByID(id) })
}

// stripPageGroup draws one group of page buttons on the menu row: only the
// pages this device may open, hairline-separated from their neighbours. A
// group with nothing to show draws nothing (no stray divider).
func (a *App) stripPageGroup(c *ui.Context, t *ui.Theme, ids ...string) {
	show := make([]string, 0, len(ids))
	for _, id := range ids {
		if a.pageOffered(id) {
			show = append(show, id)
		}
	}
	if len(show) == 0 {
		return
	}
	a.stripGroup(c, t, func() {
		for _, id := range show {
			a.stripPageButton(c, t, id)
		}
	})
}

// homeTab is the pinned first tab: it always exists, cannot be closed, and
// clicks back to the home page from any session or page. It sits outside the
// scrolling part of the row, so it never scrolls away (issue #33).
func (a *App) homeTab(c *ui.Context, t *ui.Theme) {
	home := a.activePage == "" && a.activeTab < 0
	color := t.TextMuted
	if home {
		color = t.Text
	}
	row := ui.Row(c.Key("tab:home")).Label(tr("主页")).Tooltip(withShortcut(tr("主页"), "tab:home")).Gap(4).
		Width(tabHomeW).Height(controlH).Padding(9, 0).AlignItems(ui.Center).Radius(3).
		BorderWidth(0, 0, 2, 0).BorderColor(ui.Transparent)
	row.Children(func() {
		ui.Icon(c, icon("home")).Size(iconSize, iconSize).TextColor(color)
	})
	// Same emphasis as the sessions: a 2px ink bar under the active tab.
	switch {
	case home:
		row.BorderColor(t.Text)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.activeTab = -1
		a.activePage = ""
		a.invalidate()
	}
}

// sessionTab is one open tab: click to switch, × to close it. One tab is one
// session (its own id is the drag id). It is tabW wide (issue #33): narrow rows
// compress every tab to the same width and the label elides with it, while the
// tooltip and the accessible name keep the whole name.
func (a *App) sessionTab(c *ui.Context, t *ui.Theme, idx int, tabW float32) {
	tb := a.tabs[idx]
	if tb == nil {
		return
	}
	active := a.activePage == "" && a.activeTab == idx
	label := tabTitle(tb)
	var labelEl ui.Element
	row := ui.Row(c.Key(tabKey(tb))).Label(tr("切换到 ")+label).
		Tooltip(label+" · "+tr("拖动可排序；右键可断开")).
		Gap(3).Width(tabW).Height(controlH).Padding(8, 0).Radius(3).
		BorderWidth(0, 0, 2, 0).BorderColor(ui.Transparent)
	// The tab is a drag source carrying its stable id, and every other tab is
	// a drop target: the half the pointer is on chooses before or after it.
	row.Drag(tb.id)
	overID, over := ui.DragOver[int](row)
	dropID, dropped := ui.Drop[int](row)
	dropAfter := false
	if over && overID != tb.id {
		if x, _, ok := row.PointerPosition(); ok {
			dropAfter = x > row.Bounds().W/2
		}
		a.tabDrop = tabDropTarget{id: tb.id, after: dropAfter}
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item(tr("新会话（复制标签）")).Chosen() {
			a.duplicateTab(tb)
		}
		if tb.temp != nil && m.Item(tr("保存为配置…")).Chosen() {
			a.promoteTemp(tb)
		}
		// The split items (split.go): this tab takes one pane of the content
		// area and a new tab page takes the other.
		m.Separator()
		if m.Item(withShortcut(tr("左右分屏"), "pane:split_right")).Chosen() {
			a.splitArea(splitLR)
		}
		if m.Item(withShortcut(tr("上下分屏"), "pane:split_down")).Chosen() {
			a.splitArea(splitTB)
		}
		m.Separator()
		if m.Item(tr("断开")).Chosen() {
			a.closeTabByID(tb.id)
		}
	})
	row.Children(func() {
		dot := t.TextMuted
		switch tb.status {
		case tabLive:
			dot = t.Success
		case tabFailed:
			dot = t.Danger
		}
		ui.Text(c, "●").FontSize(7).TextColor(dot)
		// The text keeps the whole (shortened) label string — the tooltip and
		// the tests read it — and SingleLine clips it with an ellipsis when the
		// compressed tab is too narrow for it (issue #33).
		labelEl = ui.Text(c, shortLabel(label, tabLabelMaxCols)).FontSize(fontBody).SingleLine().Grow(1).Shrink(1)
		if active {
			labelEl = labelEl.Bold().TextColor(t.Text)
		} else {
			labelEl = labelEl.TextColor(t.TextMuted)
		}
		// Only the active tab carries a close button: it keeps every tab
		// narrow, and an inactive one closes from its right-click menu.
		if active {
			closeBtn := ui.ButtonBase(c.Key("close")).Label(tr("断开 ") + tb.host).
				Tooltip(withShortcut(tr("断开 ")+tb.host, "tab:close")).Width(14).Height(14).Radius(3)
			closeBtn.Children(func() {
				ui.Icon(c, icon("x")).Size(9, 9).TextColor(t.TextMuted)
			})
			if closeBtn.Hovered() {
				closeBtn.Background(t.SurfacePressed)
			}
			if closeBtn.Clicked() {
				a.closeTab(idx)
				return
			}
		}
		if over && overID != tb.id {
			// The accent bar shows where the tab would land.
			bar := ui.Box(c).Absolute().Top(4).Bottom(4).Width(2).Background(t.Accent)
			if dropAfter {
				bar.Right(0)
			} else {
				bar.Left(0)
			}
		}
	})
	if dropped {
		after := a.tabDrop.id == tb.id && a.tabDrop.after
		a.tabDrop = tabDropTarget{}
		a.moveTab(dropID, tb.id, after)
	}
	// A drag let go past the window's edge: the tab leaves the main window
	// for a window of its own (detached.go). The point is in the window's
	// coordinates; mygo's drag reports it even outside the window.
	if at, ok := row.DragMissed(); ok && outsideWindow(c, at) {
		a.pendingTear = &tearOff{tabID: tb.id, at: at}
	}
	// Flat, like the home tab: ink color and an underline mark the active one.
	switch {
	case active:
		row.BorderColor(t.Text)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() || labelEl.Clicked() {
		a.activeTab = idx
		a.activePage = ""
		a.askTerminalFocus()
		a.invalidate()
	}
}

// pageTab is one open page on the strip: the page's icon, its name and a ✕,
// the way a browser shows a page that is not a session. A click brings the
// page to the front, the ✕ closes the tab (the page's state stays on the App),
// and the tab is a drag source of its own so it can be dragged out into a
// window (detached.go) without the session tabs taking it for a reorder.
func (a *App) pageTab(c *ui.Context, t *ui.Theme, id string, tabW float32) {
	active := a.activePage == id
	title := pageTitle(id)
	var labelEl ui.Element
	row := ui.Row(c.Key("pagetab:"+id)).Label(tr("切换到 ")+title).
		Tooltip(title+" · "+tr("单击切换到该页面；拖出窗口可拆成独立窗口")).
		Gap(4).Width(tabW).Height(controlH).Padding(8, 0).Radius(3).
		BorderWidth(0, 0, 2, 0).BorderColor(ui.Transparent)
	row.Drag(pageDrag(id))
	row.Children(func() {
		iconColor := t.TextMuted
		if active {
			iconColor = t.Accent
		}
		ui.Icon(c, icon(pageIcon(id))).Size(13, 13).TextColor(iconColor)
		labelEl = ui.Text(c, shortLabel(title, tabLabelMaxCols)).FontSize(fontBody).SingleLine().Grow(1).Shrink(1)
		if active {
			labelEl = labelEl.Bold().TextColor(t.Accent)
		} else {
			labelEl = labelEl.TextColor(t.TextMuted)
		}
		// A page tab always carries its ✕: no shell is running in a page, and
		// closing it loses no state.
		closeLabel := tr("关闭页面 ") + title
		closeBtn := ui.ButtonBase(c.Key("close")).Label(closeLabel).Tooltip(closeLabel).
			Width(14).Height(14).Radius(3)
		closeBtn.Children(func() {
			ui.Icon(c, icon("x")).Size(9, 9).TextColor(t.TextMuted)
		})
		if closeBtn.Hovered() {
			closeBtn.Background(t.SurfacePressed)
		}
		if closeBtn.Clicked() {
			a.closePage(id)
			return
		}
	})
	if at, ok := row.DragMissed(); ok && outsideWindow(c, at) {
		a.pendingTear = &tearOff{page: id, at: at}
	}
	switch {
	case active:
		row.BorderColor(t.Accent)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() || labelEl.Clicked() {
		a.activePage = id
		a.invalidate()
	}
}

// pageDrag is the drag value of a page tab: a type of its own, so the session
// tabs (which drag and accept ints, to reorder) never take a page for a tab to
// move. A page tab is only ever dragged out into a window of its own.
type pageDrag string

// labelCols is how many terminal columns s takes: wide (CJK) runes are two,
// the rest one. It is what shortLabel cuts with.
func labelCols(s string) int {
	width := 0
	for _, r := range s {
		if r >= 0x1100 {
			width += 2
		} else {
			width++
		}
	}
	return width
}

// shortLabel keeps a tab narrow: labels longer than maxCols columns (CJK counts
// two) end in an ellipsis, so a long remote title cannot eat the strip.
func shortLabel(s string, maxCols int) string {
	var out []rune
	width := 0
	for _, r := range s {
		w := 1
		if r >= 0x1100 {
			w = 2
		}
		if width+w > maxCols {
			return string(out) + "…"
		}
		out = append(out, r)
		width += w
	}
	return s
}

// tabKey names a tab's strip element: its id.
func tabKey(tb *terminalTab) string {
	return "tab:" + tb.host + ":" + strconv.Itoa(tb.id)
}

// --- start page --------------------------------------------------------------
//
// The start page is deliberately almost empty: connections live in the tab
// strip, so all it holds is the one field that creates a new one.

func (a *App) startPage(c *ui.Context, t *ui.Theme, s uiState) {
	// The field sits a little above the middle; the history grows under it.
	ui.Column(c).Fill().AlignItems(ui.Center).Children(func() {
		ui.Spacer(c).Grow(2)
		ui.Column(c).Width(560).Gap(gapMid).Children(func() {
			// The brand, then the one field that makes a connection.
			ui.Row(c).Gap(10).AlignItems(ui.Center).Margin(0, 0, 0, gapSmall).Children(func() {
				logoMark(c, 34)
				ui.Column(c).Gap(1).Children(func() {
					ui.Text(c, "hufu-ssh").FontSize(fontPage).Bold()
					ui.Text(c, tr("虎符合一，凭据不出本机")).
						FontSize(fontMicro).TextColor(t.TextMuted)
				})
			})
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				field := ui.TextInput(c.Key("quick"), &a.quick).
					Placeholder("user@host").
					Height(inputH).
					FontSize(fontBody).Grow(1)
				// A pane that has just been split off is the new-tab page and
				// takes the keyboard (splitArea): the field is ready to type in.
				if a.focusQuick {
					field = field.AutoFocus()
					a.focusQuick = false
				}
				if field.Submitted() {
					a.quickEnter()
				}
				a.addServerButton(c, t, s.hosts)
			})
			ui.Text(c, a.quickHint(s.hosts)).FontSize(fontSmall).TextColor(t.TextMuted)
			if notice := a.crashNotice(); notice != "" {
				ui.Text(c, notice).FontSize(fontSmall).TextColor(t.Warning)
			}
			a.flashLine(c, t)
			a.localShellRow(c, t)
			a.hostList(c, t, s)
		})
		ui.Spacer(c).Grow(3)
	})
}

// hostList is the home page's list of saved connections: the ones used
// recently first, with when, then the rest in catalogue order. Tabs are
// transient, so this list is how a closed connection is opened again.
func (a *App) hostList(c *ui.Context, t *ui.Theme, s uiState) {
	if len(s.hosts) == 0 {
		return
	}
	last := make(map[string]recentConn, len(s.recent))
	for _, r := range s.recent {
		last[r.Alias] = r
	}

	var used, rest []proto.HostInfo
	for _, h := range favoriteOrder(s.hosts, a.bookmarkOrder()) {
		if _, ok := last[h.Alias]; ok {
			used = append(used, h)
		} else {
			rest = append(rest, h)
		}
	}
	sort.SliceStable(used, func(i, j int) bool {
		return last[used[i].Alias].At.After(last[used[j].Alias].At)
	})

	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, tr("连接")).FontSize(fontSmall).TextColor(t.TextMuted).Margin(0, gapSmall, 0, 0)
		for _, h := range append(used, rest...) {
			r := last[h.Alias]
			row := ui.ButtonBase(c.Key("host:"+h.Alias)).Label(tr("连接 ")+h.Alias).
				FillWidth().Gap(gapSmall).Height(controlH).Padding(10, 0).Radius(radiusTab)
			row.Children(func() {
				ui.Text(c, h.Alias).FontSize(fontBody)
				ui.Text(c, h.User+"@"+h.Addr).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.Spacer(c)
				if !r.At.IsZero() {
					ui.Text(c, shortAgo(r.At)).FontSize(fontMicro).TextColor(t.TextMuted)
				}
			})
			if row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() {
				a.openTerminal(h.Alias)
			}
		}
	})
}

// shortAgo renders a connection time the way a history list does.
func shortAgo(tm time.Time) string {
	d := time.Since(tm)
	switch {
	case d < time.Minute:
		return tr("刚刚")
	case d < time.Hour:
		return fmt.Sprintf(tr("%d 分钟前"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(tr("%d 小时前"), int(d.Hours()))
	default:
		return tm.Local().Format("01-02 15:04")
	}
}

// --- locked ------------------------------------------------------------------

func (a *App) unlockPane(c *ui.Context, t *ui.Theme, ph phase, needsVault bool, errMsg string) {
	ui.Column(c).Fill().Center().Children(func() {
		ui.Column(c).Width(470).Padding(paddingSheet).Radius(radiusSheet).Gap(gapMid).
			Background(t.Surface).Border(1, t.Border).Shadow(0, 10, 32, 0, shadow(t)).Children(func() {
			title := tr("解锁 vault")
			if needsVault {
				title = tr("创建 vault")
			}
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				logoMark(c, 30)
				ui.Text(c, title).FontSize(fontPage).Bold()
			})
			ui.Text(c, tr("主密码只用于在本机解开加密的服务器配置，不会发送给任何模型。")).
				FontSize(fontBody).TextColor(t.TextMuted)

			label := tr("解锁")
			if needsVault {
				label = tr("创建并解锁")
			}
			var password, confirm ui.Element
			if needsVault {
				password = ui.TextInput(c.Key("password"), &a.password).
					Placeholder(tr("主密码")).Password().AutoFocus()
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					confirm = ui.TextInput(c.Key("confirm"), &a.confirm).
						Placeholder(tr("再次输入主密码")).Password().Grow(1)
					a.unlockButton(c, label, ph)
				})
			} else {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					password = ui.TextInput(c.Key("password"), &a.password).
						Placeholder(tr("主密码")).Password().AutoFocus().Grow(1)
					a.unlockButton(c, label, ph)
				})
			}

			if ph == phaseUnlocking {
				ui.Text(c, tr("正在派生密钥…")).FontSize(fontBody).TextColor(t.TextMuted)
			}
			if password.Submitted() || confirm.Submitted() {
				a.unlock()
			}
			if errMsg != "" {
				ui.Text(c, errMsg).FontSize(fontBody).TextColor(t.Danger)
			}
			if needsVault {
				ui.Text(c, tr("首次启动会直接创建加密的 vault，不会写出任何明文配置。")).
					FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
	})
}

// unlockButton is the button that follows the password field, as a search
// field's button does.
func (a *App) unlockButton(c *ui.Context, label string, ph phase) {
	if ui.PrimaryButton(c.Key("unlock"), label).
		Disabled(ph == phaseUnlocking).Clicked() {
		a.unlock()
	}
}

// approvalTitle names a pending action for the popup.
func approvalTitle(ap proto.Approval) string {
	verb := map[string]string{
		proto.OpExec:     tr("执行命令"),
		proto.OpUpload:   tr("上传文件"),
		proto.OpDownload: tr("下载文件"),
	}[ap.Op]
	if verb == "" {
		verb = ap.Op
	}
	if ap.Elevated {
		verb += tr("（提权）")
	}
	return ap.Host + " · " + verb
}
