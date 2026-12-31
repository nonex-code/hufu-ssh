package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// openServers shows the server manager page: every saved connection,
// grouped, with actions to connect, test, edit, delete, and move between
// groups. The clusters the config defines are sections of the same list
// (cluster.go: serverClusterSection). It is a tab of the main window
// (pages.go). Main thread only.
func (a *App) openServers() {
	a.ensureCluster().open = true
	a.openPage(pageServers)
}

func (a *App) closeServers() {
	// A closed page forgets which host it had selected: opening it again starts
	// with the list and the hint.
	a.serversSel = ""
	a.hostsUI.delAlias = ""
	a.closePage(pageServers)
}

// serversConnect opens a session on one host of the manager and puts that
// session in front. The manager steps aside (a.activePage = "") the way a
// click on the session's own tab does (views.go: sessionTab): a 连接 that left
// the assets page covering the new session was a hidden change of state — the
// connecting tab, and the failure pane that says why a dial failed, both
// stayed behind the page. The page's tab and its filters are untouched, so the
// way back finds the list exactly as it was left (Esc still clears the filters
// first once the page is in front again).
func (a *App) serversConnect(alias string) {
	if a.activePage == pageServers {
		a.activePage = ""
		a.askTerminalFocus()
	}
	a.openTerminal(alias)
}

// The server manager's two columns: from serversSplitMinW DIPs of window width
// up the list takes the left and the selected host's details and actions the
// right; a narrower window keeps the one list whose rows expand under
// themselves (serverRowScoped). serversDetailW is the right column's width.
const (
	serversSplitMinW         = 960
	serversDetailW   float32 = 440
)

// serversWide reports whether the manager draws the two columns: the window is
// at least serversSplitMinW DIPs wide.
func serversWide(c *ui.Context) bool {
	w, _ := c.Size()
	return w >= serversSplitMinW
}

// serversView is the manager's page: a header (title, groups, 新建分组, 添加服务器),
// the error banner, the filter row, the selection/bulk row, and then the list:
// the clusters the config defines first (each a section of its own, cluster.go:
// serverClusterSection), then the group sections. The filters and the bulk
// actions sit on two rows of their own so neither can push the other out of a
// narrow window.
//
// A wide window splits the part under the divider in two: the list on the left
// (clusters, groups, hosts) and the selected host's pane on the right. A narrow
// one keeps the single scrolling list, where a host row opens its actions under
// itself.
func (a *App) serversView(c *ui.Context) {
	t := a.applyTheme(c)
	s := a.snapshot()
	query := strings.TrimSpace(a.serverQuery)
	hosts := a.filterHosts(s.hosts, query)
	sections := groupSections(s.groups, hosts, query == "")
	clusters := a.clusterSections()
	wide := serversWide(c)

	// The selected host has to still be in the list: a host that was deleted,
	// or that the filter no longer matches, loses the selection (nothing is
	// auto-selected in its place). Moving a host to another group keeps it.
	sel, hasSel := proto.HostInfo{}, false
	if a.serversSel != "" {
		for _, h := range hosts {
			if h.Alias == a.serversSel {
				sel, hasSel = h, true
				break
			}
		}
		if !hasSel {
			a.serversSel = ""
			a.hostsUI.delAlias = ""
		}
	}

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		a.serversHeader(c, t, hosts, sections)
		if s.serversErr != "" {
			a.serversErrorBanner(c, t, s.serversErr)
		}
		a.hostFilterRow(c, t)
		a.hostBulkRow(c, t, s)
		ui.Divider(c)

		if len(sections) == 0 && len(clusters) == 0 {
			// The empty state fills the space the list would take, so it sits
			// in the middle of the page and not as a line under the divider.
			a.serversEmpty(c, t)
			return
		}
		a.serversListAndDetail(c, t, s, sections, clusters, hosts, sel, hasSel, wide)
	})
}

