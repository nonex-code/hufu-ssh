package gui

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// terminalTab is one interactive session. The human's shells live in this
// process, never on the AI-facing socket.
// tabStatus drives the dot on a tab.
type tabStatus int

const (
	tabConnecting tabStatus = iota
	tabLive
	tabFailed
)

// tabMode is which pane a session tab shows.
type tabMode int

const (
	modeTerminal tabMode = iota
	modeFiles
	modeForward
	modeMonitor
	modeContainer
	modeSystem
	modeScript
)

type terminalTab struct {
	id   int
	host string
	// serverID is the server this session belongs to; "" is the embedded one
	// (workspace.go: tabServer). Tabs of other servers stay open but off the
	// strip while another server is in front.
	serverID string
	label    string // the tab's title: the host, or what the remote shell sets
	status   tabStatus
	// shell is the server-side session this tab shows (sessionclient.go):
	// the PTY lives with the server, not in this process.
	shell *sessionShell
	term  termWidget
	err   string
	// temp is the spec of a connection the human typed on the start page
	// without saving it: the daemon holds the same record under tb.host. The
	// tab carries it so the failure pane and the AI panel can say what the
	// connection is, and it is dropped when the last tab using it closes.
	temp *config.Host
	// cmds is this tab's client-side command layer (xup/xdn and anything
	// else registered on the engine): the line tracker and the state machine.
	// Only remote shells have one; local shells leave it nil.
	cmds    *termcmd.Session
	cmdHost *termHost
	// completer is the command completion observer for this tab: a side
	// channel on the same session, nil when the history store is unavailable.
	completer *completer.Completer
	// zmodem is the tab's ZMODEM side (a remote sz/rz on the same stream):
	// nil on a local shell, which has no session to speak over.
	zmodem *zmodemBridge
	// errCode is the protocol error code behind err, when the daemon
	// classified the failure; the pane picks its wording and its buttons from
	// it. errOpen remembers whether the raw text is unfolded.
	errCode string
	errOpen bool
	closed  bool

	// localShell is set for a shell on this machine: no agent, no vault, no
	// remote panes. host then carries the shell's label.
	localShell *localshell.Shell

	filesPane     filePane
	forwardPane   forwardPane
	monitorPane   monitorPane
	containerPane containerPane
	// systemPane is the 系统 pane (定时任务 / 防火墙 / 服务), a pointer so a tab
	// that never opens it pays nothing (perf_test.go).
	systemPane *systemPane
	// scriptPane is the 脚本 pane (run a script, see its result), a pointer so a
	// tab that never opens it pays nothing (perf_test.go).
	scriptPane *scriptPane

	// health is the session sampler's last snapshot, refreshed by the watcher
	// in app_health.go; healthStop ends that watcher with the tab.
	health     *proto.HealthSnapshot
	healthAt   time.Time
	healthStop context.CancelFunc
	healthSeen map[string]bool
}

// openTerminal dials in the background and builds the terminal on the main
// thread once the session is up.
func (a *App) openTerminal(alias string) {
	a.openTerminalWith(alias, nil)
}

// openTerminalWith is openTerminal for a saved host (temp == nil) and for a
// temporary connection, whose spec travels with the tab. Only saved hosts go
// into the recent list: a temporary alias would be a dead entry after restart.
func (a *App) openTerminalWith(alias string, temp *config.Host) {
	if temp == nil {
		a.noteRecent(alias)
	}
	// Every call opens a new session: the same server can have as many tabs
	// as you want, as a browser opens a page again.
	tb := &terminalTab{id: a.nextTab, host: alias, label: alias, temp: temp, forwardPane: newForwardPane(), status: tabConnecting, serverID: a.curServerID()}
	a.nextTab++
	a.addTab(tb)
	a.activeTab = len(a.tabs) - 1
	a.invalidate()

	a.dialPane(tb)
}

