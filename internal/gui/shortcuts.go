package gui

import (
	"context"
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// This file is the keyboard: one table holds every window-level shortcut, and
// the same table is used to register them, to tell the buttons their keys in a
// tooltip, and to draw the shortcuts page in the settings window.
//
// The rule for choosing a key: a window shortcut claims the key before the
// focused element sees it (see shortcuts in views.go), so a key a shell or a
// full-screen program needs is never bound. Everything lives in the Ctrl+Shift
// and Ctrl+Alt families: no Ctrl+C/D/Z/\ or Ctrl+R/W/L, no plain Esc or F5
// while a terminal is showing, and nothing the terminal widget itself binds
// (Ctrl+Shift+C/V/A/K, Ctrl+Shift+Home/End/PageUp/PageDown, Ctrl+=/-/0).

// guiShortcut is one window-level binding.
type guiShortcut struct {
	// id names the action for the tooltip lookup: the panel buttons use their
	// mode key ("mode:files"), the strip buttons "strip:"+their id.
	id string
	// what is the Chinese source string for the action; with n set it is a
	// format string taking the tab number.
	what string
	n    int
	// keys is how the combination reads in tooltips and in the shortcuts page.
	keys string
	mods ui.Modifiers
	key  ui.Key
	run  func(a *App)
}

// label is the action in the current language.
func (s guiShortcut) label() string {
	if s.n > 0 {
		return fmt.Sprintf(tr(s.what), s.n)
	}
	return tr(s.what)
}

// The window-opening actions are called through variables so the shortcut tests
// can record which window a key asked for: the windows themselves need a real
// window, which headless tests do not have.
var (
	shortcutOpenSettings  = func(a *App) { a.openSettings() }
	shortcutOpenServers   = func(a *App) { a.openServers() }
	shortcutOpenActivity  = func(a *App) { a.openActivity() }
	shortcutOpenCompleter = func(a *App) { a.openCompleterPanel() }
	shortcutOpenOps       = func(a *App) { a.openOps() }
)

// guiShortcutList is the table. It is built once: labels are translated when
// drawn, so switching the language needs no rebuild. It is filled in init
// because a row of the table calls a window-opening action, whose window's own
// view calls withShortcut, which reads this table: as a variable initializer
// that would be an initialization cycle.
var guiShortcutList []guiShortcut

func init() { guiShortcutList = buildGuiShortcuts() }

func buildGuiShortcuts() []guiShortcut {
	var out []guiShortcut
	add := func(s guiShortcut) { out = append(out, s) }

	// Tabs.
	add(guiShortcut{id: "tab:next", what: "下一个标签", keys: "Ctrl+Tab",
		mods: ui.Ctrl, key: ui.KeyTab, run: func(a *App) { a.cycleTab(1) }})
	add(guiShortcut{id: "tab:prev", what: "上一个标签", keys: "Ctrl+Shift+Tab",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyTab, run: func(a *App) { a.cycleTab(-1) }})
	add(guiShortcut{id: "tab:home", what: "新建标签页（回首页）", keys: "Ctrl+Shift+T",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyT, run: func(a *App) { a.shortcutHome() }})
	add(guiShortcut{id: "tab:close", what: "关闭当前标签", keys: "Ctrl+Shift+W",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyW, run: func(a *App) { a.shortcutCloseTab() }})
	// Tab by number: Ctrl+Alt+digit, as Windows Terminal switches tabs. The
	// Ctrl+Shift digits belong to the panes, and Alt+digit alone would steal
	// readline's digit-argument from the shell.
	for i, k := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9} {
		n := i + 1
		add(guiShortcut{
			id: "tab:goto" + strconv.Itoa(n), what: "切换到第 %d 个标签", n: n,
			keys: "Ctrl+Alt+" + strconv.Itoa(n), mods: ui.Ctrl | ui.Alt, key: k,
			run: func(a *App) { a.shortcutGotoTab(n) },
		})
	}

	// The panes of the session in front, in toolbar order: Ctrl+Shift+1..5.
	// The sixth slot, Ctrl+Shift+6, is the 运维 window (issue #37): it is
	// opened from the title bar menu, so its shortcut lives with the global
	// windows below, under the strip button's id "strip:ops" — withShortcut
	// then puts the key in the button's tooltip too.
	panes := []struct {
		id, what, keys string
		key            ui.Key
		want           tabMode
		show           func(*App, *terminalTab)
	}{
		{"mode:term", "终端面板", "Ctrl+Shift+1", ui.Key1, modeTerminal, func(a *App, tb *terminalTab) { a.showTerminal(tb) }},
		{"mode:files", "文件面板", "Ctrl+Shift+2", ui.Key2, modeFiles, func(a *App, tb *terminalTab) { a.showFiles(tb) }},
		{"mode:fw", "转发面板", "Ctrl+Shift+3", ui.Key3, modeForward, func(a *App, tb *terminalTab) { a.showForward(tb) }},
		{"mode:mon", "详情面板", "Ctrl+Shift+4", ui.Key4, modeMonitor, func(a *App, tb *terminalTab) { a.showMonitor(tb) }},
		{"mode:ct", "容器面板", "Ctrl+Shift+5", ui.Key5, modeContainer, func(a *App, tb *terminalTab) { a.showContainer(tb) }},
	}
	for _, p := range panes {
		p := p
		add(guiShortcut{id: p.id, what: p.what, keys: p.keys, mods: ui.Ctrl | ui.Shift, key: p.key,
			run: func(a *App) { a.shortcutShowPane(p.want, p.show) }})
	}

	// Refresh: F5's action, on a key a terminal never wants.
	add(guiShortcut{id: "pane:refresh", what: "刷新当前面板", keys: "Ctrl+Shift+R",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyR, run: func(a *App) { a.shortcutRefresh() }})

	// Split panes (issue #26): the backslash and the hyphen draw the divider
	// they make; Ctrl+Alt+Shift with an arrow moves between the panes, so the
	// plain Ctrl+Alt+arrows (which a desktop takes for itself) stay free.
	// Ctrl+Shift+M for enlarge, not Z: Cmd+Shift+Z is a text field's redo.
	add(guiShortcut{id: "pane:split_right", what: "左右分屏", keys: "Ctrl+Shift+\\",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyBackslash, run: func(a *App) { a.splitActivePane(splitLR) }})
	add(guiShortcut{id: "pane:split_down", what: "上下分屏", keys: "Ctrl+Shift+-",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyMinus, run: func(a *App) { a.splitActivePane(splitTB) }})
	add(guiShortcut{id: "pane:focus_left", what: "焦点移到左边的分屏", keys: "Ctrl+Alt+Shift+Left",
		mods: ui.Ctrl | ui.Alt | ui.Shift, key: ui.KeyLeft, run: func(a *App) { a.focusPane(splitLR, false) }})
	add(guiShortcut{id: "pane:focus_right", what: "焦点移到右边的分屏", keys: "Ctrl+Alt+Shift+Right",
		mods: ui.Ctrl | ui.Alt | ui.Shift, key: ui.KeyRight, run: func(a *App) { a.focusPane(splitLR, true) }})
	add(guiShortcut{id: "pane:focus_up", what: "焦点移到上边的分屏", keys: "Ctrl+Alt+Shift+Up",
		mods: ui.Ctrl | ui.Alt | ui.Shift, key: ui.KeyUp, run: func(a *App) { a.focusPane(splitTB, false) }})
	add(guiShortcut{id: "pane:focus_down", what: "焦点移到下边的分屏", keys: "Ctrl+Alt+Shift+Down",
		mods: ui.Ctrl | ui.Alt | ui.Shift, key: ui.KeyDown, run: func(a *App) { a.focusPane(splitTB, true) }})
	add(guiShortcut{id: "pane:close", what: "关闭当前分屏", keys: "Ctrl+Shift+X",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyX, run: func(a *App) { a.closePane(a.activeTerminal()) }})
	add(guiShortcut{id: "pane:zoom", what: "放大或还原当前分屏", keys: "Ctrl+Shift+M",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyM, run: func(a *App) { a.toggleZoom() }})

	// Windows and panels outside the tab.
	add(guiShortcut{id: "strip:settings", what: "设置", keys: "Ctrl+Shift+E",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyE, run: func(a *App) { shortcutOpenSettings(a) }})
	add(guiShortcut{id: "strip:servers", what: "服务器管理", keys: "Ctrl+Shift+S",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyS, run: func(a *App) { shortcutOpenServers(a) }})
	add(guiShortcut{id: "strip:audit", what: "活动日志", keys: "Ctrl+Shift+L",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyL, run: func(a *App) { shortcutOpenActivity(a) }})
	// 脚本库 is the sixth slot of the Ctrl+Shift digits (issue #37): the window
	// took over the key the ops pane used to hold.
	add(guiShortcut{id: "strip:ops", what: "脚本库", keys: "Ctrl+Shift+6",
		mods: ui.Ctrl | ui.Shift, key: ui.Key6, run: func(a *App) { shortcutOpenOps(a) }})
	// H for history: K is the terminal's clear-screen, C its copy, V its paste.
	add(guiShortcut{id: "strip:complete", what: "命令补全", keys: "Ctrl+Shift+H",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyH, run: func(a *App) { shortcutOpenCompleter(a) }})
	add(guiShortcut{id: "strip:copilot", what: "AI Copilot 面板", keys: "Ctrl+Shift+A",
		mods: ui.Ctrl | ui.Shift, key: ui.KeyA, run: func(a *App) {
			a.aiPanel.open = !a.aiPanel.open
			if !a.aiPanel.open {
				// The panel's field took the keyboard: the terminal takes it back
				// (issue #20).
				a.askTerminalFocus()
			}
		}})
	return out
}

