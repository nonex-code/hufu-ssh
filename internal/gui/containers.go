package gui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// containerTab is the pane's sub view: the container list, the image list,
// the docker-compose projects or the cluster (k8s). A byte because the pane is
// embedded in terminalTab (perf_test.go).
type containerTab uint8

const (
	containerTabList containerTab = iota
	containerTabImages
	containerTabCompose
	containerTabK8s
)

// containerPane is the 容器 pane of one session tab (issue #12). M1 listed
// containers, the last N log lines of one container and the local images; M2
// adds the four changing actions per row (start/stop/restart/rm), the compose
// tab and the k8s tab, each write confirmed in the pane and then sent with
// RequireApproval, so the daemon's approval window and the audit trail stay the
// single path. There is no remote handle to close (every call is a single
// OpExec), so closing the tab is all the cleanup there is.
type containerPane struct {
	open bool
	busy bool

	// tab is the sub view (list, images, compose, k8s).
	tab containerTab

	// probed is set once a probe answered for this tab, so re-entering the
	// pane does not probe again; the 重新探测 button clears it.
	probed      bool
	backend     container.Backend
	backendList []container.Backend
	note        string
	containers  []container.Container
	images      []container.Image
	logs        string
	logsName    string
	logsBusy    bool
	filter      string
	err         string
	lastRefresh time.Time

	// extra holds the M2 state behind one pointer (the pending write
	// confirmation and the compose / k8s tabs), so containerPane itself stays
	// small enough for terminalTab (perf_test.go).
	extra *containerExtra

	// hooks are the seams a headless test replaces: nil means the real
	// daemon over OpExec. Production never sets them. It is one pointer so
	// terminalTab stays inside its size budget (perf_test.go).
	hooks *containerHooks

	// gen drops a late refresh answer (a reprobe or a second refresh bumps
	// it), logsGen the same for a log read. int32 keeps the struct small.
	gen     int32
	logsGen int32
}

// containerExtra is the pane's M2 state: the pending write confirmation and
// the compose / k8s tab data. Allocated on first use so a tab that only ever
// lists containers pays nothing.
type containerExtra struct {
	pending *guiPendingWrite

	// compose tab
	composeOut       string
	composeNote      string
	composeDir       string
	composeDetail    string
	composeDetailFor string
	composeBusy      bool

	// k8s tab
	k8sOut        string
	k8sNote       string
	k8sErr        string
	k8sBusy       bool
	k8sResource   string
	k8sNamespace  string
	k8sKubeconfig string
	k8sName       string
	k8sReplicas   string
	k8sDetail     string
	k8sDetailFor  string
}

// guiPendingWrite is one changing action waiting for the human to confirm it
// in the pane. kind says which front end builds the command: container
// (start/stop/restart/rm), compose (up/down/restart) or k8s (scale,
// rollout_restart, delete). The write itself then carries RequireApproval, so
// the daemon's approval window asks once more before anything runs (plan-12
// §4.7).
type guiPendingWrite struct {
	kind     string // container | compose | k8s
	action   string
	name     string // container name, compose project or k8s object
	dir      string // compose project directory
	resource string // k8s resource kind
	ns       string // k8s namespace
	kube     string // k8s kubeconfig path
	replicas string // k8s scale target
}

// extraState returns the M2 state, allocating it on first use. Main thread
// only (it is called from view and event handlers).
func (cp *containerPane) extraState() *containerExtra {
	if cp.extra == nil {
		cp.extra = &containerExtra{}
	}
	return cp.extra
}

// pendingWrite is the armed confirmation, nil when nothing is armed.
func (cp *containerPane) pendingWrite() *guiPendingWrite {
	if cp.extra == nil {
		return nil
	}
	return cp.extra.pending
}

// setPendingWrite arms or clears the confirmation.
func (cp *containerPane) setPendingWrite(p *guiPendingWrite) {
	cp.extraState().pending = p
}