// dialPane opens the SSH session for a pane that has none yet and wires the
// terminal to it: a new tab and a split pane both start here. noteRecent stays
// with openTerminalWith — a split does not open a host (issue #26).
func (a *App) dialPane(tb *terminalTab) {
	rc := a.client()
	if rc == nil {
		tb.err = tr("agent 未就绪")
		a.invalidate()
		return
	}

	go func() {

		shell, err := a.openSession(context.Background(), rc, tb.host, 80, 24)
		if err != nil {
			a.onMain(func() {
				tb.status = tabFailed
				tb.err = err.Error()
				tb.errCode = codeOfErr(err)
				a.invalidate()
				var unk *daemon.UnknownHostKeyError
				if errors.As(err, &unk) {
					a.promptHostKey(tb, unk)
				}
				var mm *daemon.HostKeyMismatchError
				if errors.As(err, &mm) {
					a.promptHostKeyChange(tb, mm)
				}
			})
			return
		}

		a.onMain(func() {
			if tb.closed {
				_ = shell.Close()
				return
			}
			opts := terminal.Options{Conn: shell}
			a.wireCommands(tb, shell, &opts)
			if !a.attachTerminal(tb, opts) {
				_ = shell.Close()
				return
			}
			tb.shell = shell
			a.startHealthWatch(tb)
			a.startConfiguredForwards(tb)
			// The session just became a terminal: the keyboard belongs to it
			// (issue #20: the terminal takes the place the "正在连接" column
			// had, so its element is not born anew and AutoFocus alone did
			// not give it the focus).
			a.askTerminalFocus()
			a.invalidate()
		})
	}()
}

// attachTerminal builds the terminal widget with the app's theme, font and the
// tab's title/exit callbacks, and records the outcome on the tab. It reports
// whether the terminal was created.
func (a *App) attachTerminal(tb *terminalTab, opts terminal.Options) bool {
	p := a.prefs.normalized()
	look := terminalThemes(p.Terminal, p.Theme)
	opts.Theme, opts.DarkTheme = look.Light, look.Dark
	// The picture themes leave the terminal's own background undrawn so the
	// window's photograph shows through it (issue #38). mygo fixes
	// Options.Transparent when the terminal is made; the colors follow a
	// theme switch at once through refreshTerminalThemes.
	opts.Transparent = look.Transparent
	opts.Font = terminal.Font{Family: monoFont, Size: 13, Weight: 400}
	opts.Padding = terminal.Padding{X: 10, Y: 8}
	opts.OnTitle = func(title string) {
		a.onMain(func() {
			if title == "" {
				return
			}
			if len([]rune(title)) > 24 {
				title = string([]rune(title)[:24]) + "…"
			}
			tb.label = title
			a.invalidate()
		})
	}
	opts.OnExit = func(int) {
		a.onMain(func() {
			// The shell exiting closes its tab.
			a.closeTabByID(tb.id)
		})
	}

	term, err := newTermWidget(opts, a.invalidate)
	if err != nil {
		tb.status = tabFailed
		tb.err = err.Error()
		a.invalidate()
		return false
	}
	if tb.cmdHost != nil {
		// The widget exists now: local output and the screen cross-check go
		// through it.
		tb.cmdHost.w = term
	}
	tb.term = term
	tb.status = tabLive
	a.invalidate()
	return true
}

// refreshTerminalThemes repaints every open terminal with the colors the
// current preferences choose (issue #38): switching the app theme or the
// terminal palette changes a live terminal at once, without opening a new tab.
// Transparent is fixed when mygo makes the terminal (Options has no setter), so
// a terminal opened under a picture theme keeps letting the photograph through
// even after switching to a plain theme, and one opened under a plain theme
// keeps its own background after switching to a picture theme (with the
// picture's veiled page color as its background, so it still blends in); the
// next terminal created gets the new transparency. Main thread only.
func (a *App) refreshTerminalThemes() {
	p := a.prefs.normalized()
	look := terminalThemes(p.Terminal, p.Theme)
	for _, tb := range a.tabs {
		if tb != nil && tb.term != nil {
			tb.term.SetTheme(look.Light, look.Dark)
		}
	}
}