// serversListAndDetail lays the part under the divider out: one scrolling list
// in a narrow window, the list beside the selected host's pane in a wide one.
func (a *App) serversListAndDetail(c *ui.Context, t *ui.Theme, s uiState, sections []hostGroup, clusters []clusterEntry,
	hosts []proto.HostInfo, sel proto.HostInfo, hasSel, wide bool) {
	list := func() {
		a.serverClusterSections(c, t, clusters, hosts, s.recent)
		for _, g := range sections {
			a.serverGroupSection(c, t, g, s.recent)
		}
	}
	if !wide {
		ui.Scroll(c).Grow(1).Padding(gapSmall, gapWide, gapSmall, gapWide).Gap(2).Children(list)
		return
	}
	ui.Row(c).FillWidth().Grow(1).Children(func() {
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			ui.Scroll(c).Grow(1).FillWidth().Padding(gapSmall, gapWide, gapSmall, gapWide).Gap(2).Children(list)
		})
		a.serversDetailPane(c, t, sel, hasSel, s.recent)
	})
}

// serversDetailPane is the wide window's right column: the selected host's
// details and actions, or the hint to pick one. It scrolls on its own and is
// separated from the list by a hairline, so a long alias or a long note never
// squeezes the list.
func (a *App) serversDetailPane(c *ui.Context, t *ui.Theme, h proto.HostInfo, hasSel bool, recent []recentConn) {
	ui.Column(c).Width(serversDetailW).Shrink(0).FillHeight().
		BorderWidth(0, 0, 0, 1).BorderColor(t.Border).Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Padding(gapMid, gapWide).Gap(gapSmall).Children(func() {
			if !hasSel {
				ui.Column(c).FillWidth().Gap(gapSmall).Padding(0, 4).Children(func() {
					ui.Icon(c, icon("server")).Size(32, 32).TextColor(t.TextMuted.Alpha(0.45))
					ui.Text(c, tr("左边选一台服务器，这里显示它的详情和操作")).
						FontSize(fontBody).TextColor(t.TextMuted)
				})
				return
			}
			a.serverDetailBody(c, t, h, recent)
		})
	})
}

// serverDetailBody is one host's pane: its name and badges, what the catalogue
// says about it, and the four things one does with a server — 连接 (the main
// one), 编辑, 移到分组 and 删除. 删除 asks once more in a strip under those
// buttons (inlineConfirmBar, the same bar the narrow window's row panel draws).
func (a *App) serverDetailBody(c *ui.Context, t *ui.Theme, h proto.HostInfo, recent []recentConn) {
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, h.Alias).FontSize(fontCard).Bold().SingleLine().Tooltip(h.Alias)
			if h.Favorite {
				ui.Text(c, "★").FontSize(fontSmall).TextColor(t.Warning).Tooltip(tr("收藏"))
			}
			if h.Auth != "" {
				ctBadge(c, t, h.Auth, t.TextMuted, 0)
			}
			if a.hostConnected(h.Alias) {
				ctBadge(c, t, tr("已连接"), t.Success, 0)
			}
			if h.Temporary {
				ctBadge(c, t, tr("临时"), t.Warning, 0)
			}
			hostAIBadges(c, t, h)
		})
		ui.Divider(c)
		dash := func(v string) string {
			if strings.TrimSpace(v) == "" {
				return "—"
			}
			return v
		}
		a.serverDetailRow(c, t, tr("地址"), dash(h.Addr))
		a.serverDetailRow(c, t, tr("用户"), dash(h.User))
		a.serverDetailRow(c, t, tr("认证"), dash(h.Auth))
		a.serverDetailRow(c, t, tr("分组"), groupLabel(h.Group))
		a.serverDetailRow(c, t, tr("标签"), dash(strings.Join(h.Tags, " ")))
		a.serverDetailRow(c, t, tr("备注"), dash(h.Notes))
		fav := "—"
		if h.Favorite {
			fav = "★"
		}
		a.serverDetailRow(c, t, tr("收藏"), fav)
		a.serverDetailRow(c, t, tr("转发"), a.hostForwardsText(h.Alias))
		last := "—"
		if at, seen := lastConnected(recent, h.Alias); seen {
			last = shortAgo(at)
		}
		a.serverDetailRow(c, t, tr("最近连接"), last)
		ui.Divider(c)
		a.serverAIPanel(c, t, h, "srv:", true)
		ui.Divider(c)
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			serversActionButton(c, t, "srv:open:"+h.Alias, tr("连接 ")+h.Alias,
				"terminal", tr("连接"), true, func() { a.serversConnect(h.Alias) })
			serverPanelButton(c, t, "srv:edit:"+h.Alias, tr("编辑"),
				tr("编辑 ")+h.Alias, ctButtonRow, func() { a.openEditor(h.Alias) })
			a.groupButton(c, t, h, "srv:")
			serverPanelButton(c, t, "srv:del:"+h.Alias, tr("删除"),
				tr("删除 ")+h.Alias, ctButtonRowDanger, func() { a.confirmDeleteHost(h.Alias) })
		})
		// 删除 asks once more under the buttons (#513), not in a window.
		if a.hostsUI.delAlias == h.Alias {
			inlineConfirmBar(c, t, "srv:del:"+h.Alias,
				tr("删除连接 ")+h.Alias,
				tr("认证、提权口令和隧道配置会一起消失，不能撤销；正在运行的会话不会被断开。"),
				tr("确认删除"),
				func() {
					a.hostsUI.delAlias = ""
					a.deleteHostByAlias(h.Alias)
				},
				func() {
					a.hostsUI.delAlias = ""
					a.invalidateServers()
				})
		}
	})
}