// guiPendingCommand builds the exact command an armed confirmation will run.
// It is pure, so a headless test can pin the strip's command without a window
// or a daemon.
func guiPendingCommand(backend container.Backend, p *guiPendingWrite) (string, error) {
	if p == nil {
		return "", fmt.Errorf("no pending action")
	}
	switch p.kind {
	case "container":
		return container.WriteCommand(backend, p.action, p.name)
	case "compose":
		return container.ComposeCommand(backend, p.action, p.name, p.dir, 0)
	case "k8s":
		switch p.action {
		case "scale":
			n, err := strconv.Atoi(strings.TrimSpace(p.replicas))
			if err != nil {
				return "", fmt.Errorf("replicas must be a number")
			}
			return container.K8sScaleCommand(p.resource, p.name, p.ns, n, p.kube)
		case "rollout_restart":
			return container.K8sRolloutRestartCommand(p.resource, p.name, p.ns, p.kube)
		default:
			return container.K8sDeleteCommand(p.resource, p.name, p.ns, p.kube)
		}
	}
	return "", fmt.Errorf("unknown pending kind %q", p.kind)
}

// containerLogLines caps how many log lines the pane renders.
const containerLogLines = 200

// containerHooks returns the probe/exec functions for this tab: the test
// seams when set, the daemon otherwise.
type containerHooks struct {
	probe func(ctx context.Context, host string) (container.ProbeResult, error)
	run   func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error)
	// write sends a changing command with RequireApproval. It returns the
	// approval label and stdout; a denied approval is an error.
	write func(ctx context.Context, host, command string, requireApproval bool) (string, string, error)
}

func (a *App) containerHooks(tb *terminalTab) containerHooks {
	h := containerHooks{}
	if set := tb.containerPane.hooks; set != nil {
		h = *set
	}
	if h.probe == nil {
		h.probe = a.probeContainers
	}
	if h.run == nil {
		h.run = a.containerExec
	}
	if h.write == nil {
		h.write = a.containerWriteExec
	}
	return h
}

// showContainer opens the container pane and closes the other panes.
func (a *App) showContainer(tb *terminalTab) {
	a.stopMonitor(tb)
	tb.monitorPane.open = false
	tb.forwardPane.open = false
	tb.filesPane.open = false
	tb.containerPane.open = true
	a.refreshContainers(tb)
	a.invalidate()
}

// reprobeContainers forgets what the probe found and asks again: the way back
// after installing docker on the host.
func (a *App) reprobeContainers(tb *terminalTab) {
	cp := &tb.containerPane
	cp.probed = false
	cp.backend = ""
	cp.backendList = nil
	cp.note = ""
	cp.containers = nil
	cp.images = nil
	cp.logs = ""
	cp.logsName = ""
	cp.err = ""
	cp.busy = false
	a.refreshContainers(tb)
}

// containerFetch is what one refresh came back with, computed off the main
// thread and applied on it.
type containerFetch struct {
	gen        int32
	probed     bool
	backends   []container.Backend
	backend    container.Backend
	note       string
	containers []container.Container
	images     []container.Image
	err        string
}

// refreshContainers probes (first time) and lists containers and images.
func (a *App) refreshContainers(tb *terminalTab) {
	cp := &tb.containerPane
	if cp.busy {
		return
	}
	needProbe := !cp.probed
	if !needProbe && cp.backend == "" {
		// The probe already answered "no backend"; only 重新探测 looks again.
		return
	}
	cp.busy = true
	cp.err = ""
	cp.gen++
	gen := cp.gen
	host := tb.host
	backend := cp.backend
	hooks := a.containerHooks(tb)
	a.invalidate()

	work := func() containerFetch {
		res := collectContainers(context.Background(), host, hooks, needProbe, backend)
		res.gen = gen
		return res
	}
	apply := func(res containerFetch) {
		if cp.gen != res.gen {
			return
		}
		cp.busy = false
		if res.probed {
			cp.probed = true
			cp.backendList = res.backends
			cp.backend = res.backend
			cp.note = res.note
			cp.containers = res.containers
			cp.images = res.images
		} else if res.err == "" {
			cp.containers = res.containers
			cp.images = res.images
		}
		cp.err = res.err
		cp.lastRefresh = time.Now()
		// A probe that just answered unblocks the compose / k8s tabs (both
		// depend on what it found). If the user already switched to one, read
		// it now instead of waiting for the header 刷新.
		if res.probed && cp.tab == containerTabCompose && cp.extraState().composeOut == "" && cp.extraState().composeNote == "" {
			a.refreshCompose(tb)
		}
		if res.probed && cp.tab == containerTabK8s && cp.extraState().k8sOut == "" && cp.extraState().k8sNote == "" && cp.extraState().k8sErr == "" {
			a.refreshK8s(tb)
		}
		a.invalidate()
	}
	// Headless (tests) there is no window to post a frame to, so run inline:
	// the pane is filled by the time the call returns.
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		res := work()
		a.onMain(func() { apply(res) })
	}()
}

