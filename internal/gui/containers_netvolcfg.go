package gui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The 网络 / 存储卷 / 配置 tabs: for each resource kind a list, a create form and a
// 删除 per row (存储卷 also gets 清理未使用 and an inspect summary per volume).
// Every read goes over hooks.run; every changing action is plan-first — it
// only arms the shared confirmation strip (armPendingWrite with its own build
// func) and is sent, with RequireApproval, when the human presses 确认.
//
// The three tabs are dispatched before containers.go looks at cp.note, so they
// are rendered on a host without docker/podman too: each of them answers with
// a note instead of an error (see resourceGuard).
//
// podman answers network and volume with the same sub-commands docker has.
// `config` is a docker swarm object: podman has none, and a docker host that
// never joined a swarm refuses every config command. Both are ordinary
// answers, so they become a note (resourceGuard, IsSwarmUnavailable), never
// the red error line.

// resourceKind is which of the three resource tabs a read or a write belongs
// to. A byte because it also indexes the per kind flags of netVolState.
type resourceKind uint8

const (
	resNetwork resourceKind = iota
	resVolume
	resConfig
)

// resList is one resource tab's last read: the raw output, the note that
// replaces the list (a host that is not a swarm manager), and why a read
// failed. Per kind, so a failure on 网络 cannot paint the 存储卷 card red.
type resList struct {
	out       string
	note      string
	err       string
	busy      bool
	noBackend bool
}

// netVolState is the state shared by the 网络, 存储卷 and 配置 tabs: one list per
// resource kind, the three create forms, the volume inspect summary and the
// flag that says a kind's write has to be re-read. Reached through
// containerPane.netVolState().
type netVolState struct {
	net, vol, cfg resList

	netName, netDriver, netSubnet string
	volName, volDriver            string
	cfgName, cfgPath              string

	// volSel is the volume whose inspect summary is open; volDetail is that
	// summary (or volDetailErr why there is none).
	volSel       string
	volDetail    container.VolumeDetail
	volDetailErr string

	// stale[kind] is set when a write of that kind was armed: once the shared
	// strip settles the tab re-reads its own list (resourceAutoRead).
	stale [3]bool
}

// list is the resList of one kind.
func (nv *netVolState) list(kind resourceKind) *resList {
	switch kind {
	case resVolume:
		return &nv.vol
	case resConfig:
		return &nv.cfg
	}
	return &nv.net
}

// --- reads ────────────────────────────────────────────────────────────────

// resourceListCommand is the read-only list command of one kind.
func resourceListCommand(b container.Backend, kind resourceKind) (string, error) {
	switch kind {
	case resVolume:
		return container.VolumesCommand(b)
	case resConfig:
		return container.ConfigsCommand(b)
	}
	return container.NetworksCommand(b)
}

// refreshResources re-reads whichever of the three resource tabs is current.
// containers.go calls it on the header 刷新 and when a resource tab is opened.
func (a *App) refreshResources(tb *terminalTab) {
	switch tb.containerPane.tab {
	case containerTabNetwork:
		a.refreshResource(tb, resNetwork)
	case containerTabVolume:
		a.refreshResource(tb, resVolume)
	case containerTabConfig:
		a.refreshResource(tb, resConfig)
	}
}

