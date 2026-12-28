package gui

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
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
	id     int
	host   string
	label  string // the tab's title: the host, or what the remote shell sets
	status tabStatus
	shell  *agent.Session
	term   *terminal.Terminal
	err    string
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
	tb := &terminalTab{id: a.nextTab, host: alias, label: alias, temp: temp, forwardPane: newForwardPane(), status: tabConnecting}
	a.nextTab++
	a.addTabGroup(tb)
	a.activeTab = len(a.tabs) - 1
	a.invalidate()

	a.dialPane(tb)
}

// dialPane opens the SSH session for a pane that has none yet and wires the
// terminal to it: a new tab and a split pane both start here. noteRecent stays
// with openTerminalWith — a split does not open a host (issue #26).
func (a *App) dialPane(tb *terminalTab) {
	ag := a.agentRef()
	if ag == nil {
		tb.err = tr("agent 未就绪")
		a.invalidate()
		return
	}

	go func() {

		shell, err := ag.OpenSession(context.Background(), tb.host, 80, 24)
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
			// A pane's shell exiting closes that pane; only a pane that is
			// the tab's last takes the tab with it (issue #26).
			if !a.closePane(tb) {
				a.closeTabByID(tb.id)
			}
		})
	}

	term, err := terminal.New(opts)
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
	for i := range a.tabs {
		for _, tb := range a.groupAt(i).panes() {
			if tb != nil && tb.term != nil {
				tb.term.SetTheme(look.Light, look.Dark)
			}
		}
	}
}

// agentRef is the running agent, read under the lock.
func (a *App) agentRef() *agent.Agent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ag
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

// closeTabByID closes the whole tab that has this id: the group's own id or any
// of its panes' ids (the strip's ✕ and the dial/auth failure paths pass a pane
// id). Closing one pane inside a split is closePane, never this (issue #26).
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

// closePaneResources frees one pane's session and side resources. It leaves the
// tab lists alone: closePane and closeTab decide what leaves the tree.
func (a *App) closePaneResources(tb *terminalTab) {
	if tb == nil || tb.closed {
		return
	}
	tb.closed = true
	a.releasePane(tb)
	a.forgetTempIfUnused(tb)
}

// closeTab closes one tab and every pane in it. Safe to call twice.
func (a *App) closeTab(i int) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	g := a.groupAt(i)
	a.syncGroups()
	panes := g.panes()
	if len(panes) == 0 {
		panes = []*terminalTab{a.tabs[i]}
	}
	// Both slices lose the tab first, so forgetTempIfUnused no longer counts
	// the panes being closed.
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	a.groups = append(a.groups[:i], a.groups[i+1:]...)
	switch {
	case a.activeTab == i:
		a.activeTab = i - 1 // the tab before it, or the home page
	case a.activeTab > i:
		a.activeTab--
	}
	if a.activeTab >= len(a.tabs) {
		a.activeTab = len(a.tabs) - 1
	}
	for _, tb := range panes {
		a.closePaneResources(tb)
	}
	// The tab that comes forward takes the keyboard.
	a.askTerminalFocus()
	a.invalidate()
}

// --- split panes (issue #26) ---
//
// A tab shows one or more panes: terminalTab is one pane, tabGroup is the tab's
// binary split tree of them. State lives here (on the heap), never in
// terminalTab, which stays inside its 1024-byte budget (perf_test.go).

// splitDir is how a split lays its two children out.
type splitDir int

const (
	splitLR splitDir = iota // left | right (ui.SplitPercent)
	splitTB                 // top / bottom (ui.SplitVerticalPercent)
)

// splitNode is one node of a tab's split tree: a leaf holds one pane; an inner
// node divides its area between first and second, share being first's
// percentage (the shape mygo's SplitPercent drags).
type splitNode struct {
	leaf          *terminalTab // a leaf; nil on an inner node
	dir           splitDir     // inner nodes only
	share         float32      // inner nodes only: first child's percentage (0..100)
	first, second *splitNode
}

