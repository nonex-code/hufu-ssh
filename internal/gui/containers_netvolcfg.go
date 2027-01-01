package gui

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The 网络 / 存储卷 / 配置 tabs: for each resource kind a list, a create form and
// a panel per row — a row is a list entry only, and clicking it opens what acts
// on that entry (and, for a volume, its inspect summary on 详情) right under the
// row, one row at a time (存储卷 also gets 清理未使用 in its form).
// Every read goes over hooks.run; every changing action is plan-first — it
// only arms the shared confirmation strip (armPendingWriteFor with its own
// build func) and is sent, with RequireApproval, when the human presses 确认.
//
// The three tabs are dispatched before containers.go looks at cp.note, so they
// are rendered on a host without docker/podman too: each of them answers with
// a note instead of an error (see resourceGuard). Reads are scheduled by
// containers.go: on 刷新, on opening the tab, when the probe answers with a
// backend, and after a write of kind "resource" settles (runPendingWrite).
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
	out  string
	note string
	err  string
	busy bool
}

// netVolState is the state shared by the 网络, 存储卷 and 配置 tabs: one list per
// resource kind, the three create forms and the volume inspect summary.
// Reached through containerPane.netVolState().
type netVolState struct {
	net, vol, cfg resList

	netName, netDriver, netSubnet string
	volName, volDriver            string
	cfgName, cfgPath              string

	// volSel is the volume whose inspect summary is open; volDetail is that
	// summary (or volDetailErr why there is none). Only the open row's panel
	// asks for it, and closing the row closes it.
	volSel       string
	volDetail    container.VolumeDetail
	volDetailErr string

	// The one row open in each table (the row's name; "" for none). A row is a
	// list entry only: its buttons live in the panel it opens under itself,
	// and opening another row closes the one open before it.
	netOpen, volOpen, cfgOpen string

	// The error line of each create form (a form that refuses its input says
	// why in its own card, not in the page's error line: cp.err is for a
	// whole-page read that failed). rowErr is the refusal of the 删除 button of
	// the open row rowErrFor names ("network/app-net"); switching rows or tabs
	// or refreshing drops it.
	netErr, volErr, cfgErr string
	rowErr                 string
	rowErrFor              string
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
	nv := cp.netVolState()
	st := nv.list(kind)
	if st.busy {
		return
	}
	// A fresh read starts from clean forms: the lines of a refusal are about
	// the values that were typed before it.
	nv.netErr, nv.volErr, nv.cfgErr = "", "", ""
	nv.rowErr, nv.rowErrFor = "", ""
	st.err = ""
	st.note = ""
	// Nothing to read with: the view says so. The tab is read again when the
	// probe answers with a backend (refreshContainers), on 刷新 and when the
	// tab is opened, so nothing has to be remembered here.
	if cp.backend == "" {
		st.out = ""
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
		cp.lastRefresh = time.Now()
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
		// Another volume was picked while this read was in flight: its answer
		// belongs to a card that is no longer open, so it is dropped instead
		// of being shown under the name of the volume the user chose now.
		if nv.volSel != name {
			return
		}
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

// The arm funcs below put the arm of one changing resource action in one
// place: the build func is the pure command builder of internal/container, so
// a name or a path that cannot be acted on never arms the strip — the form
// that asked says why, in its own error line (armPendingWriteFor), instead of
// the page's. The form values are read once, here, so what the strip shows is
// what the click found: editing a field afterwards cannot quietly change an
// armed command. The list re-reads itself after the write because
// runPendingWrite refreshes the resource tabs for kind "resource".
func (a *App) armNetworkCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.netName)
	driver := strings.TrimSpace(nv.netDriver)
	subnet := strings.TrimSpace(nv.netSubnet)
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "resource", action: "create", name: name,
		build: func(b container.Backend) (string, error) {
			return container.NetworkCreateCommand(b, name, driver, subnet)
		}}, &nv.netErr)
}