// refreshResource reads the list of one kind. It never changes the host, so it
// goes over hooks.run and needs no approval. A failed read lands in this
// kind's own err (shown inside the list card), not in the page's error line.
func (a *App) refreshResource(tb *terminalTab, kind resourceKind) {
	cp := &tb.containerPane
	st := cp.netVolState().list(kind)
	if st.busy {
		return
	}
	st.err = ""
	st.note = ""
	st.noBackend = false
	// Nothing to read with: the view says so and the next probe (or 重新探测)
	// clears noBackend, which is what makes the tab fill itself in then.
	if cp.backend == "" {
		st.out = ""
		st.noBackend = true
		a.invalidate()
		return
	}
	// A swarm object on podman is not a failure, it is the wrong runtime; the
	// view names that once. Nothing is sent.
	if kind == resConfig && !container.ConfigSupported(cp.backend) {
		st.out = ""
		a.invalidate()
		return
	}
	cmd, err := resourceListCommand(cp.backend, kind)
	if err != nil {
		st.out = ""
		st.err = err.Error()
		a.invalidate()
		return
	}
	st.busy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	apply := func(out string, rerr error) {
		st.busy = false
		if rerr != nil {
			st.out = ""
			// "This node is not a swarm manager" is what a single host docker
			// answers: a note, not an error to chase.
			if kind == resConfig && container.IsSwarmUnavailable(rerr.Error()) {
				st.err = ""
				st.note = tr("这台主机没有启用 swarm manager：docker config 只在 swarm 里有意义") + " — " + rerr.Error()
			} else {
				st.err = rerr.Error()
			}
			a.invalidate()
			return
		}
		st.err = ""
		st.note = ""
		st.out = out
		a.invalidate()
	}
	work := func() (string, error) {
		return hooks.run(context.Background(), host, cmd, false, containerExecMaxBytes)
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		out, err := work()
		a.onMain(func() { apply(out, err) })
	}()
}

// resourceAutoRead fills a resource tab when a read is due although nobody
// pressed 刷新, which happens twice:
//
//   - the pane has just learned which backend to use. These tabs are
//     dispatched before containers.go looks at cp.note, so a tab opened while
//     the probe was still running drew the "no docker / podman" note and has
//     to fill itself in once the answer is there;
//   - an armed write of this kind has settled. The shared confirmation strip
//     refreshes the container list after a write (its kinds are container /
//     compose / k8s), so a network / volume / config write is re-read here —
//     waiting for cp.busy, because the write itself is still in flight until
//     then.
func (a *App) resourceAutoRead(tb *terminalTab, kind resourceKind) {
	cp := &tb.containerPane
	nv := cp.netVolState()
	st := nv.list(kind)
	if cp.busy || st.busy || cp.pendingWrite() != nil {
		return
	}
	if nv.stale[kind] {
		nv.stale[kind] = false
		a.refreshResource(tb, kind)
		return
	}
	if st.noBackend && cp.backend != "" {
		a.refreshResource(tb, kind)
	}
}

// loadVolumeInspect reads one volume's inspect JSON and keeps the summary the
// detail card shows. Read-only.
func (a *App) loadVolumeInspect(tb *terminalTab, name string) {
	cp := &tb.containerPane
	nv := cp.netVolState()
	cmd, err := container.VolumeInspectCommand(cp.backend, name)
	if err != nil {
		nv.volSel = name
		nv.volDetail = container.VolumeDetail{}
		nv.volDetailErr = err.Error()
		a.invalidate()
		return
	}
	nv.volSel = name
	nv.volDetail = container.VolumeDetail{}
	nv.volDetailErr = ""
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	apply := func(out string, rerr error) {
		if rerr != nil {
			nv.volDetailErr = rerr.Error()
			a.invalidate()
			return
		}
		d, perr := container.ParseVolumeInspect(out)
		if perr != nil {
			nv.volDetailErr = perr.Error()
			a.invalidate()
			return
		}
		nv.volDetailErr = ""
		nv.volDetail = d
		a.invalidate()
	}
	work := func() (string, error) {
		return hooks.run(context.Background(), host, cmd, false, containerExecMaxBytes)
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		out, err := work()
		a.onMain(func() { apply(out, err) })
	}()
}

// --- writes ───────────────────────────────────────────────────────────────

// armResource arms the confirmation strip for one changing resource action and
// remembers that this kind's list has to be re-read once the strip settles.
// The build func is the pure command builder of internal/container, so a name
// or a path that cannot be acted on never arms the strip: armPendingWrite
// shows the reason in the page's error line instead.
func (a *App) armResource(tb *terminalTab, kind resourceKind, action, name string, build func(container.Backend) (string, error)) {
	a.armPendingWrite(tb, &guiPendingWrite{kind: "resource", action: action, name: name, build: build})
	if tb.containerPane.pendingWrite() != nil {
		tb.containerPane.netVolState().stale[kind] = true
	}
}

