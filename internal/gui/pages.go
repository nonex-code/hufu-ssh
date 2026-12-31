package gui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The standalone pages (settings, the server manager, the script library, the
// activity log, the completion panel, the help — and the AI Copilot) are not
// windows of their own: each one is a page tab in the main window's tab strip,
// beside the home tab and the sessions. A page tab can be dragged out into a
// window of its own again (detached.go), and a second click on the menu button
// only brings the page tab that is already open to the front.
//
// The clusters are not a page of their own: a cluster is a group of servers, so
// its section lives in the server manager page (servers.go: serverClusterSection)
// and its state stays on the App, one per server (a.clusterSts).
//
// The AI Copilot is the one page that also has a second form: the sidebar
// beside the sessions (a.aiPanel.open, ui.SplitPercent in views.go). The page
// tab is what the menu button and Ctrl+Shift+A open; the sidebar is switched
// from the page's own header (停靠为侧栏 / 取消侧栏), so no button does two
// different things.
//
// The page's own state stays on the App (a.settingsTab, a.ops, a.clusterSts,
// a.completerUI, a.hostsUI, the activity filter, the help state, a.aiPanel), so
// closing the tab and opening it again — or tearing it out and closing that
// window — loses nothing but the tab. The state that belongs to one server
// rather than to the page (the open rows, the settings tab, the filters, the
// library and cluster states) is kept per server in the workspace
// (workspace.go).
const (
	pageSettings  = "settings"
	pageServers   = "servers"
	pageOps       = "ops"
	pagePolicy    = "policy"
	pageActivity  = "activity"
	pageCompleter = "completer"
	pageHelp      = "help"
	pageCopilot   = "copilot"
	// The pages the server/client design adds (design #109/#112): the servers
	// this window can switch between, the approval inbox, and the cross-host
	// monitor. pageServer is this client's own list of servers (servers.json)
	// and the one place a server is paired or forgotten, so it is client-local
	// (connstate.go: pageClientLocal).
	pageServer  = "server"
	pageInbox   = "inbox"
	pageMonitor = "monitor"
)

// pageIDs is every page a tab can show, in the order the tab tests walk them.
var pageIDs = []string{pageSettings, pageServers, pageOps, pagePolicy, pageActivity, pageCompleter, pageHelp, pageCopilot, pageServer, pageInbox, pageMonitor}

// pageTitle is the name a page goes by: the tab label, the window title while
// it is in front, and the title of a window it is torn out into.
func pageTitle(id string) string {
	switch id {
	case pageSettings:
		return tr("设置")
	case pageServers:
		// The design (#116) calls this page 资产: it is the server's catalogue,
		// not a list of local connections.
		return tr("资产")
	case pageOps:
		return tr("脚本库")
	case pagePolicy:
		return tr("命令策略")
	case pageActivity:
		// 审计 (design #116): the page was the activity log, now it carries the
		// audit trail.
		return tr("审计")
	case pageCompleter:
		return tr("命令补全")
	case pageHelp:
		return tr("帮助")
	case pageCopilot:
		return tr("AI Copilot")
	case pageServer:
		return tr("服务端")
	case pageInbox:
		return tr("审批收件箱")
	case pageMonitor:
		return tr("监控")
	}
	return id
}

// pageIcon is the icon the page's tab carries, the same glyph the menu row's
// button for it draws.
func pageIcon(id string) string {
	switch id {
	case pageSettings:
		return "gear"
	case pageServers:
		return "stack"
	case pageOps:
		return "script"
	case pagePolicy:
		return "shield"
	case pageActivity:
		return "audit"
	case pageCompleter:
		return "keyboard"
	case pageHelp:
		return "help"
	case pageCopilot:
		return "bot"
	case pageServer:
		return "server"
	case pageInbox:
		return "inbox"
	case pageMonitor:
		return "gauge"
	}
	return "file"
}

// pageIndex is the page's place in a.pages, or -1 when it is not open.
func (a *App) pageIndex(id string) int {
	for i, p := range a.pages {
		if p == id {
			return i
		}
	}
	return -1
}

// pageOpen reports whether the page is open as a tab.
func (a *App) pageOpen(id string) bool { return a.pageIndex(id) >= 0 }

// openPage brings a page to the front: it becomes a tab when it is not open
// yet (appended, so the tabs keep the order they were opened in) and it is
// the page the content area shows. A second open of the same page is the
// singleton the old window was: the tab is already there, it just comes
// forward.
func (a *App) openPage(id string) {
	// A page the current server's capabilities do not allow does not open at
	// all: no tab appears for a page that could only show a refusal
	// (caps.go: pageAllowed).
	if !a.pageAllowed(id) {
		return
	}
	if !a.pageOpen(id) {
		a.pages = append(a.pages, id)
	}
	a.activePage = id
	a.invalidate()
}

// closePage closes a page's tab (its ✕). The page's state stays on the App, so
// opening it again shows what it showed before. Closing the page in front
// returns the content area to the session side, as the ✕ of a page tab does.
//
// The page's cleanup (pageClosed) runs only when this was the last place the
// page was shown: if a window it was torn out into still shows it, the page is
// still open and nothing of its state may be dropped.
func (a *App) closePage(id string) {
	// A page in one pane of the tab split takes its pane with it (split.go).
	a.dropSplitForPage(id)
	kept := a.pages[:0]
	for _, p := range a.pages {
		if p != id {
			kept = append(kept, p)
		}
	}
	a.pages = kept
	if !a.pageShown(id) {
		a.pageClosed(id)
	}
	if a.activePage == id {
		a.activePage = ""
		a.askTerminalFocus()
	}
	a.invalidate()
}

// pageShown reports whether anything still shows a page: its tab on the main
// window's strip, or a window it was torn out into. A page can be in two places
// at once — torn out, then opened again from the menu — and its cleanup runs
// only when the last of them goes.
func (a *App) pageShown(id string) bool {
	if a.pageOpen(id) {
		return true
	}
	for _, d := range a.detached {
		if d.page == id {
			return true
		}
	}
	return false
}

// pageClosed drops the state that belongs to a page being shown: what the old
// windows did in their OnClosed handlers.
func (a *App) pageClosed(id string) {
	switch id {
	case pageSettings:
		a.resetPasswd()
	case pageServers:
		// The cluster sections live on this page: the matrix read and the run
		// in flight belong to the page being gone. The wide window's selected
		// host and its armed 删除 go with it too — closing the tab (or the
		// window it was torn out into) forgets which host was picked, the same
		// way closeServers does.
		a.serversSel = ""
		a.hostsUI.delAlias = ""
		st := a.ensureCluster()
		st.open = false
		st.cancelRead()
		st.cancelRun()
	case pageOps:
		a.ensureOps().open = false
	case pagePolicy:
		// The half-typed rule and the last save error belong to the page being
		// shown: opening it again starts with empty inputs.
		a.policyUI = policyUIState{}
	case pageCompleter:
		a.completerUI.loaded = false
	case pageHelp:
		a.closeHelpView()
	case pageServer:
		// The pairing form, its last note, the open row and the armed 解除配对
		// belong to the page being shown: opening it again starts clean.
		a.srvOpen = ""
		a.srvAdd = false
		a.srvURL = ""
		a.srvName = ""
		a.srvNote = ""
		a.srvUnpair = ""
	}
}

// closePageAnywhere closes a page wherever it is shown: its tab on the main
// window's strip, and any window it was torn out into. A page's own close
// button uses this, so it does what it says in either place.
func (a *App) closePageAnywhere(id string) {
	if a.pageOpen(id) {
		a.closePage(id)
	}
	for _, d := range append([]*detachedWindow(nil), a.detached...) {
		if d.page == id {
			a.closeDetachedWindow(d)
		}
	}
}

// dismissPage is Esc while a page tab is in front: it returns to the session
// side and leaves the page's tab open — the ✕ closes a page tab, Esc only
// steps out of it. A page whose own transient state Esc clears does that
// first, as the server manager always did with its filters.
func (a *App) dismissPage() {
	if a.activePage == pageServers && a.serversFilterActive() {
		a.clearServerFilters()
		a.invalidate()
		return
	}
	a.activePage = ""
	a.askTerminalFocus()
	a.invalidate()
}

// pageWindow is the window showing a page: the window it was torn out into,
// otherwise the main window. Dialogs a page opens parent on it.
func (a *App) pageWindow(id string) *mygo.Window {
	for _, d := range a.detached {
		if d.page == id && d.win != nil {
			return d.win
		}
	}
	return a.window()
}

// invalidatePage repaints whatever shows a page: the main window and the
// window a page was torn out into, if that is where it is.
func (a *App) invalidatePage(id string) {
	a.invalidate()
	for _, d := range a.detached {
		if d.page == id && d.win != nil {
			d.win.Invalidate()
		}
	}
}

// pageView draws one page in a content area: the main window's tab body while
// the page is in front, or the body of a window the page was torn out into.
// The page's own state and its view are what they always were when it was a
// window; only the frame around it changed.
// pageView draws the page in front. The state table (connstate.go) owns the
// gate: a page whose content needs a server that is not there draws the
// state's own view instead of an empty list.
func (a *App) pageView(c *ui.Context, t *ui.Theme, id string) {
	if ok, _ := pageUsable(id, a.connState()); !ok {
		a.pageGuard(c, t, id)
		return
	}
	// A missing capability is a sentence inside the page, not a vanishing
	// tab (design #147: 缺 audit 的审计页写「未授予 audit 权能」).
	if note := a.pageCapNote(id); note != "" {
		a.capNoteView(c, t, note)
		return
	}
	switch id {
	case pageSettings:
		a.settingsView(c)
	case pageServers:
		a.serversView(c)
	case pageOps:
		a.opsWindowView(c)
	case pagePolicy:
		a.policyView(c)
	case pageActivity:
		a.activityView(c)
	case pageCompleter:
		a.completerPanelView(c)
	case pageHelp:
		a.helpView(c)
	case pageCopilot:
		a.aiPageView(c, t)
	case pageServer:
		a.serverPageView(c, t)
	case pageInbox:
		a.inboxView(c, t)
	case pageMonitor:
		a.monitorPageView(c, t)
	}
}

// pageMenuIDs is the pages the new-tab menu offers: every page the window
// knows, in the canonical order, minus the ones this device may not open
// (caps.go: pageAllowed). The AI Copilot is only offered when an engine is
// configured, as its old menu-row button was.
func (a *App) pageMenuIDs() []string {
	out := make([]string, 0, len(pageIDs))
	for _, id := range pageIDs {
		if !a.pageAllowed(id) {
			continue
		}
		if id == pageCopilot && !a.copilotReady() {
			continue
		}
		out = append(out, id)
	}
	return out
}

// openPageByID opens a page the way its own entry did before the menu-row
// buttons went away: some openers also set the state the page reads (the script
// library's open flag, the Copilot panel), so the menu must go through them and
// not straight to openPage.
func (a *App) openPageByID(id string) {
	switch id {
	case pageSettings:
		a.openSettings()
	case pageServers:
		a.openServers()
	case pageOps:
		a.openOps()
	case pagePolicy:
		a.openPolicy()
	case pageActivity:
		a.openActivity()
	case pageCompleter:
		a.openCompleterPanel()
	case pageHelp:
		a.openHelp()
	case pageCopilot:
		a.openCopilot()
	default:
		a.openPage(id)
	}
}

// pageShortcutID is the shortcut action id a page tab is opened by, when it has
// one (shortcuts.go registers these under the ids the old menu-row buttons had).
func pageShortcutID(id string) string {
	switch id {
	case pageSettings:
		return "strip:settings"
	case pageServers:
		return "strip:servers"
	case pageActivity:
		return "strip:audit"
	case pageOps:
		return "strip:ops"
	case pageCompleter:
		return "strip:complete"
	case pageCopilot:
		return "strip:copilot"
	case pageServer:
		// Its own key: the server picker in the menu row owns strip:server.
		return "strip:pagesrv"
	}
	return ""
}
