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
	containerTabOverview
	containerTabNetwork
	containerTabVolume
	containerTabConfig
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

	// logsErr is why the log read of the open row failed: it is shown in that
	// row's log block, not at the top of the page (cp.err is for a read that
	// failed for the whole page).
	logsErr string

	// compose tab
	composeOut       string
	composeNote      string
	composeDir       string
	composeDetail    string
	composeDetailFor string
	composeBusy      bool
	// composeErr is why one project's read or write was refused: it shows in
	// that project's own panel under its row.
	composeErr string

	// writeBusy is set while a confirmed write runs, so the page header can
	// say 执行中… instead of 读取中… over it (cp.busy covers both).
	writeBusy bool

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

	// per feature state: one pointer each, allocated on first use, so the
	// pane keeps its size (perf_test.go) and each sub view owns its own file.
	img      *imagesState
	ops      *containerOpsState
	cnew     *composeCreateState
	res      *netVolState
	ov       *overviewState
	compatSt *compatState

	// expandFor is the ID of the container row whose panel is open under the
	// table: one row at a time, "" when every row is folded (context: the
	// table lists entries only, a click opens what belongs to one).
	expandFor string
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

	// build, when set, builds the command this pending write runs. A sub view
	// that owns its own commands (a pull, a container create, a compose
	// create) arms one with build instead of extending the switch in
	// guiPendingCommand.
	build func(container.Backend) (string, error)
}

