package gui

// workspace is what the window remembers for one server: the tab in front, the
// page in front, the rows that were open, and the view state of the pages that
// act on that server (which settings tab was in front, what the 资产 page
// filtered by and selected, which 补全 abbreviation was armed). Switching
// servers swaps the whole place (design #112: every server keeps its own
// workspace), so coming back lands where you left; a server never visited
// starts clean.
//
// The library's own state (脚本库: the chosen script, the searches, and the
// host status document loaded from the server) is kept per server beside this
// (a.opss), and the cluster sections are too (a.clusterSts): those are not view
// fields of one page but whole state blocks.
type workspace struct {
	activeTab  int
	activePage string
	srvOpen    string
	inboxOpen  string
	// pages is the page tabs this server had open: switching to a server whose
	// capabilities hide a page must not delete it from the window for good
	// (W8 UI-5).
	pages []string

	// settingsTab is the settings sub-tab in front (appearance, terminal, …).
	settingsTab string

	// The 资产 page lists this server's hosts: its search box, its two filters,
	// the hosts selected for a bulk action, the row whose panel is open and the
	// two destructive clicks waiting for their second one (hostAssets) are per
	// server.
	serverQuery string
	tagFilter   string
	groupFilter string
	selected    map[string]bool
	assetsOpen  string
	delAlias    string
	delGroup    string

	// The 命令补全 page's edit state (the armed 删除 key and the armed 清空):
	// kept per server so switching does not drop a half-made choice.
	completer completerUI

	// serversSel is the host the 资产 page's wide window shows in its
	// right-hand pane and collapsed is which of that server's group sections
	// are folded: both name hosts and groups of this server's catalogue.
	serversSel string
	collapsed  map[string]bool

	// policy is the 命令策略 page's form draft (the 添加规则 inputs and its last
	// save message): a rule typed on one server must not be added to another
	// one's policy.
	policy policyUIState
}

// curServerID is the id the tab stamping and the strip filter compare with: the
// current server, or the embedded one when none is set (a fresh window).
func (a *App) curServerID() string {
	if a.curServer != "" {
		return a.curServer
	}
	return localServerID
}

// syncCurrentScoped points the window-wide handles at the server in front. a.ops
// is the 脚本库 state of the current server — the same pointer as in a.opss —
// so a page read right after a switch never shows another server's state.
func (a *App) syncCurrentScoped() {
	a.ops = nil
	if a.opss != nil {
		a.ops = a.opss[a.curServerID()]
	}
	a.hostsUI.batch = nil
	if a.batchSts != nil {
		a.hostsUI.batch = a.batchSts[a.curServerID()]
	}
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

// saveWorkspace stores where the window is, under the current server: the tab
// and page in front, the open rows, and the view state of the pages that act
// on that server.
func (a *App) saveWorkspace() {
	if a.workspaces == nil {
		a.workspaces = map[string]*workspace{}
	}
	var sel map[string]bool
	if len(a.hostsUI.selected) > 0 {
		sel = make(map[string]bool, len(a.hostsUI.selected))
		for k, v := range a.hostsUI.selected {
			if v {
				sel[k] = true
			}
		}
	}
	var folded map[string]bool
	if len(a.collapsedGroups) > 0 {
		folded = make(map[string]bool, len(a.collapsedGroups))
		for k, v := range a.collapsedGroups {
			if v {
				folded[k] = true
			}
		}
	}
	a.workspaces[a.curServerID()] = &workspace{
		activeTab:   a.activeTab,
		activePage:  a.activePage,
		srvOpen:     a.srvOpen,
		inboxOpen:   a.inboxOpen,
		pages:       append([]string(nil), a.pages...),
		settingsTab: a.settingsTab,
		serverQuery: a.serverQuery,
		tagFilter:   a.hostsUI.tagFilter,
		groupFilter: a.hostsUI.groupFilter,
		selected:    sel,
		assetsOpen:  a.hostsUI.openRow,
		delAlias:    a.hostsUI.delAlias,
		delGroup:    a.hostsUI.delGroup,
		completer:   a.completerUI,
		serversSel:  a.serversSel,
		collapsed:   folded,
		policy:      a.policyUI,
	}
}

// restoreWorkspace puts the window where the given server left it: its tab, its
// page, its open rows and the view state of the pages that act on it. A server
// never visited starts on its first tab (or the home page) with the pages'
// view state clean.
func (a *App) restoreWorkspace(id string) {
	w := a.workspaces[id]
	if w == nil {
		a.activePage = ""
		a.srvOpen = ""
		a.inboxOpen = ""
		a.activeTab = a.firstVisibleTab()
		a.settingsTab = ""
		a.serverQuery = ""
		a.hostsUI.tagFilter = ""
		a.hostsUI.groupFilter = ""
		a.hostsUI.selected = nil
		a.hostsUI.openRow = ""
		a.hostsUI.delAlias = ""
		a.hostsUI.delGroup = ""
		a.completerUI = completerUI{}
		a.serversSel = ""
		a.collapsedGroups = nil
		a.policyUI = policyUIState{}
		return
	}
	a.activeTab = w.activeTab
	a.activePage = w.activePage
	a.srvOpen = w.srvOpen
	a.inboxOpen = w.inboxOpen
	a.settingsTab = w.settingsTab
	a.serverQuery = w.serverQuery
	a.hostsUI.tagFilter = w.tagFilter
	a.hostsUI.groupFilter = w.groupFilter
	if len(w.selected) > 0 {
		sel := make(map[string]bool, len(w.selected))
		for k, v := range w.selected {
			if v {
				sel[k] = true
			}
		}
		a.hostsUI.selected = sel
	} else {
		a.hostsUI.selected = nil
	}
	a.hostsUI.openRow = w.assetsOpen
	a.hostsUI.delAlias = w.delAlias
	a.hostsUI.delGroup = w.delGroup
	a.completerUI = w.completer
	if len(w.collapsed) > 0 {
		folded := make(map[string]bool, len(w.collapsed))
		for k, v := range w.collapsed {
			if v {
				folded[k] = true
			}
		}
		a.collapsedGroups = folded
	} else {
		a.collapsedGroups = nil
	}
	a.serversSel = w.serversSel
	a.policyUI = w.policy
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
