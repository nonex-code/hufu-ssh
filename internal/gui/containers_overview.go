package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The 概览 tab is the pane's one page that looks at both runtimes at once: the
// daemon on the left (docker info, docker system df) and the cluster on the
// right (kubectl cluster-info, get nodes, get pods -A). Nothing here changes
// anything — every read goes through hooks.run — and the two halves keep their
// own busy state, error and timestamp, so a host without kubectl still shows the
// docker card and a daemon that refuses to answer still shows the cluster.
//
// The tab is also reachable before the pane's probe has answered (it is
// dispatched before cp.note is looked at) and after a probe that failed, so each
// half asks that one question itself when it has no answer yet, instead of
// printing "no docker" for a host it never asked about.

// overviewState is the two halves' state: what was read, when, and why not.
// Reached through containerPane.overviewState().
type overviewState struct {
	dockerBusy  bool
	dockerNote  string
	dockerErr   string
	dockerInfo  container.DockerInfo
	dockerDF    []container.DiskUsage
	dockerDFErr string
	dockerAt    time.Time
	// dockerBackend is which runtime answered the daemon half (docker or
	// podman): the card's title and badge name it instead of claiming docker.
	dockerBackend container.Backend

	k8sBusy  bool
	k8sNote  string
	k8sErr   string
	cluster  container.ClusterInfo
	nodes    container.NodeSummary
	nodesErr string
	pods     container.PodSummary
	podsErr  string
	k8sAt    time.Time

	// gen drops a late answer the way the pane's own gen does: a second read
	// bumps its half's counter and the first answer is then ignored.
	dockerGen int32
	k8sGen    int32
}

// refreshOverview re-reads both halves. Each half runs its own reads, so one
// card fills in while the other is still loading.
func (a *App) refreshOverview(tb *terminalTab) {
	a.refreshOverviewDocker(tb)
	a.refreshOverviewK8s(tb)
}

// overviewDockerFetch is the daemon half of one read, gathered off the main
// thread and applied on it.
type overviewDockerFetch struct {
	gen     int32
	backend container.Backend
	note    string
	err     string
	info    container.DockerInfo
	df      []container.DiskUsage
	dfErr   string
}

// refreshOverviewDocker reads `docker info` (or `podman info`) and the disk
// usage table. Read-only.
func (a *App) refreshOverviewDocker(tb *terminalTab) {
	cp := &tb.containerPane
	ov := cp.overviewState()
	if ov.dockerBusy {
		return
	}
	ov.dockerBusy = true
	ov.dockerErr = ""
	ov.dockerGen++
	gen := ov.dockerGen
	host := tb.host
	backend := cp.backend
	hooks := a.containerHooks(tb)
	a.invalidate()

	work := func() overviewDockerFetch {
		res := collectOverviewDocker(context.Background(), host, hooks, backend)
		res.gen = gen
		return res
	}
	apply := func(res overviewDockerFetch) {
		if ov.dockerGen != res.gen {
			return
		}
		ov.dockerBusy = false
		ov.dockerNote = res.note
		ov.dockerErr = res.err
		ov.dockerInfo = res.info
		ov.dockerDF = res.df
		ov.dockerDFErr = res.dfErr
		ov.dockerBackend = res.backend
		ov.dockerAt = time.Now()
		cp.lastRefresh = time.Now()
		a.invalidate()
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		res := work()
		a.onMain(func() { apply(res) })
	}()
}

// collectOverviewDocker is the remote half of the daemon card. The info read is
// the card's backbone: if it fails, its reason is the card. The disk usage table
// is a second read whose failure only drops that table, so a runtime whose
// `system df` needs a newer version still shows its facts.
func collectOverviewDocker(ctx context.Context, host string, h containerHooks, backend container.Backend) overviewDockerFetch {
	res := overviewDockerFetch{backend: backend}
	if backend == "" {
		probe, err := h.probe(ctx, host)
		if err != nil {
			res.err = err.Error()
			return res
		}
		b, ok := probe.Pick()
		if !ok {
			res.note = containerNoBackendText(probe)
			return res
		}
		res.backend, backend = b, b
	}
	cmd, err := container.InfoCommand(backend)
	if err != nil {
		res.err = err.Error()
		return res
	}
	out, err := h.run(ctx, host, cmd, false, containerExecMaxBytes)
	if err != nil {
		res.err = err.Error()
		return res
	}
	info, err := container.ParseInfo(backend, out)
	if err != nil {
		res.err = err.Error()
		return res
	}
	res.info = info

	dfCmd, err := container.SystemDFCommand(backend)
	if err != nil {
		res.dfErr = err.Error()
		return res
	}
	dfOut, err := h.run(ctx, host, dfCmd, false, containerExecMaxBytes)
	if err != nil {
		res.dfErr = err.Error()
		return res
	}
	res.df = container.ParseDiskUsage(dfOut)
	return res
}