// The form values are read once, here, so what the strip shows is what the
// click found — editing a field afterwards cannot quietly change an armed
// command.
func (a *App) armNetworkCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.netName)
	driver := strings.TrimSpace(nv.netDriver)
	subnet := strings.TrimSpace(nv.netSubnet)
	a.armResource(tb, resNetwork, "create", name, func(b container.Backend) (string, error) {
		return container.NetworkCreateCommand(b, name, driver, subnet)
	})
}

func (a *App) armVolumeCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.volName)
	driver := strings.TrimSpace(nv.volDriver)
	a.armResource(tb, resVolume, "create", name, func(b container.Backend) (string, error) {
		return container.VolumeCreateCommand(b, name, driver)
	})
}

func (a *App) armVolumePrune(tb *terminalTab) {
	a.armResource(tb, resVolume, "prune", "", func(b container.Backend) (string, error) {
		return container.VolumePruneCommand(b)
	})
}

func (a *App) armConfigCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.cfgName)
	path := strings.TrimSpace(nv.cfgPath)
	a.armResource(tb, resConfig, "create", name, func(b container.Backend) (string, error) {
		return container.ConfigCreateCommand(b, name, path)
	})
}

func (a *App) armResourceRemove(tb *terminalTab, kind resourceKind, name string) {
	a.armResource(tb, kind, "rm", name, func(b container.Backend) (string, error) {
		switch kind {
		case resVolume:
			return container.VolumeRemoveCommand(b, name)
		case resConfig:
			return container.ConfigRemoveCommand(b, name)
		}
		return container.NetworkRemoveCommand(b, name)
	})
}

// --- view ─────────────────────────────────────────────────────────────────

// Column widths of the three resource tables. The name column takes what is
// left, so the header lines up with the rows at 1200 and at 900 wide.
const (
	ctResNameW    = 150
	ctResDriverW  = 100
	ctResSubnetW  = 140
	ctResCreatedW = 170
	ctResActionsW = 80
)

// resourceNoteCard is what a resource tab shows instead of its controls: the
// runtime cannot offer this resource here (no backend at all, or a swarm
// object on podman). A note with the next step, not an error.
func resourceNoteCard(c *ui.Context, t *ui.Theme, iconName, note, hint string) {
	ctCard(c, t, 1).Children(func() {
		ctEmptyState(c, t, iconName, note, hint)
	})
}

// resourceGuard answers, for the tab's own runtime, whether the controls can
// be offered. It draws the note itself when they cannot.
func resourceGuard(c *ui.Context, t *ui.Theme, cp *containerPane, kind resourceKind) bool {
	if cp.backend == "" {
		note := tr("这台主机上没有 docker / podman：无法管理网络")
		switch kind {
		case resVolume:
			note = tr("这台主机上没有 docker / podman：无法管理存储卷")
		case resConfig:
			note = tr("这台主机上没有 docker / podman：无法管理配置")
		}
		resourceNoteCard(c, t, "cube", note, tr("在目标主机上安装 docker / podman 后点右上『重新探测』"))
		return false
	}
	if kind == resConfig && !container.ConfigSupported(cp.backend) {
		resourceNoteCard(c, t, "cube",
			tr("podman 没有 config 命令：配置是 docker swarm 的资源，需要 docker 后端"), "")
		return false
	}
	return true
}

// resourceListGate draws everything a resource list card shows before its
// rows: a failed read in the danger colour, a read in flight, an output the
// parser refuses, and an empty list with the in-card empty state (the next
// step instead of a line of small print). It reports whether the caller
// should go on and draw rows; n is the row count the caller parsed.
func resourceListGate(c *ui.Context, t *ui.Theme, st *resList, n int, parseErr error, iconName, emptyText, emptyHint string) bool {
	if st.err != "" {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger)
		})
		return false
	}
	if st.busy {
		ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
		return false
	}
	if parseErr != nil {
		ui.Text(c, parseErr.Error()).FontSize(fontSmall).TextColor(t.Danger)
		return false
	}
	if n == 0 {
		ctEmptyState(c, t, iconName, emptyText, emptyHint)
		return false
	}
	return true
}

// resourceTableHead is the title line above a resource list: what the card
// shows and whether the read is still going.
func resourceTableHead(c *ui.Context, t *ui.Theme, title string, busy bool) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		ui.Spacer(c)
		if busy {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
}