// collectContainers is the remote half of a refresh: probe when asked, then
// list containers and images with the chosen backend. It touches no UI state,
// so it is safe on a background goroutine.
func collectContainers(ctx context.Context, host string, h containerHooks, needProbe bool, backend container.Backend) containerFetch {
	res := containerFetch{}
	if needProbe {
		probe, err := h.probe(ctx, host)
		if err != nil {
			// A failed probe is an error, not "no docker": the host may simply
			// be unreachable. probed stays false so the next 刷新 retries.
			res.err = err.Error()
			return res
		}
		res.probed = true
		res.backends = probe.List()
		b, ok := probe.Pick()
		if !ok {
			res.note = containerNoBackendText(probe)
			return res
		}
		res.backend = b
		backend = b
	} else {
		res.backend = backend
	}
	if backend == "" {
		return res
	}
	cmd, err := container.ListCommand(backend, true)
	if err != nil {
		res.err = err.Error()
		return res
	}
	out, err := h.run(ctx, host, cmd, false, containerExecMaxBytes)
	if err != nil {
		res.err = err.Error()
		return res
	}
	list, err := container.ParseList(backend, out)
	if err != nil {
		res.err = err.Error()
		return res
	}
	res.containers = list

	icmd, err := container.ImagesCommand(backend)
	if err != nil {
		res.err = err.Error()
		return res
	}
	iout, err := h.run(ctx, host, icmd, false, containerExecMaxBytes)
	if err != nil {
		res.err = err.Error()
		return res
	}
	images, err := container.ParseImages(iout)
	if err != nil {
		res.err = err.Error()
		return res
	}
	res.images = images
	return res
}

// containerNoBackendText is the pane's "nothing to list with" line. It
// distinguishes a host with only kubectl (the pane is the docker/podman list;
// the cluster has its own read path) from a host with no container tool.
func containerNoBackendText(probe container.ProbeResult) string {
	if probe.Available[container.BackendKubectl] {
		return tr("这台主机上有 kubectl，但容器列表只支持 docker / podman；集群请在 K8s 页查看")
	}
	return tr("这台主机上没有发现 docker / podman / kubectl")
}

// probeContainers runs ProbeCommand over one OpExec.
func (a *App) probeContainers(ctx context.Context, host string) (container.ProbeResult, error) {
	out, err := a.containerExec(ctx, host, container.ProbeCommand(), false, containerExecMaxBytes)
	if err != nil {
		return container.ProbeResult{}, err
	}
	return container.ParseProbe(out), nil
}

// Byte caps of the pane. A log read also sets Tail, so a log that hits the
// cap keeps its newest lines: the daemon's default (no Tail) keeps the head,
// which is the wrong end of a log.
const (
	containerExecMaxBytes = 1 << 20
	containerLogMaxBytes  = 512 << 10
)