// maxRecent is how many connections the home page remembers.
const maxRecent = 8

// noteRecent records that the human opened a connection.
func (a *App) noteRecent(alias string) {
	if alias == "" {
		return
	}
	out := make([]recentConn, 0, maxRecent)
	out = append(out, recentConn{Alias: alias, At: time.Now()})
	for _, r := range a.recent {
		if r.Alias == alias {
			continue
		}
		if len(out) >= maxRecent {
			break
		}
		out = append(out, r)
	}
	a.recent = out
	a.saveGeometry()
}

// closeTabByID closes the tab that has this id (the strip's ✕ and the
// dial/auth failure paths pass it).
func (a *App) closeTabByID(id int) {
	if i := a.tabIndex(id); i >= 0 {
		a.closeTab(i)
	}
}

// releasePane frees one pane's session and side resources without deciding
// whether the pane leaves the tree: a retry keeps the leaf, a close removes it.
func (a *App) releasePane(tb *terminalTab) {
	if tb.completer != nil {
		_ = tb.completer.Close()
		tb.completer = nil
	}
	if tb.zmodem != nil {
		// A transfer still in flight is cancelled (the remote sz/rz gets its
		// five CANs) and the terminal is no longer written to.
		tb.zmodem.close()
		tb.zmodem = nil
	}
	if tb.cmds != nil {
		tb.cmds.Close()
		tb.cmds = nil
	}
	if tb.term != nil {
		_ = tb.term.Close()
		tb.term = nil
	}
	if tb.shell != nil {
		_ = tb.shell.Close()
		tb.shell = nil
	}
	if tb.filesPane.files != nil {
		_ = tb.filesPane.files.Close()
		tb.filesPane.files = nil
	}
	a.stopHealthWatch(tb)
	a.closeForwards(tb)
	a.stopMonitor(tb)
}

// closePaneResources frees one tab's session and side resources. It leaves the
// tab list alone: closeTab (and tearOffSession) decide what leaves it.
func (a *App) closePaneResources(tb *terminalTab) {
	if tb == nil || tb.closed {
		return
	}
	tb.closed = true
	a.releasePane(tb)
	a.forgetTempIfUnused(tb)
}

// closeTab closes the tab at i. Safe to call twice.
//
// A tab that sits in one pane of the tab split takes its pane with it: the
// other pane's tab fills the area (split.go: dropSplitFor).
func (a *App) closeTab(i int) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	tb := a.tabs[i]
	// A tab in one pane of the tab split takes its pane with it: the other
	// pane's tab becomes the tab in front (dropSplitFor may move activeTab).
	a.dropSplitFor(tb)
	wasActive := a.activeTab == i
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	switch {
	case wasActive:
		a.activeTab = i - 1 // the tab before it, or the home page
	case a.activeTab > i:
		a.activeTab--
	}
	if a.activeTab >= len(a.tabs) {
		a.activeTab = len(a.tabs) - 1
	}
	a.closePaneResources(tb)
	// The tab that comes forward takes the keyboard.
	a.askTerminalFocus()
	a.invalidate()
}

// --- tabs and the tab split ---
//
// One tab is one terminalTab: panes are no longer split inside a tab. The
// split is between tabs (split.go): the content area holds two panes, each
// showing a tab — a session, a page or the new-tab page.

// splitDir is how the tab split lays its two panes out.
type splitDir int

const (
	splitLR splitDir = iota // left | right (ui.SplitPercent)
	splitTB                 // top / bottom (ui.SplitVerticalPercent)
)

// tabDropTarget is where a dragged tab would land: before the tab id, or
// after it when the pointer was on its right half.
type tabDropTarget struct {
	id    int
	after bool
}

// tabIndex finds a tab by its id (the strip's ✕ and the dial/auth failure
// paths pass that id).
func (a *App) tabIndex(id int) int {
	for i, tb := range a.tabs {
		if tb != nil && tb.id == id {
			return i
		}
	}
	return -1
}

// addTab appends a new session tab at the end of the strip.
func (a *App) addTab(tb *terminalTab) {
	a.tabs = append(a.tabs, tb)
}