// tabGroup is one tab in the strip: the panes it shows and which of them has
// the keyboard. active is always a leaf of root; zoom, when set, is the pane
// drawn over the whole tab (transient, never persisted).
type tabGroup struct {
	id     int // stable across active-pane changes: the strip keys and drag ids use it
	root   *splitNode
	active *terminalTab
	zoom   *terminalTab
}

func newGroup(tb *terminalTab) *tabGroup {
	return &tabGroup{id: tb.id, root: &splitNode{leaf: tb}, active: tb}
}

// panes returns the group's leaves in display order.
func (g *tabGroup) panes() []*terminalTab {
	if g == nil || g.root == nil {
		return nil
	}
	var out []*terminalTab
	var walk func(*splitNode)
	walk = func(n *splitNode) {
		if n == nil {
			return
		}
		if n.leaf != nil {
			out = append(out, n.leaf)
			return
		}
		walk(n.first)
		walk(n.second)
	}
	walk(g.root)
	return out
}

// contains reports whether tb is a pane of g.
func (g *tabGroup) contains(tb *terminalTab) bool {
	if g == nil || tb == nil {
		return false
	}
	for _, p := range g.panes() {
		if p == tb {
			return true
		}
	}
	return false
}

// containsPaneID reports whether a pane with this id is in g.
func (g *tabGroup) containsPaneID(id int) bool {
	for _, p := range g.panes() {
		if p.id == id {
			return true
		}
	}
	return false
}

// locate finds tb's leaf and the inner nodes above it (root first, the leaf's
// parent last).
func (g *tabGroup) locate(tb *terminalTab) (leaf *splitNode, parents []*splitNode) {
	if g == nil || g.root == nil || tb == nil {
		return nil, nil
	}
	var walk func(n *splitNode, trail []*splitNode) bool
	walk = func(n *splitNode, trail []*splitNode) bool {
		if n == nil {
			return false
		}
		if n.leaf != nil {
			if n.leaf == tb {
				leaf, parents = n, trail
				return true
			}
			return false
		}
		trail = append(trail, n)
		return walk(n.first, trail) || walk(n.second, trail)
	}
	if !walk(g.root, nil) {
		return nil, nil
	}
	return leaf, parents
}

// split puts pane in a new leaf beside at, dividing at's area in half (dir says
// which way). at must be a leaf of g.
func (g *tabGroup) split(at *terminalTab, dir splitDir, pane *terminalTab) bool {
	leaf, parents := g.locate(at)
	if leaf == nil || pane == nil {
		return false
	}
	inner := &splitNode{dir: dir, share: 50, first: leaf, second: &splitNode{leaf: pane}}
	if len(parents) == 0 {
		g.root = inner
		return true
	}
	parent := parents[len(parents)-1]
	if parent.first == leaf {
		parent.first = inner
	} else {
		parent.second = inner
	}
	return true
}

// remove takes the leaf of tb out of the tree, collapsing its parent onto the
// sibling (the sibling keeps the area the parent had). It reports false when tb
// is the group's only pane.
func (g *tabGroup) remove(tb *terminalTab) bool {
	leaf, parents := g.locate(tb)
	if leaf == nil || len(parents) == 0 {
		return false // not here, or the only pane
	}
	parent := parents[len(parents)-1]
	sibling := parent.first
	if sibling == leaf {
		sibling = parent.second
	}
	if len(parents) == 1 {
		g.root = sibling
	} else if grand := parents[len(parents)-2]; grand.first == parent {
		grand.first = sibling
	} else {
		grand.second = sibling
	}
	if g.active == tb {
		g.active = nil // the caller picks a neighbour (setActivePane)
	}
	if g.zoom == tb {
		g.zoom = nil
	}
	return true
}