// serverDetailRow is one line of the host pane: the label in a fixed column,
// the value beside it, wrapped and selectable by eye (the whole text is in the
// tooltip for a value the window cuts).
func (a *App) serverDetailRow(c *ui.Context, t *ui.Theme, label, value string) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Start).Children(func() {
		ui.Text(c, label).Width(serversDetailLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, value).Grow(1).Shrink(1).FontSize(fontSmall).TextColor(t.Text).Tooltip(value)
	})
}

// serversDetailLabelW is the label column of one line in the host pane.
const serversDetailLabelW float32 = 76

// hostForwardsText is what the host pane says about a host's tunnels: the
// count and each one, read from the config the manager already has, or a dash
// for a host without any.
func (a *App) hostForwardsText(alias string) string {
	cfg := a.config()
	if cfg == nil {
		return "—"
	}
	h := cfg.Hosts[alias]
	if h == nil || len(h.Forwards) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(h.Forwards))
	for _, fw := range h.Forwards {
		one := fw.Kind + " " + fw.Listen
		if strings.TrimSpace(fw.Target) != "" {
			one += " → " + fw.Target
		}
		parts = append(parts, one)
	}
	return fmt.Sprintf(tr("%d 条：%s"), len(parts), strings.Join(parts, "；"))
}

// selectServerHost makes alias the host the wide window's pane shows. The
// armed 删除 belonged to the host that was selected before, so it is dropped.
func (a *App) selectServerHost(alias string) {
	if a.serversSel == alias {
		return
	}
	a.serversSel = alias
	a.hostsUI.delAlias = ""
	a.invalidateServers()
}

// serversHeader is the title line: how many servers the list shows, how many
// groups, whether a filter is narrowing it, and the two ways to add something.
func (a *App) serversHeader(c *ui.Context, t *ui.Theme, hosts []proto.HostInfo, sections []hostGroup) {
	ui.Row(c).Padding(14, gapWide).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Textf(c, tr("服务器 · %d"), len(hosts)).FontSize(fontPage).Bold()
		named := 0
		for _, g := range sections {
			if g.name != "" {
				named++
			}
		}
		if named > 0 {
			ui.Textf(c, tr("%d 个分组"), named).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if a.serversFilterActive() {
			serversBadge(c, t, tr("筛选中"), t.Accent)
		}
		ui.Spacer(c)
		ctButton(c, t, "srv:newgroup", tr("新建分组"), ctButtonPlain, tr("新建分组"), func() {
			a.openGroupCreate("")
		})
		ctButton(c, t, "srv:add", tr("添加服务器"), ctButtonPrimary, tr("添加一台服务器"), func() {
			a.openEditor("")
		})
	})
}