// applying reports whether a confirmed write is on its way to the host: cp.busy
// covers reads and writes alike, so the write flag is what tells them apart.
func (cp *containerPane) applying() bool {
	return cp.busy && cp.extra != nil && cp.extra.writeBusy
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

// The per feature state accessors below allocate on first use, so a tab that
// only ever lists containers pays nothing for the views it never opened.
func (cp *containerPane) imagesState() *imagesState {
	ex := cp.extraState()
	if ex.img == nil {
		ex.img = &imagesState{}
	}
	return ex.img
}

func (cp *containerPane) opsState() *containerOpsState {
	ex := cp.extraState()
	if ex.ops == nil {
		ex.ops = &containerOpsState{}
	}
	return ex.ops
}

func (cp *containerPane) composeCreateState() *composeCreateState {
	ex := cp.extraState()
	if ex.cnew == nil {
		ex.cnew = &composeCreateState{}
	}
	return ex.cnew
}

func (cp *containerPane) netVolState() *netVolState {
	ex := cp.extraState()
	if ex.res == nil {
		ex.res = &netVolState{}
	}
	return ex.res
}

func (cp *containerPane) overviewState() *overviewState {
	ex := cp.extraState()
	if ex.ov == nil {
		ex.ov = &overviewState{}
	}
	return ex.ov
}

func (cp *containerPane) compatState() *compatState {
	ex := cp.extraState()
	if ex.compatSt == nil {
		ex.compatSt = &compatState{}
	}
	return ex.compatSt
}

// guiPendingCommand builds the exact command an armed confirmation will run.
// It is pure, so a headless test can pin the strip's command without a window
// or a daemon.
func guiPendingCommand(backend container.Backend, p *guiPendingWrite) (string, error) {
	if p == nil {
		return "", fmt.Errorf("no pending action")
	}
	if p.build != nil {
		return p.build(backend)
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
	tb.closeSystem()
	tb.closeScript()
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
	cp.err = ""
	cp.busy = false
	cp.closeContainerRow()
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
		// A row a refresh no longer lists folds with its log: the panel belongs
		// to a row that is still there.
		cp.pruneContainerRow()
		// A probe that just answered unblocks the compose / k8s tabs (both
		// depend on what it found). If the user already switched to one, read
		// it now instead of waiting for the header 刷新.
		if res.probed && cp.tab == containerTabCompose && cp.extraState().composeOut == "" && cp.extraState().composeNote == "" {
			a.refreshCompose(tb)
		}
		if res.probed && cp.tab == containerTabK8s && cp.extraState().k8sOut == "" && cp.extraState().k8sNote == "" && cp.extraState().k8sErr == "" {
			a.refreshK8s(tb)
		}
		// The three resource tabs (网络 / 存储卷 / 配置) need the backend the
		// probe just picked, so a tab that was opened before the probe
		// answered is read now instead of showing "no docker" until 刷新.
		if res.probed && cp.backend != "" && isResourceTab(cp.tab) {
			a.refreshResources(tb)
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
		return tr("这台主机上有 kubectl，但容器页只支持 docker / podman / nerdctl；集群请在 K8s 页查看")
	}
	return tr("这台主机上没有发现 docker / podman / nerdctl / kubectl")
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
			// The log block of the row says why it is empty; the page keeps
			// its own error line for a read that failed for the whole page.
			cp.extraState().logsErr = err.Error()
		} else {
			cp.extraState().logsErr = ""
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
//
// The pane is a page of cards (issue #29): a header card with the title and
// the actions, a segmented control for the four sub views, and one card per
// region below it. Everything sits on t.Surface with a hairline t.Border and
// radiusCard, so the page reads in layers instead of lying bare on the window
// background. The state column is a coloured pill, the changing actions are
// real buttons (delete in the danger colour) and an empty list is an in-card
// empty state with the next step instead of a line of small print.

// ctBadgeH is the height of a state pill in a table row.
const ctBadgeH float32 = 22

// ctCard builds one region of the page: the surface, the hairline border and
// the card corner. grow takes the free height in that proportion (0: the card
// is as tall as what is in it), which is what gives a table's scroll area a
// height to fill and lets a list and its output share a short window.
func ctCard(c *ui.Context, t *ui.Theme, grow float32) ui.Element {
	el := ui.Column(c).FillWidth().Padding(paddingCard).Radius(radiusCard).
		Background(t.Surface).Border(1, t.Border).Gap(gapSmall)
	if grow > 0 {
		el = el.Grow(grow)
	}
	return el
}

// ctButtonKind is the look of a button — the four states every panel's buttons
// share (audit P2-3), plus the full-height danger one the confirmation strips
// need. There is one button constructor, ctButtonAt, and every panel's own
// helper (opsButton, serversActionButton, systemDangerButton, …) is a thin
// wrapper over it.
type ctButtonKind uint8

const (
	// ctButtonPlain is the everyday action: a border, the card's surface and
	// the text colour.
	ctButtonPlain ctButtonKind = iota
	// ctButtonPrimary is the accent fill (刷新), so the main action of a card
	// stands out from the ones beside it.
	ctButtonPrimary
	// ctButtonRow is a compact row action: the smaller type and tighter
	// padding of a table row.
	ctButtonRow
	// ctButtonRowDanger is a row action that changes or destroys state
	// (删除).
	ctButtonRowDanger
	// ctButtonDanger is the same danger look at the full height: the one
	// destructive button of a confirmation strip (ctButtonRowDanger is its
	// compact form — one danger look, two sizes).
	ctButtonDanger
)

// ctButton draws a real button: a border, a fill, a hover state and a visible
// label (buttonText, #22 — a bare ButtonBase with a .Label paints nothing).
// on runs on a click inside this frame.
func ctButton(c *ui.Context, t *ui.Theme, key, label string, kind ctButtonKind, tooltip string, on func()) ui.Element {
	return ctButtonAt(c, t, key, label, label, "", kind, tooltip, true, on)
}

// ctButtonOn is ctButton with the disabled state the selection rows need
// (批量执行 / 批量传输 while nothing is selected): the same pill, faded, with
// no hover and no click.
func ctButtonOn(c *ui.Context, t *ui.Theme, key, label string, kind ctButtonKind, tooltip string, enabled bool, on func()) ui.Element {
	return ctButtonAt(c, t, key, label, label, "", kind, tooltip, enabled, on)
}

// ctButtonAt is the one button of the window. label is the accessible name,
// text the visible word (they differ where the name says which row the action
// belongs to: 编辑 prod / 编辑), iconName an optional glyph before the word,
// tooltip may be empty.
func ctButtonAt(c *ui.Context, t *ui.Theme, key, label, text, iconName string, kind ctButtonKind, tooltip string, enabled bool, on func()) ui.Element {
	h := controlH
	padY, padX := float32(0), float32(12)
	size := fontSmall
	switch kind {
	case ctButtonRow, ctButtonRowDanger:
		h, padX, size = controlH-6, 8, fontMicro
	}
	el := ui.ButtonBase(c.Key(key)).Label(label).Height(h).Padding(padY, padX).
		Radius(radiusTab).Border(1, t.Border).Background(t.Surface)
	if tooltip != "" {
		el = el.Tooltip(tooltip)
	}
	if iconName != "" {
		el = el.Gap(gapTight)
	}
	color, hover := t.Text, t.SurfaceHover
	switch kind {
	case ctButtonPrimary:
		color, hover = t.AccentText, t.AccentHover
		el = el.Background(t.Accent).BorderColor(t.Accent)
	case ctButtonRowDanger, ctButtonDanger:
		// One danger look for both sizes: the danger edge, the danger label
		// and the same tinted ground, lightened on hover.
		color, hover = t.Danger, t.Danger.Alpha(0.20)
		el = el.BorderColor(t.Danger).Background(t.Danger.Alpha(0.10))
	}
	if !enabled {
		color = t.TextMuted.Alpha(0.6)
		el = el.BorderColor(t.Border.Alpha(0.5)).Disabled(true)
	}
	el.Children(func() {
		if iconName != "" {
			ui.Icon(c, icon(iconName)).Size(iconSize-2, iconSize-2).TextColor(color)
		}
		ui.Text(c, text).FontSize(size).TextColor(color).SingleLine()
	})
	if enabled && el.Hovered() {
		el.Background(hover)
	}
	if enabled && el.Clicked() && on != nil {
		on()
	}
	return el
}

// ctBadge draws a state pill: the state's colour as the label on a tint of the
// same colour. width fixes the pill's width so a column of states lines up;
// an empty text shows a dash in the muted colour.
func ctBadge(c *ui.Context, t *ui.Theme, text string, color ui.Color, width float32) ui.Element {
	if strings.TrimSpace(text) == "" {
		text, color = "—", t.TextMuted
	}
	b := ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Height(ctBadgeH).Padding(0, 8).
		Radius(ctBadgeH / 2).Background(color.Alpha(0.14)).Shrink(0)
	if width > 0 {
		b = b.Width(width)
	}
	b.Children(func() {
		ui.Text(c, text).FontSize(fontMicro).TextColor(color).SingleLine()
	})
	return b
}

// ctEmptyState is the in-panel empty state: an icon, one line saying what is
// missing and one line saying what to do next. It fills the card it sits in.
func ctEmptyState(c *ui.Context, t *ui.Theme, iconName, text, hint string) {
	ui.Column(c).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).
		Gap(gapSmall).Padding(0, 12).Children(func() {
		ui.Icon(c, icon(iconName)).Size(32, 32).TextColor(t.TextMuted.Alpha(0.45))
		ui.Text(c, text).FontSize(fontBody).TextColor(t.TextMuted).TextAlign(ui.Center)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontMicro).TextColor(t.TextMuted).TextAlign(ui.Center)
		}
	})
}