// neighbor is the leaf to move to from tb along dir: walk up to the first
// ancestor split along dir with tb on the other side, then take that sibling's
// first leaf (the top/left-most one, the order panes() lists them in).
func (g *tabGroup) neighbor(tb *terminalTab, dir splitDir, forward bool) *terminalTab {
	leaf, parents := g.locate(tb)
	if leaf == nil {
		return nil
	}
	child := leaf
	for i := len(parents) - 1; i >= 0; i-- {
		p := parents[i]
		if p.dir == dir {
			if p.first == child {
				if forward {
					return edgeLeaf(p.second)
				}
			} else if !forward {
				return edgeLeaf(p.first)
			}
		}
		child = p
	}
	return nil
}

// edgeLeaf is the first leaf of n (its top/left-most one).
func edgeLeaf(n *splitNode) *terminalTab {
	for n != nil {
		if n.leaf != nil {
			return n.leaf
		}
		n = n.first
	}
	return nil
}

// --- groups and the two parallel slices (issue #26) ---

// syncGroups pads or trims a.groups to a.tabs' length, so the two slices stay
// parallel. A hole is nil until groupAt fills it (a test that set a.tabs
// alone leaves holes).
func (a *App) syncGroups() {
	for len(a.groups) < len(a.tabs) {
		a.groups = append(a.groups, nil)
	}
	if len(a.groups) > len(a.tabs) {
		a.groups = a.groups[:len(a.tabs)]
	}
}

// addTabGroup appends tb as a new tab whose only pane it is: both slices grow
// together.
func (a *App) addTabGroup(tb *terminalTab) {
	a.syncGroups()
	a.tabs = append(a.tabs, tb)
	a.groups = append(a.groups, newGroup(tb))
}

// groupAt returns tab i's group, making one from a.tabs[i] and writing it back
// when the slot has none yet or no longer holds tabs[i]. A test that only set
// a.tabs must not get a throwaway group per call: splitting it would vanish the
// next frame.
func (a *App) groupAt(i int) *tabGroup {
	if i < 0 || i >= len(a.tabs) {
		return nil
	}
	tb := a.tabs[i]
	if i < len(a.groups) && a.groups[i] != nil && (tb == nil || a.groups[i].contains(tb)) {
		return a.groups[i]
	}
	a.syncGroups()
	g := newGroup(tb)
	a.groups[i] = g
	return g
}

// activeGroup is the group of the tab in front, or nil on the start page.
func (a *App) activeGroup() *tabGroup {
	if a.activeTab < 0 || a.activeTab >= len(a.tabs) {
		return nil
	}
	return a.groupAt(a.activeTab)
}

// groupOf finds the group holding tb, as a pane (its active one or any other).
func (a *App) groupOf(tb *terminalTab) *tabGroup {
	if tb == nil {
		return nil
	}
	for i := range a.tabs {
		if a.tabs[i] == tb {
			return a.groupAt(i)
		}
	}
	for i := range a.tabs {
		if g := a.groupAt(i); g.contains(tb) {
			return g
		}
	}
	return nil
}

// setActivePane makes tb the group's active pane and writes it into a.tabs, so
// tabs[i] == groups[i].active holds after the switch. It reports whether the
// active pane changed; the caller decides about the keyboard (a shortcut asks
// for it, a click that focused the pane already has it).
func (a *App) setActivePane(g *tabGroup, tb *terminalTab) bool {
	if g == nil || tb == nil || g.active == tb || !g.contains(tb) {
		return false
	}
	g.active = tb
	if i := slices.Index(a.groups, g); i >= 0 && i < len(a.tabs) {
		a.tabs[i] = tb
	}
	return true
}

// groupIndex finds a tab by its GROUP id.
func (a *App) groupIndex(id int) int {
	for i := range a.tabs {
		if g := a.groupAt(i); g.id == id {
			return i
		}
	}
	return -1
}

// tabIndex finds a tab by its group id or by any of its panes' ids.
func (a *App) tabIndex(id int) int {
	if i := a.groupIndex(id); i >= 0 {
		return i
	}
	for i := range a.tabs {
		if g := a.groupAt(i); g.containsPaneID(id) {
			return i
		}
	}
	return -1
}