// containerExec sends one read-only command with source=gui, so the audit
// trail shows where it came from. tail keeps the end of the output when the
// byte cap is hit (log reads), maxBytes is the cap itself.
func (a *App) containerExec(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
	resp := client.Call(ctx, a.opts.Endpoint, proto.Request{
		Op:       proto.OpExec,
		Source:   proto.SourceGUI,
		Tool:     "container",
		Host:     host,
		Command:  []string{command},
		MaxBytes: maxBytes,
		Tail:     tail,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("%s", resp.Error.Message)
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		msg := strings.TrimSpace(resp.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(resp.Stdout)
		}
		return "", fmt.Errorf("exit %d: %s", *resp.ExitCode, msg)
	}
	return resp.Stdout, nil
}

// loadContainerLogs reads the last N lines of one container's log.
func (a *App) loadContainerLogs(tb *terminalTab, name string) {
	cp := &tb.containerPane
	if cp.backend == "" || strings.TrimSpace(name) == "" {
		return
	}
	cp.logsGen++
	gen := cp.logsGen
	cp.logsName = name
	cp.logs = ""
	cp.logsBusy = true
	a.invalidate()

	backend := cp.backend
	host := tb.host
	hooks := a.containerHooks(tb)
	work := func() (string, error) {
		cmd, err := container.LogsCommand(backend, name, container.DefaultTail)
		if err != nil {
			return "", err
		}
		return hooks.run(context.Background(), host, cmd, true, containerLogMaxBytes)
	}
	apply := func(out string, err error) {
		if cp.logsGen != gen {
			return
		}
		cp.logsBusy = false
		if err != nil {
			cp.err = err.Error()
		} else {
			cp.err = ""
			cp.logs = out
		}
		a.invalidate()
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

// --- view ─────────────────────────────────────────────────────────────────

func (a *App) containerView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		a.containerHeader(c, t, tb)
		if cp.err != "" {
			ui.Text(c, cp.err).FontSize(fontSmall).TextColor(t.Danger)
		}
		a.containerTabBar(c, t, tb)
		// The compose and k8s tabs render even on a host without docker: the
		// k8s tab works on a kubectl-only host, compose says what is missing.
		switch cp.tab {
		case containerTabCompose:
			a.containerComposeView(c, t, tb)
			return
		case containerTabK8s:
			a.containerK8sView(c, t, tb)
			return
		}
		if cp.note != "" {
			a.containerEmpty(c, t, cp.note)
			return
		}
		if cp.tab == containerTabImages {
			a.containerImagesTable(c, t, tb)
			return
		}
		// #264 item 3: no fake button for a feature that cannot work. An
		// interactive `docker exec -it` needs a bidirectional stdin, which
		// OpExec does not have, so the pane says so instead.
		ui.Text(c, tr("容器 exec 需要交互终端，本版本不提供（一次性命令可在终端里 docker exec，或用 ssh_exec）")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		a.containerFilterRow(c, t, tb)
		a.containerTable(c, t, tb)
		a.containerConfirm(c, t, tb)
		a.containerLogView(c, t, tb)
	})
}

func (a *App) containerHeader(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("容器 · ")+tb.host).FontSize(fontCard).Bold()
		if cp.backend != "" {
			ui.Text(c, "backend: "+string(cp.backend)).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if len(cp.backendList) > 0 {
			names := make([]string, 0, len(cp.backendList))
			for _, b := range cp.backendList {
				names = append(names, string(b))
			}
			ui.Text(c, tr("已发现：")+strings.Join(names, ", ")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if cp.busy {
			ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		el := ui.ButtonBase(c.Key("ct:refresh")).Label(tr("刷新")).Tooltip(tr("刷新")).Height(controlH).Padding(10, 4)
		buttonText(c, el, tr("刷新"), t.Text)
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		if el.Clicked() {
			cp.busy = false
			cp.extraState().composeBusy = false
			cp.extraState().k8sBusy = false
			switch cp.tab {
			case containerTabCompose:
				a.refreshCompose(tb)
			case containerTabK8s:
				a.refreshK8s(tb)
			default:
				a.refreshContainers(tb)
			}
		}
		el = ui.ButtonBase(c.Key("ct:reprobe")).Label(tr("重新探测")).Tooltip(tr("重新探测")).Height(controlH).Padding(10, 4)
		buttonText(c, el, tr("重新探测"), t.Text)
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		if el.Clicked() {
			a.reprobeContainers(tb)
		}
	})
	meta := ""
	if !cp.lastRefresh.IsZero() {
		meta = fmt.Sprintf(tr("更新于 %s"), cp.lastRefresh.Format("15:04:05"))
	}
	if meta != "" {
		ui.Text(c, meta).FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// containerEmpty is the pane with no backend: the message and how to fix it,
// no table header and no error dialog.
func (a *App) containerEmpty(c *ui.Context, t *ui.Theme, note string) {
	ui.Column(c).Gap(gapSmall).Children(func() {
		ui.Text(c, note).FontSize(fontSmall)
		ui.Text(c, tr("在目标主机上安装后点『重新探测』")).FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

// containerTabBar is the sub view switch: 容器 | 镜像 | Compose | K8s. Switching to
// the compose or k8s tab reads that tab's list once, so the tab is never empty
// while the data is available.
func (a *App) containerTabBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		for _, tab := range []struct {
			kind  containerTab
			key   string
			label string
		}{
			{containerTabList, "containers", tr("容器")},
			{containerTabImages, "images", tr("镜像")},
			{containerTabCompose, "compose", tr("Compose")},
			{containerTabK8s, "k8s", tr("K8s")},
		} {
			el := ui.ButtonBase(c.Key("ct:tab:"+tab.key)).Label(tab.label).Tooltip(tab.label).
				Height(controlH).Padding(10, 4).Radius(radiusTab)
			color := t.TextMuted
			if tab.kind == cp.tab {
				color = t.Text
			}
			buttonText(c, el, tab.label, color)
			if tab.kind == cp.tab {
				el.Background(t.SurfacePressed)
			} else if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			if el.Clicked() && tab.kind != cp.tab {
				// An armed confirmation belongs to the view that armed it; the
				// strip is shared by all three, so drop it on the way out.
				cp.setPendingWrite(nil)
				cp.tab = tab.kind
				switch tab.kind {
				case containerTabCompose:
					a.refreshCompose(tb)
				case containerTabK8s:
					a.refreshK8s(tb)
				}
			}
		}
	})
}

func (a *App) containerFilterRow(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("筛选")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:filter"), &cp.filter).Placeholder(tr("容器名或镜像")).Grow(1)
		if cp.filter != "" {
			el := ui.ButtonBase(c.Key("ct:filter-clear")).Label(tr("清空")).Height(controlH)
			buttonText(c, el, tr("清空"), t.Text)
			if el.Clicked() {
				cp.filter = ""
			}
		}
	})
}

// containerMatches is the case-insensitive filter on name and image.
func containerMatches(ct container.Container, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" {
		return true
	}
	return strings.Contains(strings.ToLower(ct.Name), f) ||
		strings.Contains(strings.ToLower(ct.Image), f) ||
		strings.Contains(strings.ToLower(ct.ID), f)
}

// containerTable is the container list: name, image, state, ports, created.
func (a *App) containerTable(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("名称")).Width(ctNameW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("镜像")).Width(ctImageW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("状态")).Width(ctStateW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("端口")).Width(ctPortsW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("创建")).FontSize(fontMicro).TextColor(t.TextMuted)
	})
	if len(cp.containers) == 0 {
		ui.Text(c, tr("没有容器")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	shown := 0
	ui.Scroll(c).Grow(1).Children(func() {
		for _, ct := range cp.containers {
			if !containerMatches(ct, cp.filter) {
				continue
			}
			shown++
			ct := ct
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				el := ui.ButtonBase(c.Key("ct:open:" + ct.ID)).Label(ct.Name).Tooltip(tr("查看最近日志")).
					Height(controlH).Width(ctNameW)
				buttonText(c, el, ct.Name, t.Text)
				if el.Clicked() {
					a.loadContainerLogs(tb, ct.Name)
				}
				ui.Text(c, ct.Image).Width(ctImageW).Font(mono).FontSize(fontSmall).SingleLine()
				ui.Text(c, ct.Status).Width(ctStateW).FontSize(fontSmall).TextColor(containerStateColor(ct.State, t)).SingleLine()
				ports := ct.Ports
				if ports == "" {
					ports = "—"
				}
				ui.Text(c, ports).Width(ctPortsW).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				ui.Text(c, ct.Created).Width(ctCreatedW).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				// The four changing actions. A click only asks for the in-pane
				// confirmation; the write itself carries RequireApproval, so the
				// daemon's approval window asks too (plan-12 §4.7).
				for _, act := range containerRowActions() {
					act := act
					b := ui.ButtonBase(c.Key("ct:act:"+ct.ID+":"+act.action)).Label(tr(act.label)).
						Tooltip(tr(act.label)).Height(controlH-8).Padding(6, 2).Radius(radiusTab)
					buttonText(c, b, tr(act.label), t.Text)
					if b.Hovered() {
						b.Background(t.SurfaceHover)
					}
					if b.Clicked() {
						a.armPendingWrite(tb, &guiPendingWrite{kind: "container", action: act.action, name: ct.Name})
					}
				}
			})
		}
	})
	if shown == 0 && strings.TrimSpace(cp.filter) != "" {
		ui.Text(c, tr("没有匹配的容器")).FontSize(fontSmall).TextColor(t.TextMuted)
	}
}