// overviewK8sFetch is the cluster half of one read.
type overviewK8sFetch struct {
	gen      int32
	note     string
	err      string
	cluster  container.ClusterInfo
	nodes    container.NodeSummary
	nodesErr string
	pods     container.PodSummary
	podsErr  string
}

// refreshOverviewK8s reads the cluster card. Read-only.
func (a *App) refreshOverviewK8s(tb *terminalTab) {
	cp := &tb.containerPane
	ov := cp.overviewState()
	if ov.k8sBusy {
		return
	}
	ov.k8sBusy = true
	ov.k8sErr = ""
	ov.k8sGen++
	gen := ov.k8sGen
	host := tb.host
	// What the pane's probe already answered is read here, on the main
	// thread, and passed by value: the background read never touches the
	// pane.
	probed, kubectl := cp.probed, k8sAvailable(cp)
	hooks := a.containerHooks(tb)
	a.invalidate()

	work := func() overviewK8sFetch {
		res := collectOverviewK8s(context.Background(), host, hooks, probed, kubectl)
		res.gen = gen
		return res
	}
	apply := func(res overviewK8sFetch) {
		if ov.k8sGen != res.gen {
			return
		}
		ov.k8sBusy = false
		ov.k8sNote = res.note
		ov.k8sErr = res.err
		ov.cluster = res.cluster
		ov.nodes = res.nodes
		ov.nodesErr = res.nodesErr
		ov.pods = res.pods
		ov.podsErr = res.podsErr
		ov.k8sAt = time.Now()
		cp.lastRefresh = time.Now()
		a.invalidate()
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		res := work()
		a.onMain(func() { apply(res) })
	}()
}

// collectOverviewK8s is the remote half of the cluster card: reachability first,
// then the nodes and the pods. A host the probe found without kubectl gets the
// reason and runs nothing; before that probe answered, the overview asks the one
// question it needs itself. When cluster-info fails, its error is the card: the
// two listings would only repeat it.
func collectOverviewK8s(ctx context.Context, host string, h containerHooks, probed, kubectl bool) overviewK8sFetch {
	res := overviewK8sFetch{}
	if !kubectl {
		if probed {
			res.note = tr("没有发现 kubectl：无法读取集群（安装后点『重新探测』）")
			return res
		}
		probe, err := h.probe(ctx, host)
		if err != nil {
			res.err = err.Error()
			return res
		}
		if !probe.Available[container.BackendKubectl] {
			res.note = tr("没有发现 kubectl：无法读取集群（安装后点『重新探测』）")
			return res
		}
	}
	out, err := h.run(ctx, host, container.ClusterInfoCommand, false, containerExecMaxBytes)
	if err != nil {
		res.err = err.Error()
		return res
	}
	res.cluster = container.ParseClusterInfo(out)

	if out, err := h.run(ctx, host, container.NodesCommand, false, containerExecMaxBytes); err != nil {
		res.nodesErr = err.Error()
	} else {
		res.nodes = container.ParseNodes(out)
	}
	if out, err := h.run(ctx, host, container.PodsAllCommand, false, containerExecMaxBytes); err != nil {
		res.podsErr = err.Error()
	} else {
		res.pods = container.ParsePods(out)
	}
	return res
}

// --- view ─────────────────────────────────────────────────────────────────

// Widths of the two cards' columns: the label column of a fact line, wide
// enough for the longest label of either card in either language ("Operating
// system", "CrashLoopBackOff"), and the number columns of the disk usage table.
const (
	ovLabelW = 104
	ovTypeW  = 88
	ovNumW   = 40
	ovSizeW  = 64
)

// containerOverviewView renders the 概览 tab as two cards side by side.
func (a *App) containerOverviewView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
		a.overviewDockerCard(c, t, tb)
		a.overviewK8sCard(c, t, tb)
	})
}

// ovCard builds one half of the page: ctCard's surface as a column that takes
// half the row instead of the whole width (ctCard fills the width, which inside
// a row would ask for all of it).
func ovCard(c *ui.Context, t *ui.Theme) ui.Element {
	return ui.Column(c).Grow(1).FillHeight().Padding(paddingCard).Radius(radiusCard).
		Background(t.Surface).Border(1, t.Border).Gap(gapSmall)
}

// overviewEngineTitle names the daemon card after the runtime that answered it.
// The same card reads `docker info` and `podman info`, so a fixed "Docker" would
// be wrong on a podman host.
func overviewEngineTitle(ov *overviewState) string {
	title := tr("容器引擎概览")
	if ov.dockerBackend != "" {
		return title + " · " + string(ov.dockerBackend)
	}
	return title
}