// serverGroupSection is one group header and its rows, foldable. An empty group
// stays visible: it is how a newly created group is filled. The header is a
// list entry only — the fold control, the name and the count — and the
// group's own actions (添加服务器 / 重命名分组 / 解散分组) open in the panel
// under it, like every other row (#533 原则 2). The name, count and folded hint
// share the free width, so a long group name elides instead of pushing the panel
// out of a narrow window.
func (a *App) serverGroupSection(c *ui.Context, t *ui.Theme, g hostGroup, recent []recentConn) {
	folded := a.collapsedGroup(g.name)

	// The unnamed section has no group to act on: it stays a plain header.
	if g.name == "" {
		ui.Row(c).FillWidth().Height(36).Radius(radiusTab).
			Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			a.serverGroupFold(c, t, g, folded)
			a.serverGroupName(c, t, g, folded)
		})
		a.serverGroupRows(c, t, g, folded, recent)
		return
	}

	key := "srv:grphdr:" + g.name
	open := a.hostsUI.openRow == key
	clicked := panelsRow(c, t, key, open, func() {
		a.serverGroupFold(c, t, g, folded)
		a.serverGroupName(c, t, g, folded)
	})
	if clicked {
		a.toggleServerRow(key, open)
		open = !open
	}
	if open {
		panelsExpand(c, t, func() {
			panelsActions(c, func() {
				serverPanelButton(c, t, "srv:grpadd:"+g.name, tr("添加服务器"),
					tr("在 ")+g.name+tr(" 中添加服务器"), ctButtonRow, func() { a.openEditorInGroup(g.name) })
				serverPanelButton(c, t, "srv:grprename:"+g.name, tr("重命名分组"),
					tr("重命名分组 ")+g.name, ctButtonRow, func() { a.openGroupRename(g.name) })
				serverPanelButton(c, t, "srv:grpdel:"+g.name, tr("解散分组"),
					tr("解散分组 ")+g.name, ctButtonRowDanger, func() { a.confirmDeleteGroup(g.name, len(g.hosts)) })
			})
			// 解散分组 asks once more in this panel (#513), not in a window.
			if a.hostsUI.delGroup == g.name {
				inlineConfirmBar(c, t, "srv:grpdel:"+g.name,
					tr("解散分组 ")+g.name, groupDissolveNote(len(g.hosts)), tr("确认解散"),
					func() {
						a.hostsUI.delGroup = ""
						a.deleteGroup(g.name)
					},
					func() {
						a.hostsUI.delGroup = ""
						a.invalidateServers()
					})
			}
		})
	}
	a.serverGroupRows(c, t, g, folded, recent)
}

// toggleServerRow keeps one expanded row per page: opening one folds the other,
// and a row that folds takes its armed confirmation with it.
func (a *App) toggleServerRow(key string, open bool) {
	a.hostsUI.openRow = ""
	a.hostsUI.delAlias = ""
	a.hostsUI.delGroup = ""
	if !open {
		a.hostsUI.openRow = key
	}
	a.invalidateServers()
}

// serverGroupFold is the group's fold control: it hides and shows the rows of
// one group. It is the group's own disclosure, not a row action.
func (a *App) serverGroupFold(c *ui.Context, t *ui.Theme, g hostGroup, folded bool) {
	if len(g.hosts) > 0 {
		state := a.groupCheckState(g.hosts)
		cb := a.selectionCheckbox(c, t, "srv:grpsel:"+g.name,
			fmt.Sprintf(tr("全选分组 %s"), groupLabel(g.name)), &state)
		if cb.Changed() {
			a.setGroupSelected(g.hosts, state == ui.CheckOn)
			a.invalidateServers()
		}
	}
	chev := ui.ButtonBase(c.Key("srv:fold:" + g.name)).
		Label(tr("折叠或展开分组 ") + groupLabel(g.name)).
		Tooltip(tr("折叠或展开分组 ") + groupLabel(g.name)).Width(panelsChevronW).Height(22).Radius(3)
	chev.Children(func() {
		// The same 22-DIP ▸/▾ marker the tables use, ▾ while the group is open.
		panelsChevron(c, t, !folded)
	})
	if chev.Hovered() {
		chev.Background(t.SurfaceHover)
	}
	if chev.Clicked() {
		a.toggleGroup(g.name)
	}
}

// serverGroupName is the group's name, its count pill and the folded hint.
func (a *App) serverGroupName(c *ui.Context, t *ui.Theme, g hostGroup, folded bool) {
	ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
		color := t.Text
		if g.name == "" {
			color = t.TextMuted
		}
		ui.Text(c, groupLabel(g.name)).FontSize(fontBody).Bold().TextColor(color).
			SingleLine().Tooltip(groupLabel(g.name))
		ui.Row(c).Padding(1, 7).Radius(5).Background(t.Background).Shrink(0).Children(func() {
			ui.Textf(c, "%d", len(g.hosts)).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		if folded {
			ui.Text(c, tr("已折叠")).FontSize(fontMicro).TextColor(t.TextMuted).Shrink(0)
		}
	})
}

