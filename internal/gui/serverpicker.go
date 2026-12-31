package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// serverPicker is the server switcher at the left end of the menu row: the
// server's glyph, its state colour, its name and how many approvals are
// waiting. One click opens a menu with one row per server, so the window has
// exactly one place that says "which server am I looking at".
//
// The menu also says what this device holds (its capabilities, the connection
// and its counts) in two rows that are information, not actions, and carries
// the way into the 服务端 page: 管理服务端… opens it, 添加服务端… opens it with
// the pairing form unfolded. The embedded server is one row of the server list
// like every paired (remote) one, so there is no separate "use the embedded
// server" item: switching to it is choosing its row.
func (a *App) serverPicker(c *ui.Context, t *ui.Theme) {
	name := tr("未选服务端")
	st := ConnNoServer
	pending := 0
	if e := a.currentServer(); e != nil {
		name = e.Name
		st = e.conn.State()
		// The count is the approval bell: a device that may not answer
		// approvals has none to show (design #147).
		if a.hasCap(capApprove) {
			pending = e.conn.Pending()
		}
	}
	label := tr("切换服务端：") + name
	btn := ui.ButtonBase(c.Key("strip:server")).Label(label).Tooltip(label+" · "+stateLabel(st)).
		Height(controlH).Radius(radiusTab).Padding(0, 8).Gap(4).AlignItems(ui.Center)
	btn.Children(func() {
		// The server glyph carries the state colour: no second dot in the row,
		// so the session tabs keep the only ● in the strip.
		ui.Icon(c, icon("server")).Size(iconSize, iconSize).TextColor(stateDotColor(t, st))
		ui.Text(c, shortLabel(name, tabLabelMaxCols)).FontSize(fontBody).SingleLine().TextColor(t.Text)
		if pending > 0 {
			ui.Text(c, fmt.Sprintf("%d", pending)).FontSize(fontMicro).TextColor(t.Accent)
		}
		ui.Icon(c, icon("chevron-down")).Size(7, 7).TextColor(t.TextMuted)
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		// What this window holds on the current server, as two information
		// rows: they say nothing a click does, so they are disabled items.
		s := a.snapshot()
		m.Item(a.capsSummary()).Disabled(true)
		m.Item(fmt.Sprintf(tr("连接：%s · 主机 %d 台 · 待审批 %d"),
			stateLabel(st), len(s.hosts), len(s.pending))).Disabled(true)
		m.Separator()
		for i := range a.servers {
			e := a.servers[i]
			text := stateLabel(e.conn.State()) + " · " + e.Name
			if n := e.conn.Pending(); n > 0 && a.hasCap(capApprove) {
				text += fmt.Sprintf(" · %d", n)
			}
			if m.Item(text).Checked(e.ID == a.curServer).Chosen() {
				a.selectServer(e.ID)
			}
		}
		m.Separator()
		if m.Item(tr("管理服务端…")).Chosen() {
			// The 服务端 page: the list of servers with every action on them,
			// one page tab (MEMORY #4).
			a.openPage(pageServer)
		}
		if m.Item(tr("添加服务端…")).Chosen() {
			// The form is right under that page's header row (MEMORY #1).
			a.openServerPairForm()
		}
		if a.canReconnect() {
			cur := *a.currentServer()
			if m.Item(tr("重连")).Chosen() {
				a.connectRemote(cur)
			}
		}
	})
}

// stateDotColor is the colour of a state's dot: the same dot the session tabs
// use, so "green means live" reads the same everywhere.
func stateDotColor(t *ui.Theme, s ConnState) ui.Color {
	switch s {
	case ConnConnected:
		return t.Success
	case ConnOffline, ConnVersionMismatch:
		return t.Danger
	case ConnUnauth, ConnReconnecting, ConnLocked:
		return t.Warning
	}
	return t.TextMuted
}