// moveTab moves the dragged tab next to targetID: before it, or after it when
// after is set. The active tab follows its own tab, so reordering never
// switches which session is on screen.
func (a *App) moveTab(id, targetID int, after bool) {
	from, to := a.tabIndex(id), a.tabIndex(targetID)
	if from < 0 || to < 0 || from == to {
		return
	}
	active := a.activeTerminal()
	if to > from {
		to-- // the target shifted left when the dragged tab was taken out
	}
	if after {
		to++
	}
	tb := a.tabs[from]
	a.tabs = slices.Insert(slices.Concat(a.tabs[:from], a.tabs[from+1:]), to, tb)
	if active != nil {
		a.activeTab = slices.Index(a.tabs, active)
	}
	a.invalidate()
}

// moveTabToEnd is what dropping a tab on the "+" button does.
func (a *App) moveTabToEnd(id int) {
	from := a.tabIndex(id)
	if from < 0 || from == len(a.tabs)-1 {
		return
	}
	active := a.activeTerminal()
	tb := a.tabs[from]
	a.tabs = slices.Insert(slices.Concat(a.tabs[:from], a.tabs[from+1:]), len(a.tabs)-1, tb)
	if active != nil {
		a.activeTab = slices.Index(a.tabs, active)
	}
	a.invalidate()
}

// redialPane retries a failed session where it stands: the tab keeps its place
// on the strip and only the session is made again. Unlike closing the failed
// tab and opening a new one, the temporary connection the tab holds is never
// forgotten on the way.
func (a *App) redialPane(tb *terminalTab) {
	if tb == nil || tb.closed {
		return
	}
	a.releasePane(tb)
	tb.err = ""
	tb.errCode = ""
	tb.errOpen = false
	tb.status = tabConnecting
	tb.label = tb.host
	// A retried tab starts on its terminal again, as a fresh tab did before,
	// instead of reopening whatever mode pane the failed session left showing.
	a.showTerminal(tb)
	if tb.isLocal() {
		a.onMain(func() {
			if tb.closed {
				return
			}
			a.startLocalPane(tb)
		})
		a.invalidate()
		return
	}
	a.dialPane(tb)
	a.invalidate()
}

// mode reports which pane the tab shows. A pane the human opened last wins,
// so the order is the priority: monitor, container, forward, files. 运维 is no
// longer a pane of the tab (issue #37): it is a window of its own, opened from
// the title bar menu.
func (tb *terminalTab) mode() tabMode {
	switch {
	case tb.monitorPane.open:
		return modeMonitor
	case tb.containerPane.open:
		return modeContainer
	case tb.systemPane != nil && tb.systemPane.open:
		return modeSystem
	case tb.scriptPane != nil && tb.scriptPane.open:
		return modeScript
	case tb.forwardPane.open:
		return modeForward
	case tb.filesPane.open:
		return modeFiles
	}
	return modeTerminal
}

// isLocal reports whether the tab runs a shell on this machine instead of an
// SSH session: remote files, tunnels and monitoring do not apply to it.
func (tb *terminalTab) isLocal() bool { return tb.localShell != nil }

func (a *App) activeTerminal() *terminalTab {
	// One snapshot of the header: a check and an index against two loads of
	// a.tabs can go out of range when another goroutine closes a tab (the AI's
	// terminal tools read this off the main thread).
	tabs, i := a.tabs, a.activeTab
	if i < 0 || i >= len(tabs) {
		return nil
	}
	return tabs[i]
}

// --- view --------------------------------------------------------------------

// tabView draws the session tab in front: the toolbar (the mode buttons) and
// the body of the mode it is in. A tab is one session — a split is between
// tabs (split.go), so there is no border, title bar or split tree here.
func (a *App) tabView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Column(c.Key("pane:body")).Grow(1).FillHeight().Children(func() {
		a.terminalPane(c, t, tb)
	})
}