// Column widths of the container table. The four action buttons live on the
// right of every row, so the columns are sized to leave them room.
const (
	ctNameW    = 130
	ctImageW   = 170
	ctStateW   = 120
	ctPortsW   = 170
	ctCreatedW = 170
)

type containerRowAction struct {
	action string
	label  string
}

// containerRowActions is the per-row write menu: the four actions of
// internal/container.WriteActions, in the same order.
func containerRowActions() []containerRowAction {
	return []containerRowAction{
		{"start", "启动"},
		{"stop", "停止"},
		{"restart", "重启"},
		{"rm", "删除"},
	}
}

// containerWriteExec sends one changing command with source=gui and
// RequireApproval, so the daemon's approval window asks the human before it
// runs and the audit trail records the answer. It returns the approval label
// and stdout.
func (a *App) containerWriteExec(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
	resp := client.Call(ctx, a.opts.Endpoint, proto.Request{
		Op:              proto.OpExec,
		Source:          proto.SourceGUI,
		Tool:            "container",
		Host:            host,
		Command:         []string{command},
		MaxBytes:        containerExecMaxBytes,
		RequireApproval: requireApproval,
	})
	if resp.Error != nil {
		return resp.Approval, "", fmt.Errorf("%s", resp.Error.Message)
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		msg := strings.TrimSpace(resp.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(resp.Stdout)
		}
		return resp.Approval, resp.Stdout, fmt.Errorf("exit %d: %s", *resp.ExitCode, msg)
	}
	return resp.Approval, resp.Stdout, nil
}