// shortcutHint is the key combination bound to an action id, or "" if the
// action has no shortcut.
func shortcutHint(id string) string {
	for _, s := range guiShortcutList {
		if s.id == id {
			return s.keys
		}
	}
	return ""
}

// withShortcut appends the key to a button's tooltip, as the menus of a
// desktop app do: "详情 (Ctrl+Shift+4)". An action without a shortcut keeps its
// label alone.
func withShortcut(label, id string) string {
	if k := shortcutHint(id); k != "" {
		return label + " (" + k + ")"
	}
	return label
}

// --- the actions -----------------------------------------------------------------

// shortcutHome goes back to the start page, where a new connection is made:
// the tab strip's "+" opens the same page in the end. It is a tab key like
// Ctrl+Tab, so a page in front is left behind: the start page shows, instead of
// only changing the activeTab the page is covering.
func (a *App) shortcutHome() {
	if a.activeTab == -1 && a.activePage == "" {
		return
	}
	a.activeTab = -1
	if a.activePage != "" {
		a.activePage = ""
		a.askTerminalFocus()
	}
	a.invalidate()
}

// shortcutCloseTab closes the tab in front (Ctrl+Shift+W). A page in front is
// the tab in front, so it closes that page's tab rather than the session behind
// it (which the user is not looking at).
func (a *App) shortcutCloseTab() {
	if a.activePage != "" {
		a.closePage(a.activePage)
		return
	}
	if i := a.activeTab; i >= 0 && i < len(a.tabs) {
		a.closeTab(i)
	}
}