func (a *App) terminalPane(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Column(c).Grow(1).FillHeight().Children(func() {
		a.terminalToolbar(c, t, tb)
		switch {
		case tb.monitorPane.open:
			a.monitorView(c, t, tb)
		case tb.containerPane.open:
			a.containerView(c, t, tb)
		case tb.systemPane != nil && tb.systemPane.open:
			a.systemView(c, t, tb)
		case tb.scriptPane != nil && tb.scriptPane.open:
			a.scriptView(c, t, tb)
		case tb.forwardPane.open:
			a.forwardView(c, t, tb)
		case tb.filesPane.open:
			a.filesView(c, t, tb)
		default:
			a.terminalBody(c, t, tb)
		}
	})
}

// terminalToolbar is the one strip above the terminal body: the pane's host,
// the mode buttons, the split menu and the session actions.
func (a *App) terminalToolbar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).FillWidth().Height(controlH+4).Padding(10, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tb.host).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Spacer(c)
		if !tb.isLocal() {
			a.modeButton(c, t, "terminal", tr("终端"), "mode:term", tb.mode() == modeTerminal, func() { a.showTerminal(tb) })
			a.modeButton(c, t, "folder", tr("文件"), "mode:files", tb.mode() == modeFiles, func() { a.showFiles(tb) })
			a.modeButton(c, t, "forward", tr("转发"), "mode:fw", tb.mode() == modeForward, func() { a.showForward(tb) })
			a.modeButton(c, t, "gauge", tr("详情"), "mode:mon", tb.mode() == modeMonitor, func() { a.showMonitor(tb) })
			a.modeButton(c, t, "cube", tr("容器"), "mode:ct", tb.mode() == modeContainer, func() { a.showContainer(tb) })
			a.modeButton(c, t, "gear", tr("系统"), "mode:sys", tb.mode() == modeSystem, func() { a.showSystem(tb) })
			a.modeButton(c, t, "script", tr("脚本"), "mode:script", tb.mode() == modeScript, func() { a.showScript(tb) })
		}
		a.splitButton(c, t, tb)
		a.stripButton(c, t, "duplicate", "duplicate", tr("新会话（复制标签）"), t.TextMuted, func() {
			a.duplicateTab(tb)
		})
		if !tb.isLocal() {
			if tb.temp != nil {
				// A temporary connection has nothing to edit yet: saving it is the
				// way to get a catalogue entry.
				a.stripButton(c, t, "promote", "pencil", tr("保存为配置 ")+tb.host, t.TextMuted, func() { a.promoteTemp(tb) })
			} else {
				a.stripButton(c, t, "edit", "pencil", tr("编辑连接 ")+tb.host, t.TextMuted, func() { a.openEditor(tb.host) })
			}
		}
	})
}

// splitButton is a tab's way into the tab split: a toolbar button whose menu
// splits the content area (this tab in one pane, the new-tab page in the
// other), so the entry is visible without knowing a key.
func (a *App) splitButton(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	label := tr("分屏")
	btn := ui.ButtonBase(c.Key("split:menu")).Label(label).
		Tooltip(withShortcut(label, "pane:split_right")).
		Width(controlH).Height(controlH).Radius(radiusTab)
	btn.Children(func() {
		// The split glyph with a small chevron beside it: the one hint that
		// the button opens a menu (mygo's PopoverMenuButton draws no arrow of
		// its own; review S3).
		ui.Row(c).Gap(1).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("split")).Size(iconSize, iconSize).TextColor(t.TextMuted)
			ui.Icon(c, icon("chevron-down")).Size(7, 7).TextColor(t.TextMuted)
		})
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	btn.PopoverMenuButton(a.splitMenu)
}