// armPendingWrite arms the confirmation for one changing action after
// checking that the command builds. A write that cannot even be built (compose
// up without a directory, pods asked to scale, a name with shell syntax) never
// arms the strip: the reason shows in the pane's error line and the pending
// slot stays empty, so a half-filled form cannot leave a stuck confirmation.
func (a *App) armPendingWrite(tb *terminalTab, p *guiPendingWrite) {
	cp := &tb.containerPane
	if _, err := guiPendingCommand(cp.backend, p); err != nil {
		cp.err = err.Error()
		a.invalidate()
		return
	}
	cp.err = ""
	cp.setPendingWrite(p)
	a.invalidate()
}

// containerConfirm is the in-pane confirmation strip, shared by the container,
// compose and k8s tabs: the exact command and 确认 / 取消. Nothing is sent until
// 确认.
func (a *App) containerConfirm(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	p := cp.pendingWrite()
	if p == nil {
		return
	}
	cmd, err := guiPendingCommand(cp.backend, p)
	if err != nil {
		// Defensive: armPendingWrite refuses what cannot be built, so this
		// only shows if the state changed after arming. 取消 is still offered.
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, err.Error()).FontSize(fontSmall).TextColor(t.Danger)
			el := ui.ButtonBase(c.Key("ct:confirm:no")).Label(tr("取消")).Height(controlH).Padding(10, 4)
			buttonText(c, el, tr("取消"), t.Text)
			if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			if el.Clicked() {
				cp.setPendingWrite(nil)
			}
		})
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(tr("确认执行：%s"), cmd)).Font(mono).FontSize(fontSmall).TextColor(t.Warning)
		el := ui.ButtonBase(c.Key("ct:confirm:yes")).Label(tr("确认")).Height(controlH).Padding(10, 4)
		buttonText(c, el, tr("确认"), t.Text)
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		if el.Clicked() {
			a.runPendingWrite(tb)
		}
		el = ui.ButtonBase(c.Key("ct:confirm:no")).Label(tr("取消")).Height(controlH).Padding(10, 4)
		buttonText(c, el, tr("取消"), t.Text)
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		if el.Clicked() {
			cp.setPendingWrite(nil)
		}
	})
}

