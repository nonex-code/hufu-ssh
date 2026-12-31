package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
)

// serverPageView is the 服务端 page: the servers this window can talk to — this
// machine's embedded server and every server this device has paired with
// (servers.json) — and the one place a server is paired or forgotten.
//
// It is client-local (connstate.go: pageClientLocal), so it opens with no
// server, offline, or with the server's vault locked: it is the entrance to a
// server, so no server state may close it.
//
// The page follows the list rules (MEMORY #2): one row per server, the whole
// row is the click target, the details and the actions live in the panel under
// the open row, and one row is open at a time. 添加服务端… opens its pairing
// form right under the header row the button sits in (MEMORY #1).
func (a *App) serverPageView(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).Padding(20, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).Shrink(1).Children(func() {
				ui.Text(c, tr("服务端")).FontSize(fontPage).Bold()
				ui.Text(c, tr("这台窗口连接的 hufu-ssh 服务端；切换会换掉页面与标签的数据")).
					FontSize(fontMicro).TextColor(t.TextMuted)
			})
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ctButton(c, t, "srv:add", tr("添加服务端…"), ctButtonPrimary,
					tr("在这里展开配对表单"), func() { a.openServerPairForm() })
				if a.canReconnect() {
					cur := *a.currentServer()
					ctButton(c, t, "srv:reconnect", tr("重连"), ctButtonPlain,
						tr("重新连接这台服务端"), func() { a.connectRemote(cur) })
				}
			})
		})
		ui.Divider(c)
		// The pairing form opens right under the button that asked for it, and
		// its error or success is written inside the form — not elsewhere.
		if a.srvAdd {
			a.serverPairForm(c, t)
		} else if a.srvNote != "" {
			ui.Row(c).FillWidth().Padding(20, 8, 20, 0).Children(func() {
				ui.Text(c, a.srvNote).FontSize(fontSmall).TextColor(srvNoteColor(t, a.srvNoteErr))
			})
		}
		ui.Scroll(c).Grow(1).Padding(20).Gap(gapTight).Children(func() {
			a.serverRows(c, t)
		})
	})
}