// movePair moves entry from to index to in both parallel slices, so that
// tabs[i] == groups[i].active survives every reorder.
func (a *App) movePair(from, to int) {
	if from < 0 || to < 0 || from == to || from >= len(a.tabs) || to >= len(a.tabs) {
		return
	}
	a.syncGroups()
	tb := a.tabs[from]
	a.tabs = slices.Insert(slices.Concat(a.tabs[:from], a.tabs[from+1:]), to, tb)
	g := a.groups[from]
	a.groups = slices.Insert(slices.Concat(a.groups[:from], a.groups[from+1:]), to, g)
}

// tabDropTarget is where a dragged tab would land: before the tab id, or
// after it when the pointer was on its right half.
type tabDropTarget struct {
	id    int
	after bool
}

// moveTab moves the dragged tab next to targetID: before it, or after it when
// after is set. The active tab follows its group's id, so reordering never
// switches which session is on screen.
func (a *App) moveTab(id, targetID int, after bool) {
	from, to := a.tabIndex(id), a.tabIndex(targetID)
	if from < 0 || to < 0 || from == to {
		return
	}
	activeID := -1
	if g := a.activeGroup(); g != nil {
		activeID = g.id
	}
	if to > from {
		to-- // the target shifted left when the dragged tab was taken out
	}
	if after {
		to++
	}
	a.movePair(from, to)
	if activeID >= 0 {
		a.activeTab = a.groupIndex(activeID)
	} else {
		a.activeTab = -1
	}
	a.invalidate()
}

// moveTabToEnd is what dropping a tab on the "+" button does.
func (a *App) moveTabToEnd(id int) {
	from := a.tabIndex(id)
	if from < 0 {
		return
	}
	activeID := -1
	if g := a.activeGroup(); g != nil {
		activeID = g.id
	}
	a.movePair(from, len(a.tabs)-1)
	if activeID >= 0 {
		a.activeTab = a.groupIndex(activeID)
	} else {
		a.activeTab = -1
	}
	a.invalidate()
}

// splitActivePane splits the active pane of the tab in front along dir: a
// fresh session of the same host (or of the same local shell) opens beside it
// and takes the keyboard (issue #26). A pane that is not connected yet has
// nothing to divide and the shortcut does nothing; under zoom the zoomed pane
// is the one divided and the zoom goes, so the split is seen.
func (a *App) splitActivePane(dir splitDir) bool {
	g := a.activeGroup()
	if g == nil {
		return false
	}
	at := g.active
	if g.zoom != nil && g.contains(g.zoom) {
		at = g.zoom
	}
	return a.splitPaneAt(g, at, dir)
}

// splitPaneAt splits pane at along dir: a fresh session of the same host (or
// of the same local shell) opens beside it and takes the keyboard (issue #26).
// The shortcut splits the tab's active pane; a pane's own toolbar menu passes
// that pane, so the new pane appears beside the button that asked (issue #31).
func (a *App) splitPaneAt(g *tabGroup, at *terminalTab, dir splitDir) bool {
	if g == nil || at == nil || !g.contains(at) || at.term == nil || at.closed {
		return false // not live: nothing to split
	}
	g.zoom = nil
	newPane := &terminalTab{
		id:          a.nextTab,
		host:        at.host,
		label:       at.host,
		temp:        at.temp,
		status:      tabConnecting,
		forwardPane: newForwardPane(),
	}
	if at.isLocal() {
		sh := *at.localShell
		newPane.localShell = &sh
	}
	a.nextTab++
	if !g.split(at, dir, newPane) {
		return false
	}
	if !a.setActivePane(g, newPane) {
		g.active = newPane
	}
	a.askTerminalFocus()
	if newPane.isLocal() {
		a.onMain(func() {
			if newPane.closed {
				return
			}
			a.startLocalPane(newPane)
		})
	} else {
		a.dialPane(newPane)
	}
	a.invalidate()
	return true
}