// ctSegmented lays out a segmented control: the segments sit side by side in
// one bordered pill, so the strip reads as a control and not as links.
func ctSegmented(c *ui.Context, t *ui.Theme, fn func()) {
	ui.Row(c).Gap(2).Padding(3).Radius(radiusCard).Background(t.Surface).
		Border(1, t.Border).AlignItems(ui.Center).AlignSelf(ui.Start).Children(fn)
}

// ctSegment is one segment: the chosen one carries the accent label in bold
// and an accent underline, the others stay muted with a hover fill.
func ctSegment(c *ui.Context, t *ui.Theme, key, label string, active bool) ui.Element {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH-2).Padding(0, 12).Radius(radiusTab).
		BorderWidth(0, 0, 2, 0).BorderColor(ui.Transparent)
	color := t.TextMuted
	if active {
		color = t.Accent
		el = el.Background(t.SurfacePressed).BorderColor(t.Accent)
	} else if el.Hovered() {
		el = el.Background(t.SurfaceHover)
	}
	el.Children(func() {
		tx := ui.Text(c, label).FontSize(fontSmall).SingleLine().TextColor(color)
		if active {
			tx = tx.Bold()
		}
	})
	return el
}

// ctColHeader is one column title of a table: the same width (or grow) as the
// cells under it, so header and rows line up.
func ctColHeader(c *ui.Context, t *ui.Theme, label string, width float32, grow bool) {
	el := ui.Text(c, label).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	if grow {
		el = el.Grow(1)
	} else {
		el = el.Width(width)
	}
}