// serverGroupRows is what a group lists: its servers, or — for an empty group —
// a row of its own whose panel holds the one way to fill it.
func (a *App) serverGroupRows(c *ui.Context, t *ui.Theme, g hostGroup, folded bool, recent []recentConn) {
	if folded {
		return
	}
	if len(g.hosts) == 0 {
		key := "srv:grpempty:" + g.name
		open := a.hostsUI.openRow == key
		clicked := panelsRow(c, t, key, open, func() {
			ui.Text(c, tr("这个分组还没有服务器。")).
				FontSize(fontSmall).TextColor(t.TextMuted).Grow(1)
		})
		if clicked {
			a.toggleServerRow(key, open)
			open = !open
		}
		if open {
			panelsExpand(c, t, func() {
				panelsActions(c, func() {
					serverPanelButton(c, t, "srv:emptyadd:"+g.name, tr("添加服务器"),
						tr("在 ")+g.name+tr(" 中添加服务器"), ctButtonRow, func() { a.openEditorInGroup(g.name) })
				})
			})
		}
		return
	}
	for _, h := range g.hosts {
		a.serverRow(c, t, h, recent)
	}
}

// hostFilterRow is the keyword, tag and group filter. The search box takes the
// free width; Enter on it connects when exactly one server is left, the quick
// connect the start page already has. 清空筛选 shows only while a filter is on.
func (a *App) hostFilterRow(c *ui.Context, t *ui.Theme) {
	ui.Row(c).Padding(0, gapWide, gapSmall, gapWide).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		search := ui.TextInput(c.Key("srv:search"), &a.serverQuery).
			Placeholder(tr("搜索别名 / 地址 / 分组")).
			Label(tr("搜索服务器")).
			Tooltip(tr("搜索别名 / 地址 / 分组；回车连接唯一匹配")).Grow(1)
		search.OnSubmit(func() {
			hosts := a.filterHosts(a.snapshot().hosts, strings.TrimSpace(a.serverQuery))
			if len(hosts) == 1 {
				a.serversConnect(hosts[0].Alias)
			}
		})
		ui.TextInput(c.Key("srv:tagfilter"), &a.hostsUI.tagFilter).
			Placeholder(tr("标签过滤 env=prod")).Label(tr("标签过滤 env=prod")).Width(170)
		ui.TextInput(c.Key("srv:groupfilter"), &a.hostsUI.groupFilter).
			Placeholder(tr("分组过滤")).Label(tr("分组过滤")).Width(120)
		if a.serversFilterActive() {
			ctButton(c, t, "srv:clearfilter", tr("清空筛选"), ctButtonPlain,
				tr("清空关键词、标签与分组过滤"), func() {
					a.clearServerFilters()
					a.invalidateServers()
				})
		}
	})
}

// hostBulkRow is the selection and the bulk actions. 批量执行/批量传输 stay
// disabled while nothing is selected: with no target they could only open a
// dialog that fails on submit. The buttons are the compact kind so the six of
// them and the counter fit even in the manager's 560px minimum width.
func (a *App) hostBulkRow(c *ui.Context, t *ui.Theme, s uiState) {
	selected := a.selectedCount()
	ui.Row(c).Padding(0, gapWide, gapSmall, gapWide).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		serversRowButton(c, t, "srv:seltag", tr("全选标签"), true, func() {
			if n := a.selectTagged(s.hosts); n > 0 {
				a.invalidateServers()
			}
		})
		serversRowButton(c, t, "srv:selgroup", tr("全选分组"), true, func() {
			if n := a.selectGrouped(s.hosts); n > 0 {
				a.invalidateServers()
			}
		})
		serversRowButton(c, t, "srv:selall", tr("全选筛选结果"), true, func() {
			a.selectMatching(s.hosts, config.HostFilter{
				Keyword: a.serverQuery,
				Tags:    config.ParseTags(a.hostsUI.tagFilter),
				Group:   strings.TrimSpace(a.hostsUI.groupFilter),
			})
			a.invalidateServers()
		})
		serversRowButton(c, t, "srv:selclear", tr("清空选择"), true, func() {
			a.clearSelection()
			a.invalidateServers()
		})
		ui.Spacer(c)
		ui.Textf(c, tr("已选 %d"), selected).FontSize(fontSmall).TextColor(t.TextMuted).Shrink(0)
		serversRowButton(c, t, "srv:batchexec", tr("批量执行"), selected > 0, func() {
			a.openBatch("exec")
		})
		serversRowButton(c, t, "srv:batchtransfer", tr("批量传输"), selected > 0, func() {
			a.openBatch("transfer")
		})
	})
}