// closePane closes one pane of a split. The last pane of a tab is not closed
// here: closing the tab is its own action (Ctrl+Shift+W, the strip's ✕), so a
// stray press cannot disconnect the human's session (issue #26).
func (a *App) closePane(tb *terminalTab) bool {
	g := a.groupOf(tb)
	if g == nil || len(g.panes()) < 2 {
		return false
	}
	active := g.active == tb
	var next *terminalTab
	if active {
		panes := g.panes()
		for i, p := range panes {
			if p == tb {
				if i > 0 {
					next = panes[i-1]
				} else if i+1 < len(panes) {
					next = panes[i+1]
				}
				break
			}
		}
	}
	if !g.remove(tb) {
		return false
	}
	if active && next != nil {
		// The slot is found by pointer, not by groupAt: a.tabs still holds the
		// closed pane and groupAt would rebuild the slot from it.
		if !a.setActivePane(g, next) {
			g.active = next
			if i := slices.Index(a.groups, g); i >= 0 && i < len(a.tabs) {
				a.tabs[i] = next
			}
		}
	}
	a.closePaneResources(tb)
	a.askTerminalFocus()
	a.invalidate()
	return true
}

// redialPane retries a failed pane where it stands: its leaf keeps its place in
// a split and only the session is made again (issue #26). Unlike closing the
// failed tab and opening a new one, the temporary connection the pane holds is
// never forgotten on the way.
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
	// A retried pane starts on its terminal again, as a fresh tab did before,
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

// focusPane moves the keyboard to the neighbouring pane in direction dir
// (issue #26). It reports whether the active pane changed. While one pane is
// enlarged there is no neighbouring pane on screen, so nothing moves.
func (a *App) focusPane(dir splitDir, forward bool) bool {
	g := a.activeGroup()
	if g == nil || g.active == nil || g.zoom != nil {
		return false
	}
	next := g.neighbor(g.active, dir, forward)
	if next == nil || !a.setActivePane(g, next) {
		return false
	}
	a.askTerminalFocus()
	a.invalidate()
	return true
}

// toggleZoom enlarges the active pane over the whole tab, or puts the split
// back when one is enlarged (issue #26). A tab with one pane has nothing to
// enlarge. Either way the tree's parents change, so the keyboard is asked for
// again on the pane that is active.
func (a *App) toggleZoom() {
	g := a.activeGroup()
	if g == nil || len(g.panes()) < 2 {
		return
	}
	if g.zoom != nil {
		g.zoom = nil
	} else {
		g.zoom = g.active
	}
	a.askTerminalFocus()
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
	if a.activeTab < 0 || a.activeTab >= len(a.tabs) {
		return nil
	}
	return a.tabs[a.activeTab]
}

// --- view --------------------------------------------------------------------

// groupView draws one tab (issue #26): a single pane draws exactly as it did
// before, no border; a split lays its tree out with mygo's split boxes (whose
// dividers drag, and double-click resets to half); the pane with the keyboard
// carries a 2px accent border. While one pane is zoomed, only that one is drawn.
func (a *App) groupView(c *ui.Context, t *ui.Theme, g *tabGroup) {
	if g == nil {
		return
	}
	panes := g.panes()
	if g.zoom != nil && g.contains(g.zoom) {
		a.paneView(c, t, g, g.zoom)
		return
	}
	switch {
	case len(panes) == 0:
		return
	case len(panes) == 1:
		a.paneView(c, t, g, panes[0])
	default:
		a.nodeView(c, t, g, g.root)
	}
}