func (a *App) armVolumeCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.volName)
	driver := strings.TrimSpace(nv.volDriver)
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "resource", action: "create", name: name,
		build: func(b container.Backend) (string, error) {
			return container.VolumeCreateCommand(b, name, driver)
		}}, &nv.volErr)
}

func (a *App) armVolumePrune(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "resource", action: "prune",
		build: func(b container.Backend) (string, error) {
			return container.VolumePruneCommand(b)
		}}, &nv.volErr)
}

func (a *App) armConfigCreate(tb *terminalTab) {
	nv := tb.containerPane.netVolState()
	name := strings.TrimSpace(nv.cfgName)
	path := strings.TrimSpace(nv.cfgPath)
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "resource", action: "create", name: name,
		build: func(b container.Backend) (string, error) {
			return container.ConfigCreateCommand(b, name, path)
		}}, &nv.cfgErr)
}

// resourceRowKey names one open row of the resource tables for its error line,
// so a refusal follows the row that asked and not the row opened after it.
func resourceRowKey(kind resourceKind, name string) string {
	prefix := "network"
	switch kind {
	case resVolume:
		prefix = "volume"
	case resConfig:
		prefix = "config"
	}
	return prefix + "/" + name
}

func (a *App) armResourceRemove(tb *terminalTab, kind resourceKind, name string) {
	nv := tb.containerPane.netVolState()
	nv.rowErrFor = resourceRowKey(kind, name)
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "resource", action: "rm", name: name,
		build: func(b container.Backend) (string, error) {
			switch kind {
			case resVolume:
				return container.VolumeRemoveCommand(b, name)
			case resConfig:
				return container.ConfigRemoveCommand(b, name)
			}
			return container.NetworkRemoveCommand(b, name)
		}}, &nv.rowErr)
}

// --- view ─────────────────────────────────────────────────────────────────

// Column widths of the three resource tables. The name column takes what is
// left, so the header lines up with the rows at 1200 and at 900 wide.
const (
	ctResNameW    = 150
	ctResDriverW  = 100
	ctResSubnetW  = 140
	ctResCreatedW = 170
)

// The measures of the tables' open-row panels, shared by the resource tables
// here and the image tables (containers_images.go).
const (
	// panelsChevronW is the width of the chevron column at the end of a row
	// (the header keeps an empty cell of the same width so the columns line up).
	panelsChevronW float32 = 22
	// panelsIndent is how far the panel under a row is indented from its bar.
	panelsIndent float32 = 14
	// panelsBarW is the accent bar on the left of an open row's panel: it ties
	// the block to the row above it.
	panelsBarW float32 = 2
	// panelsDetailMaxH bounds the on-demand block (a volume's inspect summary)
	// so a long answer scrolls inside its own box instead of pushing the table
	// out of the window.
	panelsDetailMaxH float32 = 200
)

// panelsChevron is the fold marker at the end of a row: ▸ while its panel is
// closed, ▾ (in the accent colour) while it is open.
func panelsChevron(c *ui.Context, t *ui.Theme, open bool) {
	glyph, color := "▸", t.TextMuted
	if open {
		glyph, color = "▾", t.Accent
	}
	ui.Text(c, glyph).Width(panelsChevronW).FontSize(fontSmall).TextColor(color).SingleLine()
}

// panelsRow is one list row: a list entry only — the whole row is the click
// target and the buttons live in the panel under it — highlighted while it is
// hovered or open, with the chevron at its end. cells draws the columns before
// the chevron; clicked reports the click so the caller toggles the open row.
func panelsRow(c *ui.Context, t *ui.Theme, key string, open bool, cells func()) (clicked bool) {
	row := ui.Row(c.Key(key)).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(4, 0)
	row.Children(func() {
		cells()
		panelsChevron(c, t, open)
	})
	if open || row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	return row.Clicked()
}