// filterHosts is the manager's search: free text (alias, user@addr, group,
// notes, tags), one or more tags, and an exact group name.
func (a *App) filterHosts(hosts []proto.HostInfo, query string) []proto.HostInfo {
	hosts = favoriteOrder(hosts, a.bookmarkOrder())
	filter := config.HostFilter{
		Keyword: query,
		Tags:    config.ParseTags(a.hostsUI.tagFilter),
		Group:   strings.TrimSpace(a.hostsUI.groupFilter),
	}
	if !filter.Active() {
		return hosts
	}
	out := make([]proto.HostInfo, 0, len(hosts))
	for _, h := range hosts {
		if filter.Match(protoHostMeta(h)) {
			out = append(out, h)
		}
	}
	return out
}

// serverClusterSections are the configured clusters at the top of the list:
// each one a section of the manager (cluster.go: serverClusterSection), under a
// small heading naming what they are. A filter that leaves a cluster without
// any matching member hides its section — unless it is the open one, whose
// matrix the operator is looking at.
func (a *App) serverClusterSections(c *ui.Context, t *ui.Theme, entries []clusterEntry, hosts []proto.HostInfo, recent []recentConn) {
	if len(entries) == 0 {
		return
	}
	byAlias := make(map[string]proto.HostInfo, len(hosts))
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	filtered := a.serversFilterActive()
	open := a.ensureCluster().sel
	type section struct {
		entry   clusterEntry
		members []proto.HostInfo
	}
	shown := make([]section, 0, len(entries))
	for _, e := range entries {
		members := make([]proto.HostInfo, 0, len(e.Members))
		for _, alias := range e.Members {
			if h, ok := byAlias[alias]; ok {
				members = append(members, h)
			}
		}
		if filtered && len(members) == 0 && open != e.Name {
			continue
		}
		shown = append(shown, section{entry: e, members: members})
	}
	if len(shown) == 0 {
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(6, 0).Children(func() {
		ui.Icon(c, icon("server")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("集群")).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
		ui.Text(c, tr("成员来自配置的 clusters；展开一个集群看它的监控矩阵与运行")).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine().Shrink(1)
	})
	for _, s := range shown {
		a.serverClusterSection(c, t, s.entry, s.members, recent)
	}
}

// serverRow is one connection: in a narrow window a list entry only — the
// alias, its favourite mark, the auth pill and the 已连接 pill above, the
// user@address, tags, notes and last connection below, and a chevron at the
// end, a click opening its actions (连接 / 编辑 / 移到分组 / 删除) in a panel
// right under it, one row at a time (#533 原则 2); in a wide window the same
// row selects the host for the pane on the right (serverRowWide). Both lines
// elide with the window and keep the whole text in their tooltip.
func (a *App) serverRow(c *ui.Context, t *ui.Theme, h proto.HostInfo, recent []recentConn) {
	a.serverRowScoped(c, t, h, recent, "srv:")
}

// serverRowScoped is serverRow under a key prefix. One host is listed twice:
// once under its host group and, while its cluster's section is open, once
// under the cluster too; the two rows act alike and carry different keys, so
// neither shadows the other.
//
// In a wide window the row is a list entry only — a click selects the host and
// the pane on the right shows its details and actions (serverRowWide); in a
// narrow one the same click opens those actions under the row (#533 原则 2).
// Both shapes use the same key, and only one of them is drawn at a time.
func (a *App) serverRowScoped(c *ui.Context, t *ui.Theme, h proto.HostInfo, recent []recentConn, prefix string) {
	if serversWide(c) {
		a.serverRowWide(c, t, h, recent, prefix)
		return
	}
	key := prefix + "row:" + h.Alias
	open := a.hostsUI.openRow == key
	clicked := panelsRow(c, t, key, open, func() {
		state := a.hostCheckState(h.Alias)
		cb := a.selectionCheckbox(c, t, prefix+"sel:"+h.Alias, fmt.Sprintf(tr("选择 %s"), h.Alias), &state)
		if cb.Changed() {
			a.setHostSelected(h.Alias, state == ui.CheckOn)
			a.invalidateServers()
		}
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.Alias).FontSize(fontBody).Bold().SingleLine().Tooltip(h.Alias)
				if h.Favorite {
					ui.Text(c, "★").FontSize(fontSmall).TextColor(t.Warning).Tooltip(tr("收藏"))
				}
				if h.Auth != "" {
					ctBadge(c, t, h.Auth, t.TextMuted, 0)
				}
				if a.hostConnected(h.Alias) {
					ctBadge(c, t, tr("已连接"), t.Success, 0)
				}
				hostAIBadges(c, t, h)
			})
			at, seen := lastConnected(recent, h.Alias)
			serverRowNote(c, t, h, at, seen)
		})
	})
	if clicked {
		a.toggleServerRow(key, open)
		open = !open
	}
	if !open {
		return
	}
	panelsExpand(c, t, func() {
		panelsActions(c, func() {
			serversActionButton(c, t, prefix+"open:"+h.Alias, tr("连接 ")+h.Alias,
				"terminal", tr("连接"), true, func() { a.serversConnect(h.Alias) })
			serverPanelButton(c, t, prefix+"edit:"+h.Alias, tr("编辑"),
				tr("编辑 ")+h.Alias, ctButtonRow, func() { a.openEditor(h.Alias) })
			a.groupButton(c, t, h, prefix)
			serverPanelButton(c, t, prefix+"del:"+h.Alias, tr("删除"),
				tr("删除 ")+h.Alias, ctButtonRowDanger, func() { a.confirmDeleteHost(h.Alias) })
		})
		// The same AI switches the wide window's pane shows, under the row's
		// own panel: a narrow window works on one host at a time too.
		a.serverAIPanel(c, t, h, prefix, false)
		// 删除 asks once more in this panel (#513), not in a window.
		if a.hostsUI.delAlias == h.Alias {
			inlineConfirmBar(c, t, prefix+"del:"+h.Alias,
				tr("删除连接 ")+h.Alias,
				tr("认证、提权口令和隧道配置会一起消失，不能撤销；正在运行的会话不会被断开。"),
				tr("确认删除"),
				func() {
					a.hostsUI.delAlias = ""
					a.deleteHostByAlias(h.Alias)
				},
				func() {
					a.hostsUI.delAlias = ""
					a.invalidateServers()
				})
		}
	})
}

