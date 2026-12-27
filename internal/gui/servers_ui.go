package gui

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The server manager's own building blocks: the bits of the view that are not
// one line of the layout (servers.go). Keeping them here leaves the page itself
// readable as header, filters, list.

// serversFilterActive reports whether a keyword, a tag or a group filter is
// narrowing the list: the header then says 筛选中 and offers 清空筛选, so an
// empty result never looks like a vanished catalogue.
func (a *App) serversFilterActive() bool {
	return strings.TrimSpace(a.serverQuery) != "" ||
		strings.TrimSpace(a.hostsUI.tagFilter) != "" ||
		strings.TrimSpace(a.hostsUI.groupFilter) != ""
}

// clearServerFilters drops all three filter fields at once (the Esc key and the
// 清空筛选 button).
func (a *App) clearServerFilters() {
	a.serverQuery = ""
	a.hostsUI.tagFilter = ""
	a.hostsUI.groupFilter = ""
}

// hostConnected reports whether any open, non-local session runs on that saved
// alias: the manager marks those rows so a second tab is a choice, not a guess.
// Main thread only, like every reader of a.tabs.
func (a *App) hostConnected(alias string) bool {
	for _, tb := range a.tabs {
		if tb == nil || tb.closed || tb.isLocal() {
			continue
		}
		if tb.host == alias {
			return true
		}
	}
	return false
}

// lastConnected is the most recent connection time recorded for a saved alias,
// if the app remembers one.
func lastConnected(recent []recentConn, alias string) (time.Time, bool) {
	var at time.Time
	found := false
	for _, r := range recent {
		if r.Alias != alias || r.At.IsZero() {
			continue
		}
		if !found || r.At.After(at) {
			at, found = r.At, true
		}
	}
	return at, found
}

// serversActionButton is a row action that shows a short word (with its icon)
// instead of a bare glyph: 连接 and 运维… are the two things one does with a
// server, and a row full of identical icons hides which one is the main act.
// The accessible name still carries the alias (连接 prod), so screen readers and
// tests tell the rows apart.
func serversActionButton(c *ui.Context, t *ui.Theme, key, label, iconName, text string, primary bool, on func()) ui.Element {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(0, 9).Radius(radiusTab).Gap(gapTight).
		Border(1, t.Border).Background(t.Surface)
	color, hover := t.Text, t.SurfaceHover
	if primary {
		color, hover = t.AccentText, t.AccentHover
		el = el.Background(t.Accent).BorderColor(t.Accent)
	}
	el.Children(func() {
		ui.Icon(c, icon(iconName)).Size(iconSize-2, iconSize-2).TextColor(color)
		ui.Text(c, text).FontSize(fontSmall).TextColor(color).SingleLine()
	})
	if el.Hovered() {
		el.Background(hover)
	}
	if el.Clicked() && on != nil {
		on()
	}
	return el
}

// serversRowButton is the compact button of the selection row: the small type
// and tight padding keep six actions and the counter on one line even at the
// manager's 560px minimum width. It draws the same pill as ctButton's row kind
// and adds the disabled look ctButton has not got, which 批量执行/批量传输 need
// while nothing is selected.
func serversRowButton(c *ui.Context, t *ui.Theme, key, label string, enabled bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).Height(controlH-6).Padding(0, 8).
		Radius(radiusTab).Border(1, t.Border).Background(t.Surface)
	color := t.Text
	if !enabled {
		color = t.TextMuted.Alpha(0.6)
		el = el.BorderColor(t.Border.Alpha(0.5)).Disabled(true)
	} else if el.Hovered() {
		el = el.Background(t.SurfaceHover)
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(fontMicro).TextColor(color).SingleLine()
	})
	if el.Clicked() && enabled && on != nil {
		on()
	}
}

// serversBadge is a small state pill in the manager's header (筛选中): no
// fixed width, the micro type on a tint of the colour.
func serversBadge(c *ui.Context, t *ui.Theme, text string, color ui.Color) {
	ui.Row(c).Padding(2, 7).Radius(5).Background(color.Alpha(0.14)).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(fontMicro).TextColor(color).SingleLine()
	})
}