// splitMenu fills the split menu: split right or down, enlarge/restore the
// active pane, and take the active pane away again (the tab stays on the
// strip, the session is not closed). The keys shown come from the shortcut
// table (withShortcut), so the menu, the tooltips and the settings page read
// the same.
func (a *App) splitMenu(m *ui.Menu) {
	split := a.split != nil
	if m.Item(withShortcut(tr("左右分屏"), "pane:split_right")).Chosen() {
		a.splitArea(splitLR)
	}
	if m.Item(withShortcut(tr("上下分屏"), "pane:split_down")).Chosen() {
		a.splitArea(splitTB)
	}
	m.Separator()
	zoomLabel := tr("放大或还原当前分屏")
	if a.split != nil && a.split.zoom {
		zoomLabel = tr("还原当前分屏")
	}
	if m.Item(withShortcut(zoomLabel, "pane:zoom")).Disabled(!split).Chosen() {
		a.toggleZoom()
	}
	closeItem := m.Item(withShortcut(tr("关闭当前分屏"), "pane:close")).Disabled(!split)
	if split {
		closeItem.Subtitle(tr("撤掉这一格，标签仍在标签条上，不断开会话"))
	}
	if closeItem.Chosen() {
		a.unsplitArea()
	}
	m.Separator()
	m.Item(tr("切换分屏：点击目标格，或 Ctrl+Alt+Shift+方向")).Disabled(true)
}

// modeButton keeps every mode in place, with the active one highlighted, so
// the toolbar never jumps as panes open and close.
func (a *App) modeButton(c *ui.Context, t *ui.Theme, name, label, key string, active bool, on func()) {
	color := t.TextMuted
	if active {
		color = t.Accent
	}
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(withShortcut(label, key)).
		Width(controlH).Height(controlH).Radius(radiusTab)
	el.Children(func() {
		ui.Icon(c, icon(name)).Size(iconSize, iconSize).TextColor(color)
	})
	if el.Hovered() && !active {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() && !active {
		on()
		// A mode button is an action, not a place to stay: the keyboard goes
		// back to the terminal on the next frame (issue #20).
		a.askTerminalFocus()
	}
}

func (a *App) terminalBody(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	switch {
	case tb.term != nil:
		// One shape, with or without candidates (issue #20): the candidates are
		// an overlay drawn above the terminal, not a second child of this
		// column. Moving the terminal into and out of a column as candidates
		// came and went gave it a new element identity on every change, and
		// with the old one went the keyboard focus; now the column holds the
		// terminal alone, whatever the completer does.
		ui.Column(c.Key("term-body")).Grow(1).FillWidth().Children(func() {
			el := tb.term.View(c, "term")
			// Only the active pane takes the requested keyboard: in a split
			// every pane is built, and the last one to call Focus would win.
			if a.refocusTerm && a.activeTerminal() == tb {
				el.Focus()
			}
			// The candidates float over the terminal next to the input row
			// (plan §2.4): the panel takes no focus; only a candidate row takes
			// a click (it accepts the candidate and asks for the terminal's
			// keyboard back), and the terminal keeps its full height.
			a.completerOverlay(c, t, tb, el)
		})

	case tb.err != "":
		a.connectFailureView(c, t, tb)

	default:
		ui.Column(c).Grow(1).FillWidth().Center().Gap(gapSmall).Children(func() {
			ui.Text(c, tr("正在连接 ")+tb.host+" …").FontSize(fontBody).TextColor(t.TextMuted)
			if !a.libReady {
				ui.Text(c, tr("首次打开终端会先下载终端组件（约 2 MB），之后走缓存。")).
					FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
	}
}

// askTerminalFocus asks the next frame for the keyboard on the active tab's
// terminal. mygo keeps the focus on an element while it is built every frame,
// and drops it when the element goes away or moves (issue #20); every path that
// puts the terminal back in front — a connection completing, a tab or mode
// switch, a toolbar button whose window opened over it — asks here, and
// terminalBody hands the focus over when it builds the terminal.
func (a *App) askTerminalFocus() {
	a.refocusTerm = true
}

// warmTerminalLibrary downloads libghostty-vt (once, sha256 checked) before the
// first session, so opening a tab is instant instead of freezing the window.
func (a *App) warmTerminalLibrary() {
	if _, err := terminal.LibraryPath(); err != nil {
		log.Printf("terminal: %v", err)
		return
	}
	a.onMain(func() {
		a.libReady = true
		a.invalidate()
	})
}