// serverRowWide is one host in the wide manager's list: a list entry only —
// the whole row is the click target and a click selects the host, whose details
// and actions show in the pane on the right. It keeps the row's own key
// (prefix + row:<alias>) and the checkbox the bulk actions read; the selected
// row carries the accent border and the hover ground, like the library's list.
func (a *App) serverRowWide(c *ui.Context, t *ui.Theme, h proto.HostInfo, recent []recentConn, prefix string) {
	key := prefix + "row:" + h.Alias
	selected := a.serversSel == h.Alias
	bg, border := t.Surface, t.Border
	if selected {
		bg, border = t.SurfaceHover, t.Accent
	}
	// The row is one button. Its accessible name carries its role (服务器 prod)
	// so the alias text stays a text of its own — the tooltip and the name
	// both keep the whole alias.
	row := ui.ButtonBase(c.Key(key)).Label(tr("服务器 ")+h.Alias).Tooltip(h.Alias).
		FillWidth().Gap(gapSmall).Radius(radiusTab).Padding(4, 4).
		AlignItems(ui.Center).Background(bg).Border(1, border)
	row.Children(func() {
		state := a.hostCheckState(h.Alias)
		cb := a.selectionCheckbox(c, t, prefix+"sel:"+h.Alias, fmt.Sprintf(tr("选择 %s"), h.Alias), &state)
		if cb.Changed() {
			a.setHostSelected(h.Alias, state == ui.CheckOn)
			a.invalidateServers()
		}
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.Alias).FontSize(fontBody).Bold().SingleLine().Tooltip(h.Alias)
				if h.Favorite {
					ui.Text(c, "★").FontSize(fontSmall).TextColor(t.Warning).Tooltip(tr("收藏"))
				}
				if h.Auth != "" {
					ctBadge(c, t, h.Auth, t.TextMuted, 0)
				}
				if a.hostConnected(h.Alias) {
					ctBadge(c, t, tr("已连接"), t.Success, 0)
				}
				if h.Temporary {
					ctBadge(c, t, tr("临时"), t.Warning, 0)
				}
				hostAIBadges(c, t, h)
			})
			at, seen := lastConnected(recent, h.Alias)
			serverRowNote(c, t, h, at, seen)
		})
	})
	if row.Hovered() && !selected {
		row.Background(t.SurfacePressed)
	}
	if row.Clicked() && !selected {
		a.selectServerHost(h.Alias)
	}
}