// runPendingWrite sends the armed write with RequireApproval and then refreshes
// the list the write came from (containers, compose projects or k8s objects).
// Headless (tests) it runs inline like a refresh.
func (a *App) runPendingWrite(tb *terminalTab) {
	cp := &tb.containerPane
	p := cp.pendingWrite()
	if p == nil {
		return
	}
	cmd, err := guiPendingCommand(cp.backend, p)
	cp.setPendingWrite(nil)
	if err != nil {
		cp.err = err.Error()
		a.invalidate()
		return
	}
	cp.err = ""
	cp.busy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	kind := p.kind
	a.invalidate()

	apply := func(err error) {
		cp.busy = false
		if err != nil {
			cp.err = err.Error()
			a.invalidate()
			return
		}
		cp.err = ""
		switch kind {
		case "compose":
			cp.extraState().composeBusy = false
			a.refreshCompose(tb)
		case "k8s":
			cp.extraState().k8sBusy = false
			a.refreshK8s(tb)
		default:
			a.refreshContainers(tb)
		}
		a.invalidate()
	}
	if a.window() == nil {
		_, _, werr := hooks.write(context.Background(), host, cmd, true)
		apply(werr)
		return
	}
	go func() {
		_, _, werr := hooks.write(context.Background(), host, cmd, true)
		a.onMain(func() { apply(werr) })
	}()
}

func containerStateColor(state string, t *ui.Theme) ui.Color {
	switch strings.ToLower(state) {
	case "running":
		return t.Success
	case "paused", "restarting":
		return t.Warning
	case "exited", "dead":
		return t.TextMuted
	}
	return t.Text
}

// containerLogView is the log of the clicked container, below the list.
func (a *App) containerLogView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	if cp.logsName == "" {
		return
	}
	section(c, t, tr("日志 · ")+cp.logsName)
	if cp.logsBusy {
		ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	if strings.TrimSpace(cp.logs) == "" {
		ui.Text(c, tr("没有日志")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	lines := strings.Split(strings.TrimRight(cp.logs, "\n"), "\n")
	if len(lines) > containerLogLines {
		lines = lines[len(lines)-containerLogLines:]
	}
	ui.Scroll(c).Grow(1).Children(func() {
		for _, line := range lines {
			ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
		}
	})
}

// containerImagesTable is the 镜像 tab: repo:tag, size, id.
func (a *App) containerImagesTable(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("镜像")).Width(ctImageW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("大小")).Width(90).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, "ID").FontSize(fontMicro).TextColor(t.TextMuted)
	})
	if len(cp.images) == 0 {
		ui.Text(c, tr("没有镜像")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		for _, img := range cp.images {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, img.RepoTag).Width(ctImageW).Font(mono).FontSize(fontSmall).SingleLine()
				ui.Text(c, img.Size).Width(90).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
				ui.Text(c, shortID(img.ID)).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
		}
	})
}

// shortID shows the 12 character id a docker user is used to. Images now ask
// for --no-trunc (full sha256:...), so the algorithm prefix is dropped first;
// a value without it is shortened as it is.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