// overviewCardTitle is the head of a card: its icon and name, the loading and
// last-read state, and the button that re-reads this half alone.
func overviewCardTitle(c *ui.Context, t *ui.Theme, iconName, title string, busy bool, at time.Time, key, button string, on func()) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon(iconName)).Size(iconSize, iconSize).TextColor(t.Accent)
		ui.Text(c, title).FontSize(fontCard).Bold().SingleLine()
		ui.Spacer(c)
		if busy {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if !at.IsZero() {
			ui.Text(c, fmt.Sprintf(tr("更新于 %s"), at.Format("15:04:05"))).
				FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ctButton(c, t, key, button, ctButtonPlain, button, on)
	})
}

// overviewError is the in-card reason line: a failed read says why inside the
// card it belongs to, so the other half stays readable.
func overviewError(c *ui.Context, t *ui.Theme, err string) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
		ui.Text(c, err).FontSize(fontSmall).TextColor(t.Danger)
	})
}

// ovFactRow is one label/value line of a card.
type ovFactRow struct {
	label string
	value string
}

// ovKept drops the rows whose value is empty: a field the output did not carry
// costs no row, which is what keeps an unfamiliar runtime from drawing a column
// of blanks.
func ovKept(rows []ovFactRow) []ovFactRow {
	kept := make([]ovFactRow, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.value) != "" {
			kept = append(kept, row)
		}
	}
	return kept
}

// ovFacts draws the rows a card has, in the order it lists them: the label in
// one column of ovLabelW so the values line up, the value in the mono face with
// the whole text in its tooltip for a value the card had to cut.
func ovFacts(c *ui.Context, t *ui.Theme, rows []ovFactRow) {
	for _, row := range rows {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, row.label).Width(ovLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, row.value).Grow(1).Font(mono).FontSize(fontSmall).TextColor(t.Text).SingleLine().
				Tooltip(row.value)
		})
	}
}

// overviewDockerCard is the daemon half: what `docker info` said, then what
// `docker system df` says is on the disk.
func (a *App) overviewDockerCard(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ov := cp.overviewState()
	ovCard(c, t).Children(func() {
		overviewCardTitle(c, t, "cube", overviewEngineTitle(ov), ov.dockerBusy, ov.dockerAt,
			"ct:ov:docker", tr("重读引擎"), func() { a.refreshOverviewDocker(tb) })
		switch {
		case ov.dockerNote != "":
			ctEmptyState(c, t, "cube", ov.dockerNote, tr("在目标主机上安装后点『重新探测』"))
			return
		case ov.dockerErr != "":
			overviewError(c, t, ov.dockerErr)
			return
		}
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			if ov.dockerInfo.Empty() && len(ov.dockerDF) == 0 {
				ui.Text(c, tr("这一版 docker / podman 的输出没有解析到字段")).
					FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			ovFacts(c, t, overviewDockerRows(ov))
			if ov.dockerDFErr != "" {
				ui.Text(c, fmt.Sprintf(tr("磁盘占用没有读到：%s"), ov.dockerDFErr)).
					FontSize(fontMicro).TextColor(t.TextMuted)
			}
			if len(ov.dockerDF) > 0 {
				ui.Divider(c)
				ui.Text(c, tr("磁盘占用")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ctColHeader(c, t, tr("类型"), ovTypeW, false)
					ctColHeader(c, t, tr("总数"), ovNumW, false)
					ctColHeader(c, t, tr("活动"), ovNumW, false)
					ctColHeader(c, t, tr("大小"), ovSizeW, false)
					ctColHeader(c, t, tr("可回收"), 0, true)
				})
				for _, row := range ov.dockerDF {
					overviewDFRow(c, t, row)
				}
			}
		})
	})
}

// overviewDockerRows is the daemon card's fact list in reading order, with only
// the rows the output carried: a field a version does not print costs no row.
func overviewDockerRows(ov *overviewState) []ovFactRow {
	info := ov.dockerInfo
	rows := []ovFactRow{
		{tr("服务端版本"), info.ServerVersion},
		{tr("存储驱动"), info.StorageDriver},
		{tr("容器"), info.Containers},
		{tr("容器状态"), overviewContainerStates(info)},
		{tr("镜像"), info.Images},
		{"CPU", info.CPUs},
		{tr("总内存"), info.MemTotal},
		{tr("操作系统"), info.OS},
		{"Cgroup", info.Cgroup},
	}
	return ovKept(rows)
}