func (a *App) containerView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		a.containerHeader(c, t, tb)
		a.containerTabBar(c, t, tb)
		a.containerError(c, t, tb)
		// The confirmation strip belongs to the page, not to one tab: the
		// pending write is dropped on a tab switch anyway, and this way a
		// strip armed at the bottom of a long list is still in view.
		a.containerConfirm(c, t, tb)
		// The compose and k8s tabs render even on a host without docker: the
		// k8s tab works on a kubectl-only host, compose says what is missing.
		switch cp.tab {
		case containerTabCompose:
			a.containerComposeView(c, t, tb)
			return
		case containerTabK8s:
			a.containerK8sView(c, t, tb)
			return
		case containerTabOverview:
			a.containerOverviewView(c, t, tb)
			return
		case containerTabNetwork:
			a.containerNetworkView(c, t, tb)
			return
		case containerTabVolume:
			a.containerVolumeView(c, t, tb)
			return
		case containerTabConfig:
			a.containerConfigView(c, t, tb)
			return
		}
		if cp.note != "" {
			ctCard(c, t, 1).Children(func() {
				ctEmptyState(c, t, "cube", cp.note, tr("在目标主机上安装后点『重新探测』"))
			})
			return
		}
		if cp.tab == containerTabImages {
			a.containerImagesView(c, t, tb)
			return
		}
		a.containerOpsBar(c, t, tb)
		if containerOpsFormTakesPage(c, cp) {
			return
		}
		a.containerListCard(c, t, tb)
	})
}

// ctShortFormH is the window height below which an open form of the 容器 pane
// leaves no room for the table beside it: the 创建容器 form is ~330px and a 600
// tall window has 259px for the cards (the page header, the tab strip and the
// window chrome take the rest), so in a short window the table steps aside while
// the form is open and returns when it is closed. The import form is one row and
// keeps the table at every height.
const ctShortFormH = 780

// containerOpsFormTakesPage reports whether the open form of the 容器 tab is the
// page for this frame: it is, for the 创建容器 and 导入容器 forms in a window
// shorter than ctShortFormH. The form card itself is capped at ctFormMaxPct and
// scrolls inside, so neither the form nor the page runs past the bottom of the
// window. The per container operations card (更多) is not one of these: it is
// drawn inside the row's own panel, so it never takes the page from the table.
func containerOpsFormTakesPage(c *ui.Context, cp *containerPane) bool {
	ops := cp.opsState()
	if !ops.create && !ops.importOpen {
		return false
	}
	_, h := c.Size()
	return h < ctShortFormH
}

// containerHeader is the page's title card: what host and backend the pane is
// looking at, when it last read, and the two buttons that read it again.
func (a *App) containerHeader(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("cube")).Size(iconSize+2, iconSize+2).TextColor(t.Accent)
			ui.Text(c, tr("容器 · ")+tb.host).FontSize(fontCard).Bold().SingleLine()
			if cp.backend != "" {
				ctBadge(c, t, "backend: "+string(cp.backend), t.TextMuted, 0)
			}
			// The picker (containers_compat.go) already draws these names as
			// its segments, so this line is printed only when there is no picker
			// to say them: it is what still names kubectl on a host with one
			// runtime, and it frees the ~230px that let a three runtime header
			// row run into the 刷新 button on a narrow window.
			if len(cp.backendList) > 0 && len(compatRuntimes(cp.backendList)) < 2 {
				names := make([]string, 0, len(cp.backendList))
				for _, b := range cp.backendList {
					names = append(names, string(b))
				}
				ui.Text(c, tr("已发现：")+strings.Join(names, ", ")).FontSize(fontMicro).
					TextColor(t.TextMuted).SingleLine()
			}
			if cp.busy {
				label := tr("读取中…")
				if cp.applying() {
					// A confirmed write is on its way to the host: saying
					// 读取中… over it would describe the wrong thing.
					label = tr("执行中…")
				}
				ui.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			if !cp.lastRefresh.IsZero() {
				ui.Text(c, fmt.Sprintf(tr("更新于 %s"), cp.lastRefresh.Format("15:04:05"))).
					FontSize(fontMicro).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			a.containerBackendPicker(c, t, tb)
			ctButton(c, t, "ct:refresh", tr("刷新"), ctButtonPrimary, tr("刷新当前页"), func() {
				a.containerRefresh(tb)
			})
			ctButton(c, t, "ct:reprobe", tr("重新探测"), ctButtonPlain, tr("重新探测"), func() {
				a.reprobeContainers(tb)
			})
		})
	})
}

// containerRefresh re-reads whatever the current sub view shows.
func (a *App) containerRefresh(tb *terminalTab) {
	cp := &tb.containerPane
	cp.busy = false
	cp.extraState().composeBusy = false
	cp.extraState().k8sBusy = false
	switch cp.tab {
	case containerTabCompose:
		a.refreshCompose(tb)
	case containerTabK8s:
		a.refreshK8s(tb)
	case containerTabOverview:
		a.refreshOverview(tb)
	case containerTabNetwork, containerTabVolume, containerTabConfig:
		a.refreshResources(tb)
	default:
		a.refreshContainers(tb)
	}
}

