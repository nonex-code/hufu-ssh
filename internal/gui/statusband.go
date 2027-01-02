package gui

import "github.com/egoist/mygo/ui"

// statusBand is the connection-state band at the top of the content area, right
// under the tab row. It is the fixed visible place (MEMORY #1) where a
// connection that is not healthy says so, so no page ever answers "cannot
// connect" with an empty list.
//
// The connected state draws nothing: the server picker's coloured glyph in the
// menu row already says the server is live, and the band's room stays with the
// page. Every other state — no server, offline, unauthenticated, reconnecting,
// version mismatch, vault locked — gets the band: the state's name, why (the
// connection's own reason, else the state's guidance sentence), and only the
// actions that really work today.
//
// The actions for offline / reconnecting / version / locked arrive with the
// connection layer (W4-B): a button that does nothing is worse than no button.
func (a *App) statusBand(c *ui.Context, t *ui.Theme) {
	st := a.connState()
	// Connected usually draws nothing. The one exception is a servers.json that
	// could not be read: the window fell back to the embedded server, and the
	// paired servers it lost are worth the band (servers_store.go).
	if st == ConnConnected && a.serversErr == "" {
		return
	}
	reason := ""
	if e := a.currentServer(); e != nil {
		reason = e.conn.Reason()
	}
	note := reason
	if st == ConnConnected && a.serversErr != "" {
		note = a.serversErr
	}
	if a.unlockNote != "" {
		// The last thing an unlock or a vault_lock said: the reason the state is
		// what it is, in the server's own words.
		note = a.unlockNote
	}
	if note == "" {
		note = stateGuidance(st)
	}

	// The band is told apart from the card below by a 1 DIP rule above it, a
	// surface of its own under the text and the accent bar on its left edge
	// (MEMORY #3).
	ui.Box(c).FillWidth().Height(1).Background(t.Border)
	ui.Row(c.Key("band:status")).Label(tr("连接状态带")).FillWidth().Padding(16, 10, 16, 10).
		Gap(gapMid).AlignItems(ui.Center).Background(t.Surface).Children(func() {
		ui.Box(c).Width(2).Height(26).Background(stateDotColor(t, st))
		ui.Column(c).Gap(2).Grow(1).Children(func() {
			title := stateLabel(st)
			if st == ConnNoServer {
				title = tr("还没有服务端")
			}
			if st == ConnConnected {
				title = tr("服务端列表读取失败")
			}
			ui.Text(c, title).FontSize(fontBody).Bold().TextColor(t.Text)
			ui.Text(c, note).FontSize(fontSmall).TextColor(t.TextMuted)
		})
		if st == ConnNoServer {
			// The guidance card's two ways out: the embedded server in one
			// click, or the settings page's server section.
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ctButton(c, t, "band:use-local", tr("使用本机内嵌"), ctButtonPrimary,
					tr("用本机的内嵌服务端（零配置）"), func() { a.useLocalServer() })
				ctButton(c, t, "band:add-server", tr("添加服务端…"), ctButtonPlain,
					tr("在设置里配对一台远端服务端"), func() {
						a.settingsScope = scopeServer
						a.openSettings()
					})
			})
		} else {
			// A locked vault can be opened from here only by a device that may
			// ask (admin); everybody else gets the sentence above, which says
			// where the vault is unlocked.
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				if st == ConnLocked && a.hasCap(capAdmin) {
					ctButton(c, t, "band:unlock", tr("在服务端解锁"), ctButtonPrimary,
						tr("在服务端解开 vault"), func() { a.remoteUnlock() })
				}
				if a.canReconnect() {
					e := *a.currentServer()
					ctButton(c, t, "band:reconnect", tr("重连"), ctButtonPlain,
						tr("重新连接这台服务端"), func() { a.connectRemote(e) })
				}
			})
		}
	})
	ui.Divider(c)
}

// pageGuard is what a page says when it may not show its own content in the
// current state: the state's name and its note. It is the fallback the state
// table (pageUsable) hands to a page, so "cannot connect" is never drawn as an
// empty list.
func (a *App) pageGuard(c *ui.Context, t *ui.Theme, page string) {
	_, note := pageUsable(page, a.connState())
	if note == "" {
		note = stateGuidance(a.connState())
	}
	ui.Column(c).Grow(1).FillWidth().Padding(24).Gap(gapSmall).Children(func() {
		ui.Text(c, stateLabel(a.connState())).FontSize(fontBody).Bold().TextColor(t.Text)
		ui.Text(c, note).FontSize(fontSmall).TextColor(t.TextMuted)
	})
}