// serverRows is the server list: one row per server, the state said in a word
// coloured like its dot (no second ● in the window), the waiting approvals
// when this device may answer them, and the one in front marked 当前.
func (a *App) serverRows(c *ui.Context, t *ui.Theme) {
	// A window that has not read servers.json yet is on the embedded server
	// (servers_store.go: currentServer), so that is the one row it shows — the
	// list and the picker never disagree about what is current.
	entries := a.servers
	if entries == nil {
		entries = []serverEntry{a.localServerEntry()}
	}
	// The built-in server is the list's first row (servers_store.go: loadServers
	// always puts the embedded server first), so it is chosen here like any
	// other row — the header carries no "use the built-in server" button.
	//
	// The empty list is a defensive branch: loadServers always ends up with at
	// least the embedded server (and a nil registry draws the embedded one too),
	// so only a fixture that empties the registry reaches this sentence.
	if len(entries) == 0 {
		ui.Text(c, tr("这台窗口还没有服务端：点上面的「添加服务端…」配对一台。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	for i := range entries {
		e := entries[i]
		open := a.srvOpen == e.ID
		current := e.ID == a.curServerID()
		if panelsRow(c, t, "srv:row:"+e.ID, open, func() {
			ui.Text(c, e.Name).FontSize(fontBody).SingleLine().Grow(1)
			ui.Text(c, stateLabel(e.conn.State())).FontSize(fontSmall).
				TextColor(stateDotColor(t, e.conn.State()))
			if n := e.conn.Pending(); n > 0 && a.hasCap(capApprove) {
				ui.Textf(c, tr("%d 待审批"), n).FontSize(fontSmall).TextColor(t.Accent)
			}
			if current {
				ui.Text(c, tr("当前")).FontSize(fontMicro).TextColor(t.Accent)
			}
		}) {
			if open {
				a.srvOpen = ""
			} else {
				a.srvOpen = e.ID
			}
			a.srvUnpair = ""
			a.invalidatePage(pageServer)
		}
		if !open {
			continue
		}
		a.serverRowPanel(c, t, e, current)
	}
}

// serverRowPanel is one server's panel, drawn under its own row: what this
// window knows about it (address, kind, the pairing record, the device's
// capabilities, the waiting approvals) and the three actions.
func (a *App) serverRowPanel(c *ui.Context, t *ui.Theme, e serverEntry, current bool) {
	panelsExpand(c, t, func() {
		panelsDetail(c, t, tr("地址"), serverAddrLabel(e))
		panelsDetail(c, t, tr("类型"), serverKindLabel(e.Kind))
		panelsDetail(c, t, tr("服务端 ID"), serverFieldLabel(e.ServerID))
		panelsDetail(c, t, tr("设备"), serverDeviceLabel(e))
		panelsDetail(c, t, tr("配对时间"), serverPairedAtLabel(e.PairedAt))
		panelsDetail(c, t, tr("本设备权能"), serverEntryCapsLabel(e))
		panelsDetail(c, t, tr("待审批"), fmt.Sprintf("%d", e.conn.Pending()))
		panelsActions(c, func() {
			ctButtonOn(c, t, "srv:use:"+e.ID, tr("设为当前服务端"), ctButtonPrimary,
				tr("页面与标签随当前服务端切换"), !current, func() { a.selectServer(e.ID) })
			if a.canReconnectEntry(e) {
				ctButton(c, t, "srv:reconnect:"+e.ID, tr("重连"), ctButtonPlain,
					tr("重新连接这台服务端"), func() { a.connectRemote(e) })
			}
			// The embedded server is this machine's own: there is no pairing
			// to undo, so only a paired server offers 解除配对 — and it asks
			// twice, in place (the second click confirms).
			if e.Kind != "local" {
				if a.srvUnpair == e.ID {
					ctButton(c, t, "srv:unpair-go:"+e.ID, tr("确认解除配对"), ctButtonRowDanger,
						tr("从 servers.json 删掉这条配对；这台设备不再连它"), func() { a.unpairServer(e) })
					ctButton(c, t, "srv:unpair-cancel:"+e.ID, tr("取消"), ctButtonPlain,
						tr("保留这条配对"), func() {
							a.srvUnpair = ""
							a.invalidatePage(pageServer)
						})
				} else {
					ctButton(c, t, "srv:unpair:"+e.ID, tr("解除配对"), ctButtonRowDanger,
						tr("把这台服务端从列表里删掉（会再问一次）"), func() {
							a.srvUnpair = e.ID
							a.invalidatePage(pageServer)
						})
				}
			}
		})
	})
}

// openServerPairForm opens the 服务端 page with the pairing form already
// unfolded: what the picker's 添加服务端… does.
func (a *App) openServerPairForm() {
	a.srvAdd = true
	a.srvNote = ""
	a.srvNoteErr = false
	a.openPage(pageServer)
	a.invalidatePage(pageServer)
}

// serverPairForm is the pairing form, under the header row: the pairing URL,
// the optional device name, 配对 / 取消, and the last error or success in the
// server's own words inside the form.
func (a *App) serverPairForm(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Padding(20, 12, 20, 12).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			url := ui.TextInput(c.Key("srv:url"), &a.srvURL).
				Placeholder(tr("配对链接（hufu-pair://…）")).Height(inputH).FontSize(fontBody).Grow(1)
			if url.Submitted() {
				a.startServerPair()
			}
			ui.TextInput(c.Key("srv:name"), &a.srvName).
				Placeholder(tr("设备名（可空）")).Height(inputH).FontSize(fontBody).Width(180)
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctButtonOn(c, t, "srv:pair", tr("配对"), ctButtonPrimary,
				tr("用配对链接配上这台服务端：写好 device.key 与 servers.json 后切过去"),
				!a.srvPairing, func() { a.startServerPair() })
			ctButton(c, t, "srv:pair-cancel", tr("取消"), ctButtonPlain,
				tr("收起配对表单"), func() {
					a.srvAdd = false
					a.srvNote = ""
					a.invalidatePage(pageServer)
				})
			if a.srvNote != "" {
				ui.Text(c, a.srvNote).FontSize(fontSmall).Grow(1).
					TextColor(srvNoteColor(t, a.srvNoteErr))
			}
		})
	})
	ui.Divider(c)
}