// shortcutGotoTab switches to the nth session tab, 1-based. A number past the
// last tab does nothing. Like Ctrl+Tab it leaves a page in front (the session it
// names is what shows), and it comes back to a session that is already the
// activeTab when a page is covering it.
func (a *App) shortcutGotoTab(n int) {
	if n < 1 || n > len(a.tabs) {
		return
	}
	if a.activeTab == n-1 && a.activePage == "" {
		return
	}
	a.activeTab = n - 1
	if a.activePage != "" {
		a.activePage = ""
		a.askTerminalFocus()
	}
	a.invalidate()
}

// shortcutShowPane switches the tab in front to a pane, as its toolbar button
// does: the remote panes do not exist for a local shell, and the pane already
// showing ignores the key.
func (a *App) shortcutShowPane(want tabMode, show func(*App, *terminalTab)) {
	tb := a.activeTerminal()
	if tb == nil {
		return
	}
	if want != modeTerminal && tb.isLocal() {
		return
	}
	if tb.mode() == want {
		return
	}
	show(a, tb)
}

// shortcutRefresh reloads the pane in front, as F5 does. The terminal has
// nothing to reload, and on the start page there is no pane.
func (a *App) shortcutRefresh() {
	tb := a.activeTerminal()
	if tb == nil {
		return
	}
	switch tb.mode() {
	case modeFiles:
		a.refreshTree(tb, sideLocal)
		a.refreshTree(tb, sideRemote)
	case modeMonitor:
		a.refreshMonitor(context.Background(), tb)
	case modeForward:
		a.invalidate()
	case modeContainer:
		a.refreshContainers(tb)
	}
}