// panelsExpand is the block an open row draws right under itself: a ground of
// its own — the window's background, one step off the card the table sits on —
// with a hairline above and below, so where a row ends and its panel begins is
// plain at a glance. The 2 DIP accent bar on the left ties the block to the row
// above it and the content is indented beside it. Only the open row has one, so
// the panel sits under its own row and above the next.
func panelsExpand(c *ui.Context, t *ui.Theme, content func()) {
	ui.Column(c).FillWidth().Background(t.Background).
		BorderWidth(1, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(panelsBarW).Shrink(0).Background(t.Accent)
			ui.Column(c).Grow(1).Gap(gapSmall).Padding(2, 0, 8, panelsIndent).Children(content)
		})
	})
}

// panelsActions is the row of buttons in an open row's panel: it wraps, so the
// buttons never run past a narrow window.
func panelsActions(c *ui.Context, fn func()) {
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(fn)
}

// panelsFold is one foldable block in the tables' language: a trigger row —
// the same row panelsRow draws, with the 22-DIP ▸/▾ marker at its end — and,
// while it is open, the block under it (panelsExpand: its own ground, a
// hairline above and below, the 2-DIP accent bar, the 14-DIP indent).
//
// It is what the places that used the themed collapsible widget draw now, so a
// fold looks the same wherever it is: the AI panel's thought, tool and event
// groups, the connection failure's raw error and the connection form's
// optional sections. A click on the row toggles *open, as a collapsible's
// trigger did; the label is the row's own text, so a test that finds or clicks
// the label lands on the row.
func panelsFold(c *ui.Context, t *ui.Theme, key, label string, open *bool, content func()) {
	clicked := panelsRow(c, t, key, *open, func() {
		ui.Text(c, label).FontSize(fontSmall).TextColor(t.Text).SingleLine().Grow(1)
	})
	if clicked {
		*open = !*open
	}
	if *open {
		panelsExpand(c, t, content)
	}
}

