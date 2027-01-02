package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// serverPicker is the server switcher at the left end of the menu row: the
// server's glyph, its state dot, its name and how many approvals are waiting.
// One click opens a menu with one row per server, so the window has exactly one
// place that says "which server am I looking at".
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
		if m.Item(tr("添加服务端…")).Chosen() {
			// The settings page's server section is where a server is paired:
			// one click from here, no second window (page tabs, MEMORY #4).
			a.settingsScope = scopeServer
			a.openSettings()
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