// --- the shortcuts page in the settings window -----------------------------------

// shortcutGroups is the overview: the same bindings as the table, in the order
// a person reads them. Every registered key must appear here — the test checks
// the two against each other.
var shortcutGroups = []struct {
	title string
	rows  [][2]string // what, keys
}{
	{"标签", [][2]string{
		{"下一个标签", "Ctrl+Tab"},
		{"上一个标签", "Ctrl+Shift+Tab"},
		{"新建标签页（回首页）", "Ctrl+Shift+T"},
		{"关闭当前标签", "Ctrl+Shift+W"},
		{"切换到第 N 个标签", "Ctrl+Alt+1 … Ctrl+Alt+9"},
	}},
	{"面板（当前会话）", [][2]string{
		{"终端面板", "Ctrl+Shift+1"},
		{"文件面板", "Ctrl+Shift+2"},
		{"转发面板", "Ctrl+Shift+3"},
		{"详情面板", "Ctrl+Shift+4"},
		{"容器面板", "Ctrl+Shift+5"},
		{"刷新当前面板", "Ctrl+Shift+R"},
	}},
	{"分屏", [][2]string{
		{"左右分屏", "Ctrl+Shift+\\"},
		{"上下分屏", "Ctrl+Shift+-"},
		{"焦点移到左边的分屏", "Ctrl+Alt+Shift+Left"},
		{"焦点移到右边的分屏", "Ctrl+Alt+Shift+Right"},
		{"焦点移到上边的分屏", "Ctrl+Alt+Shift+Up"},
		{"焦点移到下边的分屏", "Ctrl+Alt+Shift+Down"},
		{"关闭当前分屏", "Ctrl+Shift+X"},
		{"放大或还原当前分屏", "Ctrl+Shift+M"},
	}},
	{"全局", [][2]string{
		{"设置", "Ctrl+Shift+E"},
		{"服务器管理", "Ctrl+Shift+S"},
		{"活动日志", "Ctrl+Shift+L"},
		{"脚本库", "Ctrl+Shift+6"},
		{"命令补全", "Ctrl+Shift+H"},
		{"AI Copilot 面板", "Ctrl+Shift+A"},
	}},
}

// shortcutSettings is the keyboard page of the settings window.
func (a *App) shortcutSettings(c *ui.Context, t *ui.Theme) {
	ui.Text(c, tr("这些键在窗口级生效，焦点在哪里都管用；终端聚焦时也能用，但不占用 shell 和全屏程序需要的键（Ctrl+C / Ctrl+R / Ctrl+W / Ctrl+L、Esc、F5 等）。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
	for _, g := range shortcutGroups {
		section(c, t, tr(g.title))
		for _, r := range g.rows {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr(r[0])).FontSize(fontBody).Grow(1)
				ui.Text(c, r[1]).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted)
			})
		}
	}
}