// nodeView lays out one node of the split tree: a leaf is a pane; an inner node
// splits its area between its two children, share being the first's percentage.
func (a *App) nodeView(c *ui.Context, t *ui.Theme, g *tabGroup, n *splitNode) {
	if n == nil {
		return
	}
	if n.leaf != nil {
		a.paneView(c, t, g, n.leaf)
		return
	}
	if n.share == 0 {
		n.share = 50
	}
	first := func() { a.nodeView(c, t, g, n.first) }
	second := func() { a.nodeView(c, t, g, n.second) }
	if n.dir == splitTB {
		ui.SplitVerticalPercent(c, &n.share, first, second).Grow(1).FillWidth().SplitReset(50)
		return
	}
	ui.SplitPercent(c, &n.share, first, second).Grow(1).FillWidth().SplitReset(50)
}

// paneView draws one pane inside its tab: the thin title bar (only when the tab
// is split), the toolbar (the pane's mode buttons) and the pane's body, wrapped
// in a column that carries the active-pane border when the tab is split.
func (a *App) paneView(c *ui.Context, t *ui.Theme, g *tabGroup, pane *terminalTab) ui.Element {
	multi := len(g.panes()) > 1
	el := ui.Column(c.Key("pane:body")).Grow(1).FillHeight()
	if multi {
		if g.active == pane {
			el = el.BorderWidth(2).BorderColor(t.Accent)
		} else {
			el = el.BorderWidth(1).BorderColor(t.Border)
		}
	}
	el.Children(func() {
		if multi {
			// A split gives every pane a title bar of its own, as Konsole
			// does: its host, highlighted when it has the keyboard, and a ✕
			// that closes just that pane (issue #31). A lone pane keeps the
			// bare toolbar it always had.
			a.paneTitleBar(c, t, g, pane)
		}
		a.terminalPane(c, t, pane, multi)
	})
	// Clicking a pane's terminal focuses that terminal (mygo's own click
	// focus), which makes it the active pane (issue #26, review M2). The
	// check is FocusWithin, not Focused: the focused element is the terminal
	// box inside this column, not the column. Only a click can do this: while
	// a programmatic switch is pending (askTerminalFocus), the focus still
	// sits in the pane being left until this frame hands it over, and taking
	// that for a click would undo the switch.
	if multi && !a.refocusTerm && pane != g.active && el.FocusWithin() {
		if a.setActivePane(g, pane) {
			a.invalidate()
		}
	}
	return el
}

// paneTitleH is how tall a pane's title bar is when the tab is split: one line
// of small text with the close button.
const paneTitleH = 22

// paneTitleBar is the thin strip over a pane of a split: its host (or the local
// shell's name), in the accent colour with a tinted strip while it has the
// keyboard, and a small ✕ that closes this pane alone (issue #31).
func (a *App) paneTitleBar(c *ui.Context, t *ui.Theme, g *tabGroup, pane *terminalTab) {
	active := g.active == pane
	title := pane.host
	if pane.isLocal() {
		title = tr("本地") + " · " + pane.host
	}
	color := t.TextMuted
	if active {
		color = t.Accent
	}
	bar := ui.Row(c.Key("pane:title")).FillWidth().Height(paneTitleH).Padding(8, 0).
		Gap(gapSmall).AlignItems(ui.Center)
	if active {
		bar = bar.Background(t.SurfaceHover)
	}
	closed := false
	bar.Children(func() {
		ui.Text(c, title).FontSize(fontMicro).TextColor(color).SingleLine()
		ui.Spacer(c)
		closeBtn := ui.ButtonBase(c.Key("pane:close")).Label(tr("关闭此分屏 ") + title).
			Tooltip(withShortcut(tr("关闭此分屏"), "pane:close")).Width(16).Height(16).Radius(3)
		closeBtn.Children(func() {
			ui.Icon(c, icon("x")).Size(8, 8).TextColor(t.TextMuted)
		})
		if closeBtn.Hovered() {
			closeBtn.Background(t.SurfacePressed)
		}
		if closeBtn.Clicked() {
			closed = true
			a.closePane(pane)
		}
	})
	// The title bar is a click target too: clicking it gives the pane the
	// keyboard, as clicking its terminal does.
	if bar.Clicked() && !closed {
		if a.setActivePane(g, pane) {
			a.askTerminalFocus()
			a.invalidate()
		}
	}
}