// serverPanelButton is one row action inside an open row's panel: the compact
// button, keeping the text, the danger colour and the key it had, with the row's
// own name as its accessible name — 编辑 prod still says which row it acts on
// and what a screen reader reads out.
func serverPanelButton(c *ui.Context, t *ui.Theme, key, text, name string, kind ctButtonKind, on func()) {
	ctButton(c, t, key, text, kind, name, on).Label(name)
}

// groupButton moves one server between groups without opening its form.
func (a *App) groupButton(c *ui.Context, t *ui.Theme, h proto.HostInfo, prefix string) {
	label := tr("把 ") + h.Alias + tr(" 移到分组")
	btn := ui.ButtonBase(c.Key(prefix + "group:" + h.Alias)).Label(label).Tooltip(label).
		Width(controlH).Height(controlH).Radius(radiusTab)
	btn.Children(func() {
		ui.Icon(c, icon("folder")).Size(iconSize, iconSize).TextColor(t.TextMuted)
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	groups := a.groupChoices()
	btn.PopoverMenuButton(func(m *ui.Menu) {
		if h.Group != "" {
			if m.Item(tr("移出分组")).Chosen() {
				a.moveHostToGroup(h.Alias, "")
			}
			m.Separator()
		}
		for _, g := range groups {
			it := m.Item(g).Radio(g == h.Group)
			if it.Chosen() && g != h.Group {
				a.moveHostToGroup(h.Alias, g)
			}
		}
		if len(groups) > 0 {
			m.Separator()
		}
		if m.Item(tr("新建分组…")).Chosen() {
			a.openGroupCreate(h.Alias)
		}
	})
}

// confirmDeleteHost arms the confirmation of one connection's deletion: the
// strip is drawn in that row's own panel (serverRowScoped) and 确认 runs the
// delete (#513).
func (a *App) confirmDeleteHost(alias string) {
	a.hostsUI.delAlias = alias
	a.invalidateServers()
}

// deleteHostByAlias removes one connection (host_delete). A delete cannot race
// a save from the connection form: both are one config_edit carrying the
// revision the snapshot was read at, so the loser is refused with
// config_stale instead of silently overwriting. Failures show in the manager.
func (a *App) deleteHostByAlias(alias string) {
	if a.client() == nil {
		a.setServersErr(tr("agent 未就绪"))
		return
	}
	a.setServersErr("")
	go func() {
		err := a.configEdit(proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: alias})
		a.onMain(func() {
			if err != nil {
				a.setServersErr(tr("删除失败：") + err.Error())
				return
			}
			// Drop it from the list at once, then resync with the server.
			a.mu.Lock()
			kept := make([]proto.HostInfo, 0, len(a.hosts))
			for _, h := range a.hosts {
				if h.Alias != alias {
					kept = append(kept, h)
				}
			}
			a.hosts = kept
			a.mu.Unlock()
			a.invalidate()
			a.refreshHosts()
			a.invalidateServers()
		})
	}()
}

func (a *App) setServersErr(msg string) {
	a.mu.Lock()
	a.serversErr = msg
	a.mu.Unlock()
	a.invalidateServers()
}

func (a *App) invalidateServers() {
	a.invalidatePage(pageServers)
}
