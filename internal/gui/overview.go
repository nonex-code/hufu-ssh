package gui

import "github.com/egoist/mygo/ui"

// overviewPageView is the 总览 page: the home tab's content as a page tab of
// its own (design #109/#112). It reads only — the current server's summary,
// the servers one row each, and (on the home tab) the one field that opens a
// session.
func (a *App) overviewPageView(c *ui.Context, t *ui.Theme) {
	s := a.snapshot()
	ui.Scroll(c).Grow(1).FillWidth().Padding(20).Gap(gapMid).Children(func() {
		ui.Column(c).FillWidth().Gap(gapMid).Children(func() {
			a.overviewSummary(c, t, s)
			a.overviewServers(c, t)
		})
	})
}

// overviewSummary is the current server's card: what this window is looking at
// right now, in one place.
func (a *App) overviewSummary(c *ui.Context, t *ui.Theme, s uiState) {
	name := tr("未选服务端")
	if e := a.currentServer(); e != nil {
		name = e.Name
	}
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Text(c, tr("当前服务端")).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Column(c).FillWidth().Padding(12).Radius(8).Gap(gapSmall).Background(t.Surface).Children(func() {
			// The state is the colour of its own word: no second ● in the window
			// (the session tabs own that glyph).
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(fontBody).Bold().TextColor(t.Text)
				ui.Text(c, stateLabel(a.connState())).FontSize(fontSmall).
					TextColor(stateDotColor(t, a.connState()))
			})
			ui.Textf(c, tr("主机 %d 台 · 待审批 %d 条"), len(s.hosts), len(s.pending)).
				FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Text(c, a.capsSummary()).FontSize(fontSmall).TextColor(t.TextMuted)
			if note := a.localDataNote(); note != "" {
				ui.Text(c, note).FontSize(fontSmall).TextColor(t.Warning)
			}
		})
	})
}

// overviewServers lists every server the window knows, one row each; a click
// opens the row's own panel under it (MEMORY #2: one row, one panel, one at a
// time), where the server can be made the current one.
func (a *App) overviewServers(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Gap(gapTight).Children(func() {
		ui.Text(c, tr("全部服务端")).FontSize(fontSmall).TextColor(t.TextMuted)
		// A window that has not read servers.json yet is on the embedded
		// server (servers_store.go: currentServer), so that is the one row it
		// shows — the list and the picker never disagree about what is current.
		entries := a.servers
		if entries == nil {
			entries = []serverEntry{a.localServerEntry()}
		}
		if len(entries) == 0 {
			ui.Text(c, tr("这台窗口还没有服务端：用状态带的「使用本机内嵌」，或在设置里添加一台。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		for i := range entries {
			e := entries[i]
			open := a.overviewOpen == e.ID
			if panelsRow(c, t, "overview:srv:"+e.ID, open, func() {
				ui.Text(c, e.Name).FontSize(fontBody).SingleLine().Grow(1)
				ui.Text(c, stateLabel(e.conn.State())).FontSize(fontSmall).
					TextColor(stateDotColor(t, e.conn.State()))
				if n := e.conn.Pending(); n > 0 && a.hasCap(capApprove) {
					ui.Textf(c, tr("%d 待审批"), n).FontSize(fontSmall).TextColor(t.Accent)
				}
			}) {
				if open {
					a.overviewOpen = ""
				} else {
					a.overviewOpen = e.ID
				}
				a.invalidate()
			}
			if !open {
				continue
			}
			panelsExpand(c, t, func() {
				panelsDetail(c, t, tr("地址"), serverAddrLabel(e))
				panelsDetail(c, t, tr("类型"), serverKindLabel(e.Kind))
				panelsDetail(c, t, tr("连接状态"), stateLabel(e.conn.State()))
				panelsActions(c, func() {
					current := e.ID == a.curServer || (a.servers == nil && e.Kind == "local")
					ctButtonOn(c, t, "overview:use:"+e.ID, tr("设为当前服务端"), ctButtonPrimary,
						tr("页面与标签随当前服务端切换"), !current, func() { a.selectServer(e.ID) })
				})
			})
		}
	})
}

// serverAddrLabel is a server's address, named rather than blank for the
// embedded server.
func serverAddrLabel(e serverEntry) string {
	if e.Addr != "" {
		return e.Addr
	}
	return tr("本机 IPC 端点")
}

// serverKindLabel is how the window names a server's transport.
func serverKindLabel(kind string) string {
	switch kind {
	case "local":
		return tr("本机内嵌")
	case "tls":
		return tr("TLS 远端")
	}
	return kind
}

// localDataNote is the line the data pages show while their numbers still come
// from the local daemon: the window is on a remote server, and saying nothing
// would put the local catalogue under a remote server's name (W8 UI-4).
func (a *App) localDataNote() string {
	if a.curServerID() == localServerID {
		return ""
	}
	return tr("这页的数据仍来自本机 daemon（远程服务端的数据接口尚未接入）")
}