// overviewContainerStates says how the containers are spread over running,
// paused and stopped in one line, leaving out the part the output did not carry.
// The labels are "运行中 / 已暂停 / 已停止" rather than docker's own words, which
// the rest of the window already translates as verbs (启动 / 停止).
func overviewContainerStates(info container.DockerInfo) string {
	var parts []string
	for _, p := range []ovFactRow{
		{tr("运行中"), info.Running},
		{tr("已暂停"), info.Paused},
		{tr("已停止"), info.Stopped},
	} {
		if p.value != "" {
			parts = append(parts, p.label+" "+p.value)
		}
	}
	return strings.Join(parts, " · ")
}

// overviewDFRow is one line of the disk usage table: the kind in the window's
// language and the four numbers the runtime printed.
func overviewDFRow(c *ui.Context, t *ui.Theme, row container.DiskUsage) {
	reclaim := row.Reclaimable
	if row.Percent != "" {
		reclaim += " (" + row.Percent + ")"
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, overviewDFTypeLabel(row.Type)).Width(ovTypeW).FontSize(fontSmall).SingleLine()
		ui.Text(c, row.Total).Width(ovNumW).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, row.Active).Width(ovNumW).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, row.Size).Width(ovSizeW).Font(mono).FontSize(fontMicro).TextColor(t.Text).SingleLine()
		ui.Text(c, reclaim).Grow(1).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
}

// overviewDFTypeLabel names a `system df` row in the window's language. A kind a
// newer runtime adds keeps the word the runtime printed.
func overviewDFTypeLabel(kind string) string {
	switch kind {
	case "Images":
		return tr("镜像")
	case "Containers":
		return tr("容器")
	case "Local Volumes":
		return tr("本地存储卷")
	case "Build Cache":
		return tr("构建缓存")
	}
	return kind
}

// overviewK8sCard is the cluster half: whether a control plane answered, what
// the nodes are, and what the pods are doing.
func (a *App) overviewK8sCard(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ov := cp.overviewState()
	ovCard(c, t).Children(func() {
		overviewCardTitle(c, t, "server", tr("集群概览"), ov.k8sBusy, ov.k8sAt,
			"ct:ov:k8s", tr("重读集群"), func() { a.refreshOverviewK8s(tb) })
		switch {
		case ov.k8sNote != "":
			ctEmptyState(c, t, "server", ov.k8sNote, tr("在目标主机上装好 kubectl 后点右上『重新探测』"))
			return
		case ov.k8sErr != "":
			overviewError(c, t, ov.k8sErr)
			return
		}
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("集群")).Width(ovLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				if ov.cluster.Reachable {
					ctBadge(c, t, tr("可达"), t.Success, 0)
				} else {
					ui.Text(c, tr("cluster-info 没有报出控制平面")).
						FontSize(fontSmall).TextColor(t.TextMuted)
					return
				}
				if ov.cluster.ControlPlane != "" {
					ui.Text(c, ov.cluster.ControlPlane).Grow(1).Font(mono).FontSize(fontSmall).
						TextColor(t.Text).SingleLine().Tooltip(ov.cluster.ControlPlane)
				}
			})
			ovFacts(c, t, overviewK8sRows(ov))
			if ov.nodesErr != "" {
				overviewError(c, t, ov.nodesErr)
			}
			if ov.podsErr != "" {
				overviewError(c, t, ov.podsErr)
			}
		})
	})
}

// overviewK8sRows is the cluster card's fact list: the node and pod counts the
// two listings gave. The readiness part of the node line is there only when the
// listing had a STATUS column to read it from, and every count is printed even
// at zero — a running cluster with no CrashLoopBackOff is worth saying out loud.
func overviewK8sRows(ov *overviewState) []ovFactRow {
	var rows []ovFactRow
	if n := ov.nodes; n.Total > 0 {
		count := fmt.Sprintf(tr("%d 个节点"), n.Total)
		if n.Ready+n.NotReady == n.Total {
			count += fmt.Sprintf(" · Ready %d / NotReady %d", n.Ready, n.NotReady)
		}
		rows = append(rows,
			ovFactRow{tr("节点"), count},
			ovFactRow{tr("节点版本"), strings.Join(n.Versions, ", ")},
		)
	}
	if p := ov.pods; p.Total > 0 {
		rows = append(rows,
			ovFactRow{tr("Pod"), fmt.Sprintf(tr("%d 个 Pod"), p.Total) + " · " +
				fmt.Sprintf(tr("命名空间 %d 个"), p.Namespaces)},
			ovFactRow{tr("Pod 状态"), fmt.Sprintf("Running %d · Pending %d · Failed %d",
				p.Running, p.Pending, p.Failed)},
			ovFactRow{"CrashLoopBackOff", fmt.Sprintf(tr("%d 个"), p.CrashLoop)},
			ovFactRow{tr("其它状态"), fmt.Sprintf(tr("%d 个"), p.Other)},
		)
	}
	return ovKept(rows)
}
