package gui

// workspace is what the window remembers for one server: the tab in front, the
// page in front, and which rows the overview and the inbox had open. Switching
// servers swaps the whole place (design #112: every server keeps its own
// workspace), so coming back lands where you left.
type workspace struct {
	activeTab    int
	activePage   string
	overviewOpen string
	inboxOpen    string
	// pages is the page tabs this server had open: switching to a server whose
	// capabilities hide a page must not delete it from the window for good
	// (W8 UI-5).
	pages []string
}

// curServerID is the id the tab stamping and the strip filter compare with: the
// current server, or the embedded one when none is set (a fresh window).
func (a *App) curServerID() string {
	if a.curServer != "" {
		return a.curServer
	}
	return localServerID
}

// tabServer is the server a session tab belongs to. A tab without a stamp is
// the embedded server's: the tabs the window opened before there could be more
// than one.
func (a *App) tabServer(tb *terminalTab) string {
	if tb == nil || tb.serverID == "" {
		return localServerID
	}
	return tb.serverID
}

// tabVisible reports whether the tab belongs on the strip: only the current
// server's sessions are drawn; the others are still open and reachable from the
// all-tabs menu.
func (a *App) tabVisible(tb *terminalTab) bool {
	return a.tabServer(tb) == a.curServerID()
}

// visibleTabs is the indices of the current server's session tabs, in order:
// what the strip draws and counts.
func (a *App) visibleTabs() []int {
	out := make([]int, 0, len(a.tabs))
	for i, tb := range a.tabs {
		if a.tabVisible(tb) {
			out = append(out, i)
		}
	}
	return out
}

// saveWorkspace stores where the window is, under the current server.
func (a *App) saveWorkspace() {
	if a.workspaces == nil {
		a.workspaces = map[string]*workspace{}
	}
	a.workspaces[a.curServerID()] = &workspace{
		activeTab:    a.activeTab,
		activePage:   a.activePage,
		overviewOpen: a.overviewOpen,
		inboxOpen:    a.inboxOpen,
		pages:        append([]string(nil), a.pages...),
	}
}

// restoreWorkspace puts the window where the given server left it: its tab, its
// page, its open rows. A server never visited starts on its first tab (or the
// home page).
func (a *App) restoreWorkspace(id string) {
	w := a.workspaces[id]
	if w == nil {
		a.activePage = ""
		a.overviewOpen = ""
		a.inboxOpen = ""
		a.activeTab = a.firstVisibleTab()
		return
	}
	a.activeTab = w.activeTab
	a.activePage = w.activePage
	a.overviewOpen = w.overviewOpen
	a.inboxOpen = w.inboxOpen
	if len(w.pages) > 0 {
		// The page tabs come back with the server that had them (W8 UI-5).
		restored := make([]string, 0, len(w.pages))
		for _, p := range w.pages {
			if a.pageAllowed(p) {
				restored = append(restored, p)
			}
		}
		a.pages = restored
	}
	// A tab that has gone (closed while another server was in front) must not
	// leave activeTab pointing at it.
	if a.activeTab < 0 || a.activeTab >= len(a.tabs) || !a.tabVisible(a.tabs[a.activeTab]) {
		a.activeTab = a.firstVisibleTab()
	}
	if a.activePage != "" && !a.pageOpen(a.activePage) {
		a.activePage = ""
	}
}

// firstVisibleTab is the first tab of the current server, or -1.
func (a *App) firstVisibleTab() int {
	for i, tb := range a.tabs {
		if a.tabVisible(tb) {
			return i
		}
	}
	return -1
}

// serverName is how a server is called in the window: its entry's name, or its
// id when the entry has gone.
func (a *App) serverName(id string) string {
	if i := a.serverIndex(id); i >= 0 {
		return a.servers[i].Name
	}
	return id
}

// jumpToTab brings one session tab to the front, switching to its server first
// when the session belongs to another one (that server's workspace is restored
// on the way in).
func (a *App) jumpToTab(i int) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	if srv := a.tabServer(a.tabs[i]); srv != a.curServerID() {
		a.selectServer(srv)
	}
	a.activeTab = i
	a.activePage = ""
	a.askTerminalFocus()
	a.invalidate()
}

// allowedPages is pages minus the ones the current server's capabilities do not
// let the window open. It filters for the time this server is in front; the
// page is not forgotten (W8 UI-5).
func (a *App) allowedPages(pages []string) []string {
	out := make([]string, 0, len(pages))
	for _, p := range pages {
		if a.pageAllowed(p) {
			out = append(out, p)
		}
	}
	return out
}
