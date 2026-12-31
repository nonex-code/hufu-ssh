package gui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The settings page is split in two by a segmented row at its top: what belongs
// to this client (gui.json — theme, shortcuts, updates; it never leaves the
// machine) and what belongs to the current server (AI, MCP, notify, monitor,
// health sampling, approval policy, capabilities). The server half is editable
// through the server's own config edit op when the connection is up and this
// device holds the admin capability (settings_server.go); otherwise it stays
// the read-only facts and says why.
const (
	scopeClient = "client"
	scopeServer = "server"
)

// settingsScopeBar is the 本客户端 | 本服务端 switch at the top of the settings
// page's right column. It sits above the page title so it is the first thing
// the eye lands on and never scrolls away.
func (a *App) settingsScopeBar(c *ui.Context, t *ui.Theme) {
	if a.settingsScope == "" {
		a.settingsScope = scopeClient
	}
	ui.Row(c.Key("settings:scope")).FillWidth().Padding(24, 14, 24, 12).
		Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		a.settingsScopeButton(c, t, scopeClient, tr("本客户端"))
		a.settingsScopeButton(c, t, scopeServer, tr("本服务端"))
		ui.Spacer(c)
		ui.Text(c, a.settingsScopeHint()).FontSize(fontMicro).TextColor(t.TextMuted)
	})
	ui.Divider(c)
}

// settingsScopeHint says in one line what the chosen scope's settings are.
func (a *App) settingsScopeHint() string {
	if a.settingsScope == scopeServer {
		return tr("随服务端走，同服务端的其他客户端也看到")
	}
	return tr("只在这台机器上生效（gui.json）")
}

// settingsScopeButton is one half of the switch: the chosen half sits on a
// pressed surface with the ink border, the other stays flat.
func (a *App) settingsScopeButton(c *ui.Context, t *ui.Theme, scope, label string) {
	active := a.settingsScope == scope
	el := ui.ButtonBase(c.Key("settings:scope:"+scope)).Label(label).
		Height(controlH-6).Padding(0, 14).Radius(radiusTab).Border(1, t.Border)
	el.Children(func() {
		text := ui.Text(c, label).FontSize(fontSmall)
		if active {
			text = text.Bold().TextColor(t.Text)
		} else {
			text = text.TextColor(t.TextMuted)
		}
	})
	if active {
		el = el.Background(t.SurfacePressed).BorderColor(t.Text)
	} else {
		el = el.Background(t.Surface)
		if el.Hovered() {
			el = el.Background(t.SurfaceHover)
		}
	}
	if el.Clicked() {
		a.settingsScope = scope
		a.invalidate()
	}
}

// serverSettings is the 本服务端 side: what the window knows about the current
// server, and — when the server is connected and this device holds the admin
// capability — the server's own editable settings (settings_server.go).
// Without admin, or while the server is not connected, it stays the read-only
// facts and says why.
func (a *App) serverSettings(c *ui.Context, t *ui.Theme) {
	e := a.currentServer()
	if e == nil {
		ui.Column(c).Gap(gapSmall).Children(func() {
			ui.Text(c, tr("还没有服务端")).FontSize(fontBody).Bold().TextColor(t.Text)
			ui.Text(c, tr("在服务端选择器里用本机内嵌，或添加一台远端服务端。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
		})
		return
	}
	addr := e.Addr
	if addr == "" {
		addr = tr("本机 IPC 端点")
	}
	caps := tr("未知（等服务端握手）")
	if len(e.Caps) > 0 {
		caps = strings.Join(e.Caps, " / ")
	} else if e.Kind == "local" {
		caps = tr("本机连接：全部权能")
	}
	ui.Column(c).FillWidth().Gap(gapMid).Children(func() {
		ui.Column(c).Gap(gapTight).Children(func() {
			a.scopeField(c, t, tr("服务端"), e.Name)
			a.scopeField(c, t, tr("地址"), addr)
			a.scopeField(c, t, tr("连接状态"), stateLabel(a.connState()))
			a.scopeField(c, t, tr("本设备权能"), caps)
		})
		if a.serverSettingsEditable() {
			ui.Text(c, tr("下面这些设置保存在服务端 vault；保存走服务端的配置编辑（admin 权能，过审批门并记审计）。留空的密钥字段保持原值不动。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
			a.serverSettingsForms(c, t)
		} else {
			ui.Text(c, tr("这些设置存在服务端。")).FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Text(c, a.serverSettingsReadOnlyNote()).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		// Locking the server's vault is a plain request a device with admin may
		// send; the band then shows the locked state (vault_lock, proto 2).
		if rc, ok := e.conn.(*serverClient); ok && rc.State() == ConnConnected && a.hasCap(capAdmin) {
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ctButton(c, t, "settings:vault-lock", tr("锁定服务端 vault"), ctButtonPlain,
					tr("丢掉服务端的 vault 密钥；进程与监听不退"), func() { a.remoteLockVault() })
			})
		}
		if a.unlockNote != "" {
			ui.Text(c, a.unlockNote).FontSize(fontSmall).TextColor(t.Warning)
		}
	})
}

// serverSettingsEditable reports whether the 本服务端 half draws its editable
// forms: a live connection whose device holds the admin capability. The forms
// save through the server's config edit op (OpConfigEdit), which is an admin
// operation — without admin, or while the server is not connected, the half
// stays read-only.
func (a *App) serverSettingsEditable() bool {
	return a.connState() == ConnConnected && a.hasCap(capAdmin) && a.client() != nil
}

// serverSettingsReadOnlyNote says in one line why the 本服务端 half is
// read-only: no admin capability on a connected server, or no connection.
func (a *App) serverSettingsReadOnlyNote() string {
	if a.connState() == ConnConnected {
		return tr("本设备未授予 admin 权能：服务端设置只读")
	}
	return tr("服务端未连接：服务端设置只读（连上后、本设备有 admin 权能时可在这里修改）")
}

// scopeField is one label / value pair of the read-only server pane.
func (a *App) scopeField(c *ui.Context, t *ui.Theme, label, value string) {
	ui.Row(c).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(96)
		ui.Text(c, value).FontSize(fontBody).TextColor(t.Text).SingleLine().Grow(1)
	})
}