// startServerPair redeems the pairing URL off the main thread (the dial and the
// exchange are internal/pairing's). What comes back lands on the main thread:
// servers.json is read again, the new server becomes the current one, the form
// folds up and the page says it paired; a failure leaves the form open with
// the error's own words in it.
func (a *App) startServerPair() {
	if a.srvPairing {
		return
	}
	raw := strings.TrimSpace(a.srvURL)
	if raw == "" {
		a.srvNote = tr("先粘贴服务端给的配对链接")
		a.srvNoteErr = true
		a.invalidatePage(pageServer)
		return
	}
	dir, err := appdir.Dir()
	if err != nil {
		a.srvNote = err.Error()
		a.srvNoteErr = true
		a.invalidatePage(pageServer)
		return
	}
	pair := a.srvPair
	if pair == nil {
		pair = pairing.PairClient
	}
	name := strings.TrimSpace(a.srvName)
	a.srvPairing = true
	a.srvNote = tr("正在配对…")
	a.srvNoteErr = false
	a.invalidatePage(pageServer)
	go func() {
		srv, err := pair(dir, raw, name, time.Now())
		a.onMain(func() {
			a.srvPairing = false
			if err != nil {
				a.srvNote = err.Error()
				a.srvNoteErr = true
				a.invalidatePage(pageServer)
				return
			}
			a.loadServers()
			id := serverKey(srv)
			if a.serverIndex(id) >= 0 {
				a.selectServer(id)
			}
			a.srvAdd = false
			a.srvURL = ""
			a.srvName = ""
			a.srvNote = tr("已配对并切换到 ") + srv.Addr
			a.srvNoteErr = false
			a.invalidatePage(pageServer)
		})
	}()
}

// unpairServer is 解除配对's second click: it drops the entry from servers.json
// (pairing.RemoveServer) and reads the list again. The device key stays — one
// key serves every server this device pairs with — and the page says what it
// did. Removing the server that was in front lands on what is left.
//
// The dropped entry's connection is closed before the list is replaced: the
// old *serverClient would otherwise keep its TLS session and its event reader
// alive, and approvals pushed from a server that is no longer paired would
// still ring in this window.
func (a *App) unpairServer(e serverEntry) {
	dir, err := appdir.Dir()
	if err != nil {
		a.srvNote = err.Error()
		a.srvNoteErr = true
		a.invalidatePage(pageServer)
		return
	}
	if err := pairing.RemoveServer(dir, e.Addr); err != nil {
		a.srvNote = err.Error()
		a.srvNoteErr = true
		a.invalidatePage(pageServer)
		return
	}
	wasCurrent := e.ID == a.curServerID()
	a.srvUnpair = ""
	if a.srvOpen == e.ID {
		a.srvOpen = ""
	}
	if rc, ok := e.conn.(*serverClient); ok {
		rc.Close()
	}
	// The per-server state of a server that is no longer paired goes with it:
	// its workspace, its library state (and status document), its cluster
	// state and what the window read from it (hosts, audit trail, user
	// runbooks) can never be shown again (workspace.go, ops.go, cluster.go,
	// serverdata.go).
	delete(a.workspaces, e.ID)
	delete(a.opss, e.ID)
	delete(a.clusterSts, e.ID)
	delete(a.batchSts, e.ID)
	a.dropServerData(e.ID)
	a.loadServers()
	if wasCurrent {
		a.selectServer(a.curServer)
	}
	a.srvNote = tr("已解除配对：") + e.Name
	a.srvNoteErr = false
	a.invalidatePage(pageServer)
}

// srvNoteColor is the colour of the page's last note: a refusal or failure in
// the danger colour, a success in the success colour.
func srvNoteColor(t *ui.Theme, isErr bool) ui.Color {
	if isErr {
		return t.Danger
	}
	return t.Success
}

// serverFieldLabel names a pairing record field, saying plainly when it was
// not recorded instead of leaving a blank.
func serverFieldLabel(v string) string {
	if strings.TrimSpace(v) == "" {
		return tr("未记录")
	}
	return v
}

// serverDeviceLabel is this device on that server: the name the server keeps
// for it and the device id it gave, or 未记录 for the embedded server.
func serverDeviceLabel(e serverEntry) string {
	parts := make([]string, 0, 2)
	if e.DeviceName != "" {
		parts = append(parts, e.DeviceName)
	}
	if e.DeviceID != "" {
		parts = append(parts, e.DeviceID)
	}
	if len(parts) == 0 {
		return tr("未记录")
	}
	return strings.Join(parts, " · ")
}

// serverPairedAtLabel is when the pairing secret was redeemed.
func serverPairedAtLabel(at time.Time) string {
	if at.IsZero() {
		return tr("未记录")
	}
	return at.Local().Format("2006-01-02 15:04")
}

// serverEntryCapsLabel is the capabilities this device holds on that server:
// every one on the embedded server (the local socket is the authentication), a
// paired server's own record, or the honest "unknown yet".
func serverEntryCapsLabel(e serverEntry) string {
	if e.Kind == "local" {
		return strings.Join(allCaps, " / ")
	}
	if len(e.Caps) == 0 {
		return tr("权能未知（等服务端握手）")
	}
	return strings.Join(e.Caps, " / ")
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