func (a *App) terminalPane(c *ui.Context, t *ui.Theme, tb *terminalTab, titled bool) {
	ui.Column(c).Grow(1).FillHeight().Children(func() {
		a.terminalToolbar(c, t, tb, titled)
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

// terminalToolbar is the one strip above the terminal body: the pane's host (in
// a lone pane; a split gives each pane its title bar instead, issue #31), the
// mode buttons, the split menu and the session actions.
func (a *App) terminalToolbar(c *ui.Context, t *ui.Theme, tb *terminalTab, titled bool) {
	ui.Row(c).FillWidth().Height(controlH+4).Padding(10, 0).Gap(gapSmall).Children(func() {
		if !titled {
			ui.Text(c, tb.host).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		if !tb.isLocal() {
			a.modeButton(c, t, "terminal", tr("终端"), "mode:term", tb.mode() == modeTerminal, func() { a.showTerminal(tb) })
			a.modeButton(c, t, "folder", tr("文件"), "mode:files", tb.mode() == modeFiles, func() { a.showFiles(tb) })
			a.modeButton(c, t, "forward", tr("转发"), "mode:fw", tb.mode() == modeForward, func() { a.showForward(tb) })
			a.modeButton(c, t, "gauge", tr("详情"), "mode:mon", tb.mode() == modeMonitor, func() { a.showMonitor(tb) })
			a.modeButton(c, t, "cube", tr("容器"), "mode:ct", tb.mode() == modeContainer, func() { a.showContainer(tb) })
			a.modeButton(c, t, "gear", tr("系统"), "mode:sys", tb.mode() == modeSystem, func() { a.showSystem(tb) })
			a.modeButton(c, t, "log", tr("脚本"), "mode:script", tb.mode() == modeScript, func() { a.showScript(tb) })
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

// splitButton is a pane's way into splitting (issue #31): a toolbar button
// whose menu acts on this pane, so the entry is visible without knowing a key.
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
	btn.PopoverMenuButton(func(m *ui.Menu) { a.splitMenu(m, tb) })
}

// splitMenu fills the pane's split menu: split left/right or top/bottom, then
// enlarge/restore and close this pane, and a last muted line saying how panes
// are switched. The keys shown come from the shortcut table (withShortcut), so
// the menu, the tooltips and the settings page read the same.
func (a *App) splitMenu(m *ui.Menu, tb *terminalTab) {
	g := a.groupOf(tb)
	if g == nil {
		return
	}
	live := tb.term != nil && !tb.closed
	one := len(g.panes()) < 2
	if m.Item(withShortcut(tr("左右分屏"), "pane:split_right")).Disabled(!live).Chosen() {
		a.splitPaneAt(g, tb, splitLR)
	}
	if m.Item(withShortcut(tr("上下分屏"), "pane:split_down")).Disabled(!live).Chosen() {
		a.splitPaneAt(g, tb, splitTB)
	}
	m.Separator()
	zoomLabel := tr("放大当前分屏")
	if g.zoom != nil {
		zoomLabel = tr("还原当前分屏")
	}
	if m.Item(withShortcut(zoomLabel, "pane:zoom")).Disabled(one).Chosen() {
		if g.active != tb {
			a.setActivePane(g, tb)
		}
		a.toggleZoom()
	}
	closeItem := m.Item(withShortcut(tr("关闭当前分屏"), "pane:close")).Disabled(one)
	if !one {
		closeItem.Subtitle(tr("只关这个分屏，不关标签"))
	}
	if closeItem.Chosen() {
		a.closePane(tb)
	}
	m.Separator()
	m.Item(tr("切换分屏：点击目标分屏，或 Ctrl+Alt+Shift+方向")).Disabled(true)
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
			el := terminal.View(c.Key("term"), tb.term).Grow(1).FillWidth().AutoFocus()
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