// containerNetworkView renders the 网络 tab: the list, the create form and 删除
// per row.
func (a *App) containerNetworkView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	a.resourceAutoRead(tb, resNetwork)
	cp := &tb.containerPane
	nv := cp.netVolState()
	if !resourceGuard(c, t, cp, resNetwork) {
		return
	}
	if nv.net.note != "" {
		resourceNoteCard(c, t, "split", nv.net.note, "")
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("新建网络")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("名称")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:net:name"), &nv.netName).Placeholder("app-net").Grow(1)
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("驱动")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:net:driver"), &nv.netDriver).Placeholder("bridge").Width(ctResDriverW)
			ui.Text(c, tr("子网")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:net:subnet"), &nv.netSubnet).Placeholder("172.30.0.0/24").Width(ctResSubnetW)
			ui.Spacer(c)
			ctButton(c, t, "ct:res:net:create", tr("创建"), ctButtonPrimary, "", func() {
				a.armNetworkCreate(tb)
			})
		})
		ui.Text(c, tr("驱动留空按运行时默认（docker 是 bridge）；子网留空由运行时挑网段")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		resourceTableHead(c, t, tr("网络列表"), nv.net.busy)
		rows, perr := container.ParseNetworks(nv.net.out)
		if !resourceListGate(c, t, &nv.net, len(rows), perr, "split", tr("没有网络"),
			tr("点右上『刷新』重新读取；列表来自 docker network ls / podman network ls")) {
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("名称"), 0, true)
			ctColHeader(c, t, tr("驱动"), ctResDriverW, false)
			ctColHeader(c, t, tr("操作"), ctResActionsW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, n := range rows {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, n.Name).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(n.Name)
					ui.Text(c, n.Driver).Width(ctResDriverW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(n.Driver)
					ui.Row(c).Width(ctResActionsW).Gap(4).AlignItems(ui.Center).Children(func() {
						ctButton(c, t, "ct:res:net:rm:"+n.Name, tr("删除"), ctButtonRowDanger, tr("删除"), func() {
							a.armResourceRemove(tb, resNetwork, n.Name)
						})
					})
				})
				if i < len(rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}

// containerVolumeView renders the 存储卷 tab: the list (a volume name opens its
// inspect summary), the create form and the prune action.
func (a *App) containerVolumeView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	a.resourceAutoRead(tb, resVolume)
	cp := &tb.containerPane
	nv := cp.netVolState()
	if !resourceGuard(c, t, cp, resVolume) {
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("新建存储卷")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("名称")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:vol:name"), &nv.volName).Placeholder("app-data").Grow(1)
			ui.Text(c, tr("驱动")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:vol:driver"), &nv.volDriver).Placeholder("local").Width(ctResDriverW)
			ctButton(c, t, "ct:res:vol:create", tr("创建"), ctButtonPrimary, "", func() {
				a.armVolumeCreate(tb)
			})
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctButton(c, t, "ct:res:vol:prune", tr("清理未使用"), ctButtonRowDanger,
				tr("删除所有没有被容器使用的存储卷，确认条会先给出命令"), func() {
					a.armVolumePrune(tb)
				})
			ui.Text(c, tr("清理删除所有没有被容器使用的存储卷；数据卷不会自动备份")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
	grow := float32(1)
	if nv.volSel != "" {
		grow = 3
	}
	ctCard(c, t, grow).Gap(gapSmall).Children(func() {
		resourceTableHead(c, t, tr("存储卷列表"), nv.vol.busy)
		rows, perr := container.ParseVolumes(nv.vol.out)
		if !resourceListGate(c, t, &nv.vol, len(rows), perr, "folder", tr("没有存储卷"),
			tr("点右上『刷新』重新读取；列表来自 docker volume ls / podman volume ls")) {
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("名称"), 0, true)
			ctColHeader(c, t, tr("驱动"), ctResDriverW, false)
			ctColHeader(c, t, tr("操作"), ctResActionsW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, v := range rows {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					// The name is the inspect click target: a flat button, so
					// the row does not turn into a wall of boxes.
					ui.Row(c).Grow(1).AlignItems(ui.Center).Children(func() {
						el := ui.ButtonBase(c.Key("ct:res:vol:open:"+v.Name)).Label(v.Name).
							Tooltip(v.Name+tr(" · 点击查看 inspect 摘要")).FillWidth().
							Height(controlH-4).Padding(0, 4).Radius(radiusTab).Justify(ui.Start)
						el.Children(func() {
							ui.Text(c, v.Name).Font(mono).FontSize(fontSmall).TextColor(t.Text).SingleLine()
						})
						if el.Hovered() {
							el.Background(t.SurfaceHover)
						}
						if el.Clicked() {
							a.loadVolumeInspect(tb, v.Name)
						}
					})
					ui.Text(c, v.Driver).Width(ctResDriverW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(v.Driver)
					ui.Row(c).Width(ctResActionsW).Gap(4).AlignItems(ui.Center).Children(func() {
						ctButton(c, t, "ct:res:vol:rm:"+v.Name, tr("删除"), ctButtonRowDanger,
							tr("删除这个存储卷（正在被使用的会被运行时拒绝）"), func() {
								a.armResourceRemove(tb, resVolume, v.Name)
							})
					})
				})
				if i < len(rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
	if nv.volSel != "" {
		ctOutputCard(c, t, tr("卷详情 · ")+nv.volSel, volumeDetailText(nv.volDetail, nv.volDetailErr))
	}
}

// volumeDetailText is the summary card of one volume: the fields inspect
// answers with, or why there is no summary.
func volumeDetailText(d container.VolumeDetail, errText string) string {
	if errText != "" {
		return errText
	}
	var b strings.Builder
	for _, row := range []struct{ label, value string }{
		{tr("名称"), d.Name},
		{tr("驱动"), d.Driver},
		{tr("作用域"), d.Scope},
		{tr("挂载点"), d.Mountpoint},
		{tr("创建于"), d.CreatedAt},
	} {
		if strings.TrimSpace(row.value) == "" {
			continue
		}
		b.WriteString(row.label + ": " + row.value + "\n")
	}
	return b.String()
}

// containerConfigView renders the 配置 tab: docker's swarm configs. podman has
// no such resource and a host that never joined a swarm answers with a note.
func (a *App) containerConfigView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	a.resourceAutoRead(tb, resConfig)
	cp := &tb.containerPane
	nv := cp.netVolState()
	if !resourceGuard(c, t, cp, resConfig) {
		return
	}
	if nv.cfg.note != "" {
		resourceNoteCard(c, t, "lock", nv.cfg.note, "")
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("新建配置")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("名称")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:cfg:name"), &nv.cfgName).Placeholder("app-config").Width(ctResNameW)
			ui.Text(c, tr("主机上的文件")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:res:cfg:path"), &nv.cfgPath).Placeholder("/etc/nginx/nginx.conf").Grow(1)
			ctButton(c, t, "ct:res:cfg:create", tr("创建"), ctButtonPrimary, "", func() {
				a.armConfigCreate(tb)
			})
		})
		ui.Text(c, tr("内容是主机上这个文件的内容：本程序只传路径，不读文件；只在 swarm manager 上可用")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		resourceTableHead(c, t, tr("配置列表"), nv.cfg.busy)
		rows, perr := container.ParseConfigs(nv.cfg.out)
		if !resourceListGate(c, t, &nv.cfg, len(rows), perr, "lock", tr("没有配置"),
			tr("点右上『刷新』重新读取；列表来自 docker config ls（需要 swarm manager）")) {
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("名称"), 0, true)
			ctColHeader(c, t, tr("创建于"), ctResCreatedW, false)
			ctColHeader(c, t, tr("操作"), ctResActionsW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, cfg := range rows {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, cfg.Name).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(cfg.Name)
					ui.Text(c, cfg.CreatedAt).Width(ctResCreatedW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(cfg.CreatedAt)
					ui.Row(c).Width(ctResActionsW).Gap(4).AlignItems(ui.Center).Children(func() {
						ctButton(c, t, "ct:res:cfg:rm:"+cfg.Name, tr("删除"), ctButtonRowDanger, tr("删除"), func() {
							a.armResourceRemove(tb, resConfig, cfg.Name)
						})
					})
				})
				if i < len(rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}