// containerError is the pane's error line: a hairline card in the danger
// colour, so a failed probe or a refused write cannot be missed.
func (a *App) containerError(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	if cp.err == "" {
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
		Radius(radiusCard).Background(t.Surface).Border(1, t.Danger).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
		ui.Text(c, cp.err).FontSize(fontSmall).TextColor(t.Danger)
	})
}

// containerTabBar is the sub view switch: 容器 | 镜像 | Compose | K8s as a
// segmented control. Switching to the compose or k8s tab reads that tab's list
// once, so the tab is never empty while the data is available.
func (a *App) containerTabBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ctSegmented(c, t, func() {
		for _, tab := range []struct {
			kind  containerTab
			key   string
			label string
		}{
			{containerTabList, "containers", tr("容器")},
			{containerTabOverview, "overview", tr("概览")},
			{containerTabImages, "images", tr("镜像")},
			{containerTabCompose, "compose", tr("Compose")},
			{containerTabK8s, "k8s", tr("K8s")},
			{containerTabNetwork, "network", tr("网络")},
			{containerTabVolume, "volumes", tr("存储卷")},
			{containerTabConfig, "config", tr("配置")},
		} {
			active := tab.kind == cp.tab
			el := ctSegment(c, t, "ct:tab:"+tab.key, tab.label, active)
			if el.Clicked() && !active {
				// An armed confirmation belongs to the view that armed it; the
				// strip is shared by all three, so drop it on the way out. The open
				// row and its log belong to the list this leaves.
				cp.setPendingWrite(nil)
				cp.closeContainerRow()
				cp.tab = tab.kind
				switch tab.kind {
				case containerTabCompose:
					a.refreshCompose(tb)
				case containerTabK8s:
					a.refreshK8s(tb)
				case containerTabOverview:
					a.refreshOverview(tb)
				case containerTabNetwork, containerTabVolume, containerTabConfig:
					a.refreshResources(tb)
				}
			}
		}
	})
}

// isResourceTab reports whether the tab is one of the three resource views
// that read their own list (网络 / 存储卷 / 配置).
func isResourceTab(tab containerTab) bool {
	switch tab {
	case containerTabNetwork, containerTabVolume, containerTabConfig:
		return true
	}
	return false
}

// containerListHead is the container table card's title line: what the card
// shows and how many containers there are. The 网络 / 存储卷 / 配置 cards carry
// their head the same way, so every table on the page reads alike. A read in
// flight is not repeated here: the page header says 读取中… for the container
// list already, and a write in flight 执行中….
func (a *App) containerListHead(c *ui.Context, t *ui.Theme, cp *containerPane) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("容器列表")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		if n := len(cp.containers); n > 0 {
			ui.Text(c, fmt.Sprintf(tr("共 %d 个 · 运行中 %d 个"), n, containerRunning(cp.containers))).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
	})
}

// containerRunning counts the containers docker / podman reports as running: the
// summary line beside the table title, so a stopped container is visible without
// reading every state pill.
func containerRunning(list []container.Container) int {
	n := 0
	for _, ct := range list {
		if strings.EqualFold(strings.TrimSpace(ct.State), "running") {
			n++
		}
	}
	return n
}

