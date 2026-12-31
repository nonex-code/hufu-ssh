package gui

import "github.com/egoist/mygo/ui"

// monitorPageView is the 监控 page: the hosts of the current server, one row
// each, for the cross-host samples the server will keep (design #109/#112).
//
// The samples are not wired yet (the server-side sampler arrives with the
// control plane), so the table draws the hosts and says plainly that the
// numbers are not there — it does not invent them and it does not draw an
// empty list. Per-host detail already lives in the session's 详情 pane
// (monitor.go: monitorView).
func (a *App) monitorPageView(c *ui.Context, t *ui.Theme) {
	s := a.snapshot()
	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).Padding(20, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("监控")).FontSize(fontPage).Bold()
			ui.Spacer(c)
			ui.Text(c, tr("单机详情在会话的「详情」面板")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Padding(20).Gap(gapTight).Children(func() {
			ui.Text(c, tr("跨主机采样要服务端的常驻采集（尚未接入）：下表是这台服务端的主机，数值留空。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
			if note := a.localDataNote(); note != "" {
				ui.Text(c, note).FontSize(fontSmall).TextColor(t.Warning)
			}
			if len(s.hosts) == 0 {
				ui.Text(c, tr("这台服务端还没有主机。")).FontSize(fontBody).TextColor(t.TextMuted)
				return
			}
			// The header row, then one row per host: no 操作 column, the
			// columns line up (MEMORY #2).
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(4, 0).Children(func() {
				monitorCell(c, t, tr("主机"), 0)
				monitorCell(c, t, tr("状态"), 96)
				monitorCell(c, t, tr("CPU%"), 72)
				monitorCell(c, t, tr("内存%"), 72)
				monitorCell(c, t, tr("磁盘%"), 72)
			})
			for _, h := range s.hosts {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(4, 0).Children(func() {
					monitorCell(c, t, h.Alias, 0)
					monitorCell(c, t, tr("未采集"), 96)
					monitorCell(c, t, "—", 72)
					monitorCell(c, t, "—", 72)
					monitorCell(c, t, "—", 72)
				})
			}
		})
	})
}

// monitorCell is one cell of the monitor table: a fixed width for the numeric
// columns, the rest of the row for the host name.
func monitorCell(c *ui.Context, t *ui.Theme, text string, width float32) {
	el := ui.Text(c, text).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
	if width <= 0 {
		el = el.Grow(1)
	} else {
		el = el.Width(width)
	}
}

// localDataNote is the line the data pages show while their numbers still come
// from the local daemon: the window is on a remote server, and saying nothing
// would put the local catalogue under a remote server's name (W8 UI-4). The
// monitor page is its caller.
func (a *App) localDataNote() string {
	if a.curServerID() == localServerID {
		return ""
	}
	return tr("这页的数据仍来自本机 daemon（远程服务端的数据接口尚未接入）")
}