// panelsDetail is the read-only block an open row shows on demand (a volume's
// inspect summary): a title and the text in a bounded scroll.
func panelsDetail(c *ui.Context, t *ui.Theme, title, text string) {
	ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
		ui.Scroll(c).MaxHeight(panelsDetailMaxH).Children(func() {
			for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
			}
		})
	})
}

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
//
// A read in flight is said once, in the card's head (resourceTableHead), the
// way 容器列表 and Compose 项目 say it: the body stays empty until the rows
// arrive instead of printing the same line twice in one card.
func resourceListGate(c *ui.Context, t *ui.Theme, st *resList, n int, parseErr error, iconName, emptyText, emptyHint string) bool {
	if st.err != "" {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger)
		})
		return false
	}
	if st.busy {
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
		if nv.netErr != "" {
			// The reason the last 创建 was refused: in this form, under it.
			ui.Text(c, nv.netErr).FontSize(fontSmall).TextColor(t.Danger)
		}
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
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, n := range rows {
				open := nv.netOpen == n.Name
				clicked := panelsRow(c, t, "ct:res:net:row:"+n.Name, open, func() {
					ui.Text(c, n.Name).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(n.Name)
					ui.Text(c, n.Driver).Width(ctResDriverW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(n.Driver)
				})
				if clicked {
					// One row open at a time: opening this one closes the one
					// before it, and the refusal of a 删除 belongs to the row
					// that asked for it.
					nv.netOpen = ""
					if !open {
						nv.netOpen = n.Name
					}
					nv.rowErr, nv.rowErrFor = "", ""
					open = !open
					a.invalidate()
				}
				if open {
					panelsExpand(c, t, func() {
						panelsActions(c, func() {
							ctButton(c, t, "ct:res:net:rm:"+n.Name, tr("删除"), ctButtonRowDanger, tr("删除"), func() {
								a.armResourceRemove(tb, resNetwork, n.Name)
							})
						})
						if nv.rowErr != "" && nv.rowErrFor == resourceRowKey(resNetwork, n.Name) {
							ui.Text(c, nv.rowErr).FontSize(fontSmall).TextColor(t.Danger)
						}
					})
				}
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
		if nv.volErr != "" {
			// The reason 创建 or 清理未使用 was refused: in this form, under it.
			ui.Text(c, nv.volErr).FontSize(fontSmall).TextColor(t.Danger)
		}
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
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, v := range rows {
				open := nv.volOpen == v.Name
				clicked := panelsRow(c, t, "ct:res:vol:row:"+v.Name, open, func() {
					ui.Text(c, v.Name).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().
						Tooltip(v.Name + tr(" · 点击展开操作和详情"))
					ui.Text(c, v.Driver).Width(ctResDriverW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(v.Driver)
				})
				if clicked {
					// One row open at a time, and the inspect summary belongs to
					// the row that was open: it goes with it. The refusal of a
					// 删除 belongs to the row that asked for it.
					nv.volOpen = ""
					if !open {
						nv.volOpen = v.Name
					}
					nv.volSel = ""
					nv.volDetail = container.VolumeDetail{}
					nv.volDetailErr = ""
					nv.rowErr, nv.rowErrFor = "", ""
					open = !open
					a.invalidate()
				}
				if open {
					detailOpen := nv.volSel == v.Name
					panelsExpand(c, t, func() {
						panelsActions(c, func() {
							// 查看详情 and not 详情: the window's toolbar has a
							// 详情 button of its own (the monitor mode), and two
							// of the same name in one window is ambiguous to
							// screen readers and to tests.
							ctButton(c, t, "ct:res:vol:detail:"+v.Name, tr("查看详情"), ctButtonRow,
								tr("查看这个存储卷的 inspect 摘要"), func() {
									if detailOpen {
										// A second press closes the summary, keeping the panel.
										nv.volSel = ""
										nv.volDetail = container.VolumeDetail{}
										nv.volDetailErr = ""
										a.invalidate()
										return
									}
									a.loadVolumeInspect(tb, v.Name)
								})
							ctButton(c, t, "ct:res:vol:rm:"+v.Name, tr("删除"), ctButtonRowDanger,
								tr("删除这个存储卷（正在被使用的会被运行时拒绝）"), func() {
									a.armResourceRemove(tb, resVolume, v.Name)
								})
						})
						if nv.rowErr != "" && nv.rowErrFor == resourceRowKey(resVolume, v.Name) {
							ui.Text(c, nv.rowErr).FontSize(fontSmall).TextColor(t.Danger)
						}
						if detailOpen {
							panelsDetail(c, t, tr("卷详情 · ")+v.Name,
								volumeDetailText(nv.volDetail, nv.volDetailErr))
						}
					})
				}
				if i < len(rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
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
		if nv.cfgErr != "" {
			// The reason the last 创建 was refused: in this form, under it.
			ui.Text(c, nv.cfgErr).FontSize(fontSmall).TextColor(t.Danger)
		}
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
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, cfg := range rows {
				open := nv.cfgOpen == cfg.Name
				clicked := panelsRow(c, t, "ct:res:cfg:row:"+cfg.Name, open, func() {
					ui.Text(c, cfg.Name).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(cfg.Name)
					ui.Text(c, cfg.CreatedAt).Width(ctResCreatedW).Font(mono).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine().Tooltip(cfg.CreatedAt)
				})
				if clicked {
					nv.cfgOpen = ""
					if !open {
						nv.cfgOpen = cfg.Name
					}
					nv.rowErr, nv.rowErrFor = "", ""
					open = !open
					a.invalidate()
				}
				if open {
					panelsExpand(c, t, func() {
						panelsActions(c, func() {
							ctButton(c, t, "ct:res:cfg:rm:"+cfg.Name, tr("删除"), ctButtonRowDanger, tr("删除"), func() {
								a.armResourceRemove(tb, resConfig, cfg.Name)
							})
						})
						if nv.rowErr != "" && nv.rowErrFor == resourceRowKey(resConfig, cfg.Name) {
							ui.Text(c, nv.rowErr).FontSize(fontSmall).TextColor(t.Danger)
						}
					})
				}
				if i < len(rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}