// serversErrorBanner keeps the manager's last error on screen until it is
// dismissed or replaced: a failure that scrolls away with the list reads as if
// the action worked. 关闭提示 clears a.serversErr (setServersErr).
func (a *App) serversErrorBanner(c *ui.Context, t *ui.Theme, msg string) {
	ui.Row(c).Padding(0, gapWide, gapSmall, gapWide).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 10).Gap(gapSmall).AlignItems(ui.Center).Radius(radiusTab).
			Background(t.Danger.Alpha(0.10)).Border(1, t.Danger.Alpha(0.35)).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, msg).FontSize(fontSmall).TextColor(t.Danger).Grow(1)
			dismiss := ui.ButtonBase(c.Key("srv:errdismiss")).Label(tr("关闭提示")).Tooltip(tr("关闭提示")).
				Width(controlH).Height(controlH).Radius(radiusTab)
			dismiss.Children(func() {
				ui.Icon(c, icon("x")).Size(iconSize, iconSize).TextColor(t.Danger)
			})
			if dismiss.Hovered() {
				dismiss.Background(t.Danger.Alpha(0.15))
			}
			if dismiss.Clicked() {
				a.setServersErr("")
			}
		})
	})
}

// serversEmpty is the empty state of the list, for both cases that used to be
// one line of grey text: a catalogue with no servers yet (two ways to start),
// and a search or filter that matches nothing (one way back).
func (a *App) serversEmpty(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Grow(1).Justify(ui.Center).AlignItems(ui.Center).
		Gap(gapSmall).Padding(0, 24).Children(func() {
		ui.Icon(c, icon("terminal")).Size(32, 32).TextColor(t.TextMuted.Alpha(0.45))
		if a.serversFilterActive() {
			ui.Text(c, tr("没有匹配的服务器。")).FontSize(fontBody).TextColor(t.TextMuted).TextAlign(ui.Center)
			ui.Text(c, tr("换个关键词，或清空筛选查看全部。")).FontSize(fontMicro).TextColor(t.TextMuted).TextAlign(ui.Center)
			ctButton(c, t, "srv:emptyclear", tr("清空筛选"), ctButtonPlain, tr("清空关键词、标签与分组过滤"), func() {
				a.clearServerFilters()
				a.invalidateServers()
			})
			return
		}
		ui.Text(c, tr("还没有服务器。")).FontSize(fontBody).TextColor(t.TextMuted).TextAlign(ui.Center)
		ui.Text(c, tr("点右上角的「添加服务器」添加一台，或先「新建分组」再往里填。")).
			FontSize(fontMicro).TextColor(t.TextMuted).TextAlign(ui.Center)
		ui.Row(c).Gap(gapSmall).Children(func() {
			ctButton(c, t, "srv:emptyadd", tr("添加第一台服务器"), ctButtonPrimary, "", func() { a.openEditor("") })
			ctButton(c, t, "srv:emptynewgroup", tr("新建分组"), ctButtonPlain, "", func() { a.openGroupCreate("") })
		})
	})
}

// serverRowNote is the muted second line of a row: the address, then tags,
// notes and the last connection, each on its own elided run so a long one gives
// way instead of pushing the actions out of the window.
func serverRowNote(c *ui.Context, t *ui.Theme, h proto.HostInfo, at time.Time, seen bool) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		addr := h.User + "@" + h.Addr
		ui.Text(c, addr).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted).
			SingleLine().Tooltip(addr)
		if len(h.Tags) > 0 {
			tags := strings.Join(h.Tags, " ")
			ui.Text(c, tags).FontSize(fontMicro).TextColor(t.Accent).
				SingleLine().Tooltip(tags)
		}
		if h.Notes != "" {
			ui.Text(c, h.Notes).FontSize(fontMicro).TextColor(t.TextMuted).
				SingleLine().Tooltip(h.Notes)
		}
		if seen {
			ui.Text(c, tr("上次连接 ")+shortAgo(at)).FontSize(fontMicro).TextColor(t.TextMuted).
				SingleLine()
		}
	})
}