func (a *App) containerFilterRow(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("筛选")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:filter"), &cp.filter).Placeholder(tr("容器名或镜像")).Grow(1)
		if cp.filter != "" {
			ctButton(c, t, "ct:filter-clear", tr("清空"), ctButtonPlain, tr("清空筛选"), func() {
				cp.filter = ""
			})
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

// containerListCard is the container table card: the filter bar, the column
// titles and one row per container. A row is clickable and opens what belongs
// to it under itself (containerExpandPanel); the table itself carries no
// button, so what is on it is a list of entries.
func (a *App) containerListCard(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		a.containerListHead(c, t, cp)
		a.containerFilterRow(c, t, tb)
		if len(cp.containers) == 0 {
			ctEmptyState(c, t, "cube", tr("没有容器"),
				tr("点右上『刷新』重新读取；列表来自 docker ps / podman ps"))
			return
		}
		shown := make([]container.Container, 0, len(cp.containers))
		for _, ct := range cp.containers {
			if containerMatches(ct, cp.filter) {
				shown = append(shown, ct)
			}
		}
		if len(shown) == 0 {
			ctEmptyState(c, t, "cube", tr("没有匹配的容器"), tr("换个关键字，或点『清空』"))
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("名称"), ctNameW, false)
			ctColHeader(c, t, tr("镜像"), ctImageW, true)
			ctColHeader(c, t, tr("状态"), ctStateW, false)
			ctColHeader(c, t, tr("端口"), ctPortsW, false)
			ctColHeader(c, t, tr("创建"), ctCreatedW, false)
			// The fold column: empty here, the width a row's chevron takes, so
			// the columns above still line up with their cells.
			ui.Box(c).Width(panelsChevronW).Shrink(0)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, ct := range shown {
				a.containerRow(c, t, tb, ct)
				if cp.containerExpanded(ct.ID) {
					a.containerExpandPanel(c, t, tb, ct)
				}
				if i < len(shown)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}

// The open row's panel: how tall the log inside it may get before it scrolls
// in its own box (a long log must not push the rows below it out of the
// window). Its ground, its hairlines, its accent bar and its indent are the
// shared ones of every expandable table (panelsExpand in
// containers_netvolcfg.go).
const ctExpandLogH float32 = 180

// expandFor is the ID of the container row whose panel is open under the
// table, "" when every row is folded.
func (cp *containerPane) expandFor() string {
	if cp.extra == nil {
		return ""
	}
	return cp.extra.expandFor
}

// containerExpanded reports whether this container's row is the open one.
func (cp *containerPane) containerExpanded(id string) bool {
	return cp.expandFor() != "" && cp.expandFor() == id
}

// toggleContainerRow opens that row's panel and folds whatever was open: one
// row at a time. The sub views belong to the row that opened them, so they
// close with it: its log, and its operations card (更多) with the command it
// armed and the fields it held.
func (a *App) toggleContainerRow(tb *terminalTab, id string) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.expandFor == id {
		ex.expandFor = ""
	} else {
		ex.expandFor = id
	}
	cp.clearContainerOps()
	cp.closeContainerLog()
	a.invalidate()
}

// closeContainerLog drops the row's log and its read: logsGen makes an answer
// still on its way land nowhere.
func (cp *containerPane) closeContainerLog() {
	cp.logsGen++
	cp.logsName = ""
	cp.logs = ""
	cp.logsBusy = false
	if cp.extra != nil {
		cp.extra.logsErr = ""
	}
}

// closeContainerRow folds the open row with its sub views: leaving the tab or
// reprobing takes the panel and the operations card with it.
func (cp *containerPane) closeContainerRow() {
	if cp.extra != nil {
		cp.extra.expandFor = ""
	}
	cp.clearContainerOps()
	cp.closeContainerLog()
}

// pruneContainerRow folds a row that is no longer in the list: a refresh can
// drop the container the panel was opened for.
func (cp *containerPane) pruneContainerRow() {
	if cp.expandFor() == "" {
		return
	}
	for _, ct := range cp.containers {
		if ct.ID == cp.extra.expandFor {
			return
		}
	}
	cp.closeContainerRow()
}

// containerRow is one container in the table: its name, the image, the state
// pill, the ports, when it was created and the chevron of the fold column. It
// is one panelsRow — the row every expandable table of the pane draws: the
// whole row is the click target, it is highlighted while hovered or open, and
// the chevron comes from panelsChevron — and what it opens is drawn under it
// (containerExpandPanel).
func (a *App) containerRow(c *ui.Context, t *ui.Theme, tb *terminalTab, ct container.Container) {
	cp := &tb.containerPane
	open := cp.containerExpanded(ct.ID)
	clicked := panelsRow(c, t, "ct:row:"+ct.ID, open, func() {
		// The name is plain text: the row is the target, and the whole name
		// is in its tooltip for a name the column had to cut.
		ui.Text(c, ct.Name).Width(ctNameW).Font(mono).FontSize(fontSmall).TextColor(t.Text).
			SingleLine().Tooltip(ct.Name)
		ui.Text(c, ct.Image).Grow(1).Font(mono).FontSize(fontSmall).
			TextColor(t.TextMuted).SingleLine().Tooltip(ct.Image)
		ctBadge(c, t, containerStateLabel(ct), containerStatusColor(ct, t), ctStateW).
			Tooltip(ct.Status)
		ports := ct.Ports
		if ports == "" {
			ports = "—"
		}
		ui.Text(c, ports).Width(ctPortsW).Font(mono).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine().Tooltip(ct.Ports)
		ui.Text(c, containerCreatedShort(ct.Created)).Width(ctCreatedW).Font(mono).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine().Tooltip(ct.Created)
	})
	if clicked {
		a.toggleContainerRow(tb, ct.ID)
	}
}

// containerExpandPanel is what a clicked row opens under itself: the block
// every expandable table of this pane draws (panelsExpand: its own ground, a
// hairline above and below, the accent bar on the left tying it to the row
// above), the container's actions, the container's own operations card once
// 更多 is pressed, and its log once 日志 is pressed. The actions are the ones
// the row used to carry (启动 / 停止 / 重启 / 删除 and 更多) with their labels,
// kinds, key ids and confirmation unchanged: a click only arms the in-pane
// confirmation, and the write itself carries RequireApproval (plan-12 §4.7).
//
// The operations card (编辑 / 升级 / 制作镜像 / 备份) is drawn here, under the
// row it belongs to, and not at the top of the page where 更多 used to send it:
// the card acts on this one container, and a user who pressed 更多 on a row
// looks for it under that row.
func (a *App) containerExpandPanel(c *ui.Context, t *ui.Theme, tb *terminalTab, ct container.Container) {
	cp := &tb.containerPane
	ops := cp.opsState()
	openLog := cp.logsName == ct.Name
	panelsExpand(c, t, func() {
		panelsActions(c, func() {
			for _, act := range containerRowActions() {
				act := act
				kind := ctButtonRow
				if act.action == "rm" {
					kind = ctButtonRowDanger
				}
				ctButton(c, t, "ct:act:"+ct.ID+":"+act.action, tr(act.label), kind, tr(act.label), func() {
					a.armPendingWriteFor(tb, &guiPendingWrite{kind: "container", action: act.action, name: ct.Name}, &ops.rowErr)
				})
			}
			a.containerRowExtra(c, t, tb, ct)
			logKind := ctButtonRow
			if openLog {
				logKind = ctButtonPrimary
			}
			ctButton(c, t, "ct:log:"+ct.ID, tr("日志"), logKind, tr("查看最近日志"), func() {
				if cp.logsName == ct.Name {
					cp.closeContainerLog()
					return
				}
				a.loadContainerLogs(tb, ct.Name)
			})
		})
		if ops.rowErr != "" {
			// A row action that could not even be built says so here, under
			// the buttons that asked for it.
			ui.Text(c, ops.rowErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if ops.forName == ct.Name {
			a.containerOpsPanel(c, t, tb)
		}
		if openLog {
			a.containerLogPanel(c, t, cp)
		}
		// The exec note belongs where the actions are: it says why there is
		// no exec button here (issue #29 — an interactive `docker exec -it`
		// needs a bidirectional stdin that OpExec does not have), instead of
		// reading as a line of noise at the top of the page.
		ui.Text(c, tr("容器 exec 需要交互终端，本版本不提供（一次性命令可在终端里 docker exec，或用 ssh_exec）")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

// containerLogPanel is the log of the open row, inside its panel: capped at
// ctExpandLogH so it scrolls in its own box and the rows below it stay where
// they are. It is only drawn once 日志 was pressed (containerExpandPanel).
func (a *App) containerLogPanel(c *ui.Context, t *ui.Theme, cp *containerPane) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("日志 · ")+cp.logsName).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
			ui.Spacer(c)
			if cp.logsBusy {
				ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
		switch {
		case cp.logsBusy:
			// The title row already says 读取中….
		case cp.extraState().logsErr != "":
			// The read failed: the reason belongs to this block, next to the
			// title of the row whose log was asked for.
			ui.Text(c, cp.extraState().logsErr).FontSize(fontSmall).TextColor(t.Danger)
		case strings.TrimSpace(cp.logs) == "":
			ui.Text(c, tr("没有日志")).FontSize(fontSmall).TextColor(t.TextMuted)
		default:
			lines := strings.Split(strings.TrimRight(cp.logs, "\n"), "\n")
			if len(lines) > containerLogLines {
				lines = lines[len(lines)-containerLogLines:]
			}
			ui.Scroll(c).MaxHeight(ctExpandLogH).FillWidth().Children(func() {
				for _, line := range lines {
					ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
				}
			})
		}
	})
}

// containerCreatedShort cuts docker's creation stamp ("2024-05-02 09:00:00
// +0800 CST") down to its date: the column stays narrow enough for the image
// column to keep a width of its own at 780, and the whole stamp goes in the
// cell's tooltip.
func containerCreatedShort(created string) string {
	if f := strings.Fields(created); len(f) > 0 {
		return f[0]
	}
	if created == "" {
		return "—"
	}
	return created
}

// Column widths of the container table. The image column takes what is left
// and the fold column is the chevron's own width, so the header above lines up
// with the rows at 1200, at 900 and at the 780 minimum: the fixed columns add
// up to 390, the five gaps to 40, which leaves the image column 278px at 780
// and 398px at 900. The actions a row opens sit in a row of their own under it
// now, so the table no longer has to hold five buttons.
const (
	ctNameW    = 108
	ctImageW   = 130
	ctStateW   = 76
	ctPortsW   = 100
	ctCreatedW = 84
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

// containerStateLabel is the word on the state pill: what docker/podman
// reported as the state, or the first word of the status line when the state
// is empty. The full status line goes in the pill's tooltip.
func containerStateLabel(ct container.Container) string {
	if s := strings.TrimSpace(ct.State); s != "" {
		return s
	}
	if f := strings.Fields(ct.Status); len(f) > 0 {
		return f[0]
	}
	return ""
}

// containerStatusColor colours a state pill: running green, exited grey,
// restarting/paused/unhealthy amber, dead or an error red.
func containerStatusColor(ct container.Container, t *ui.Theme) ui.Color {
	state := strings.ToLower(strings.TrimSpace(ct.State))
	status := strings.ToLower(strings.TrimSpace(ct.Status))
	switch {
	case state == "dead" || strings.Contains(status, "dead") || state == "error" ||
		strings.Contains(status, "error"):
		return t.Danger
	case state == "restarting" || state == "paused" || state == "created" ||
		strings.Contains(status, "unhealthy") || strings.Contains(status, "restarting"):
		return t.Warning
	case state == "running" || strings.HasPrefix(status, "up"):
		return t.Success
	case state == "exited" || strings.HasPrefix(status, "exited"):
		return t.TextMuted
	}
	return t.Text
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
//
// The page's error line is for a failure that belongs to the whole page (a
// read that did not answer). A form of its own passes errOut to
// armPendingWriteFor, so the refusal shows in that form's card.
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

// armPendingWriteFor is armPendingWrite with the reason going to errOut, the
// error line of the form that armed it: the message appears under the field
// that was refused instead of at the top of the page.
func (a *App) armPendingWriteFor(tb *terminalTab, p *guiPendingWrite, errOut *string) {
	cp := &tb.containerPane
	if _, err := guiPendingCommand(cp.backend, p); err != nil {
		*errOut = err.Error()
		a.invalidate()
		return
	}
	*errOut = ""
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
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
			Radius(radiusCard).Background(t.Surface).Border(1, t.Danger).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, err.Error()).FontSize(fontSmall).TextColor(t.Danger).Grow(1)
			ctButton(c, t, "ct:confirm:no", tr("取消"), ctButtonPlain, tr("取消"), func() {
				cp.setPendingWrite(nil)
			})
		})
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
		Radius(radiusCard).Background(t.Surface).Border(1, t.Warning).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Warning)
		// The command wraps up to three lines (a kubeconfig path or a run
		// command does not fit one line at 780) and the whole of it is in the
		// tooltip as well: what the human confirms must be readable, not cut
		// off at the right edge.
		ui.Text(c, fmt.Sprintf(tr("确认执行：%s"), cmd)).Font(mono).FontSize(fontSmall).
			TextColor(t.Warning).Grow(1).MaxLines(3).Tooltip(cmd)
		ctButton(c, t, "ct:confirm:yes", tr("确认"), ctButtonPrimary, "", func() {
			a.runPendingWrite(tb)
		})
		ctButton(c, t, "ct:confirm:no", tr("取消"), ctButtonPlain, tr("取消"), func() {
			cp.setPendingWrite(nil)
		})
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
	cp.extraState().writeBusy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	kind := p.kind
	a.invalidate()

	apply := func(err error) {
		cp.busy = false
		cp.extraState().writeBusy = false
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
		case "resource":
			a.refreshResources(tb)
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

// ctFormMaxPct is how much of the page an open form card may take before it
// scrolls inside itself. Without it a form taller than a 600 tall window pushed
// the table below it out of the window, where no scroll could reach it. 55%
// keeps the tallest form (新建编排, ~390px) whole in a 900 tall window while
// still fitting a 600 tall one (245 of the 259px the cards have there).
const ctFormMaxPct float32 = 55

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
