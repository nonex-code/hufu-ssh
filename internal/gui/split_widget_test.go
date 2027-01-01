package gui

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// countText is how many labels in the last frame show s.
func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, t := range tt.Texts() {
		if t == s {
			n++
		}
	}
	return n
}

// splitLiveTab builds one tab of two live panes (real widgets over quiet fake
// shells), side by side, with the second pane active — the state a split
// leaves (issue #26).
func splitLiveTab(t *testing.T, a *App, host1, host2 string, dir splitDir) (*tabGroup, *terminalTab, *terminalTab, *quietShell, *quietShell) {
	t.Helper()
	p1, sh1, _ := focusTab(t, a, 1, host1, true)
	p2, sh2, _ := focusTab(t, a, 2, host2, true)
	a.tabs = []*terminalTab{p1}
	a.groups = nil
	a.activeTab = 0
	g := a.groupAt(0)
	if !g.split(p1, dir, p2) {
		t.Fatal("split failed")
	}
	a.setActivePane(g, p2)
	a.askTerminalFocus()
	return g, p1, p2, sh1, sh2
}

// TestSplitRightAddsAPaneAndKeepsTypingInTheActiveOne: two panes draw on one
// tab; what is typed goes to the active pane's shell only, the direction
// shortcut moves the keyboard, and the other shell is left alone (issue #26).
func TestSplitRightAddsAPaneAndKeepsTypingInTheActiveOne(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, sh1, sh2 := splitLiveTab(t, a, "prod", "staging", splitLR)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	if n := len(a.groupAt(0).panes()); n != 2 {
		t.Fatalf("panes = %d, want 2", n)
	}
	if a.activeTerminal() != p2 {
		t.Fatalf("active pane = %v, want the new pane", a.activeTerminal())
	}
	if n := countText(tt, "Terminal"); n != 2 {
		t.Fatalf("terminal views on screen = %d, want 2: %v", n, tt.Texts())
	}
	tt.Type("a")
	tt.Frame()
	waitWritten(t, sh2, "a")
	if got := sh1.writtenString(); got != "" {
		t.Fatalf("the other pane's shell got %q", got)
	}

	// The direction shortcut moves the keyboard to the left pane.
	press(tt, ui.Ctrl|ui.Alt|ui.Shift, ui.KeyLeft)
	if a.activeTerminal() != p1 || !g.contains(p1) {
		t.Fatalf("after Ctrl+Alt+Shift+Left: active = %v", a.activeTerminal())
	}
	tt.Type("b")
	tt.Frame()
	waitWritten(t, sh1, "b")
	if got := sh2.writtenString(); got != "a" {
		t.Fatalf("the right pane's shell changed: %q", got)
	}
	// And back.
	press(tt, ui.Ctrl|ui.Alt|ui.Shift, ui.KeyRight)
	if a.activeTerminal() != p2 {
		t.Fatalf("after Ctrl+Alt+Shift+Right: active = %v", a.activeTerminal())
	}
	// Left of the leftmost pane, and right of the rightmost, do nothing.
	press(tt, ui.Ctrl|ui.Alt|ui.Shift, ui.KeyRight)
	if a.activeTerminal() != p2 {
		t.Fatal("the edge moved the keyboard")
	}
}

// TestSplitLayoutRendersBothZones: the two panes sit side by side (or one
// above the other) and do not overlap.
func TestSplitLayoutRendersBothZones(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	for _, tc := range []struct {
		name string
		dir  splitDir
	}{
		{"left/right", splitLR},
		{"top/bottom", splitTB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := completerTestApp(t)
			a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
			// Hosts longer than the strip shows, so Find() picks the pane's own
			// title bar and not the truncated tab label.
			splitLiveTab(t, a, "first-host-name-x", "second-host-name-y", tc.dir)
			tt := ui.NewTester(a.view, 1200, 700)
			tt.Frame()
			r1, ok := tt.Find("first-host-name-x")
			if !ok {
				t.Fatalf("first pane's title bar missing: %v", tt.Texts())
			}
			r2, ok := tt.Find("second-host-name-y")
			if !ok {
				t.Fatalf("second pane's title bar missing: %v", tt.Texts())
			}
			if r1.W <= 0 || r2.W <= 0 || r1.H <= 0 || r2.H <= 0 {
				t.Fatalf("a pane has no area: %+v %+v", r1, r2)
			}
			if tc.dir == splitLR {
				if !(r1.X < r2.X) || r1.X+r1.W > r2.X+4 {
					t.Fatalf("panes are not side by side: %+v %+v", r1, r2)
				}
			} else {
				if !(r1.Y < r2.Y) || r1.Y+r1.H > r2.Y+4 {
					t.Fatalf("panes are not one above the other: %+v %+v", r1, r2)
				}
			}
		})
	}
}

// TestClosePaneAndCloseLastPane: closing one pane closes its session and its
// neighbours take over; closing the last pane of a tab is refused (closing the
// tab is Ctrl+Shift+W), and closing the tab closes every pane.
func TestClosePaneAndCloseLastPane(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, _, _ := splitLiveTab(t, a, "prod", "staging", splitLR)
	term2, cmds2, comp2 := p2.term, p2.cmds, p2.completer
	if !a.closePane(p2) {
		t.Fatal("closing one pane of two failed")
	}
	if n := len(a.groupAt(0).panes()); n != 1 || a.activeTerminal() != p1 {
		t.Fatalf("after closePane: panes=%d active=%v", n, a.activeTerminal())
	}
	if !p2.closed || p2.term != nil || p2.cmds != nil || p2.completer != nil {
		t.Fatalf("the closed pane kept its resources: closed=%v term=%v cmds=%v comp=%v",
			p2.closed, p2.term == term2 && term2 != nil, p2.cmds == cmds2 && cmds2 != nil, p2.completer == comp2 && comp2 != nil)
	}
	// The last pane of a tab is not closed by closePane: the tab is its own
	// action.
	if a.closePane(p1) {
		t.Fatal("the last pane was closed")
	}
	if len(a.tabs) != 1 || p1.closed || g.active != p1 {
		t.Fatalf("closePane on the last pane changed the tab: tabs=%d closed=%v", len(a.tabs), p1.closed)
	}

	// Closing the tab closes every pane in it.
	p3, _, _ := focusTab(t, a, 3, "prod", true)
	p4, _, _ := focusTab(t, a, 4, "staging", true)
	g2 := newGroup(p3)
	g2.split(p3, splitLR, p4)
	a.tabs = []*terminalTab{p3}
	a.groups = []*tabGroup{g2}
	a.activeTab = 0
	a.closeTab(0)
	if len(a.tabs) != 0 || len(a.groups) != 0 {
		t.Fatalf("after closeTab: tabs=%d groups=%d", len(a.tabs), len(a.groups))
	}
	if !p3.closed || !p4.closed {
		t.Fatalf("a pane of the closed tab stayed open: %v %v", p3.closed, p4.closed)
	}
	if p3.term != nil || p4.term != nil {
		t.Fatal("a closed pane kept its terminal widget")
	}
}

// TestZoomTogglesTheActivePane: enlarge draws the active pane over the whole
// tab (the sibling is not drawn), restore brings the split back with the
// keyboard still on the active pane, and splitting while enlarged divides the
// enlarged pane back into a split (issue #26, review S2/S3).
func TestZoomTogglesTheActivePane(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, _, p2, _, sh2 := splitLiveTab(t, a, "prod", "staging", splitLR)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if n := countText(tt, "Terminal"); n != 2 {
		t.Fatalf("terminal views = %d, want 2", n)
	}

	// Enlarge the active pane: only it is drawn.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if g.zoom != p2 {
		t.Fatalf("zoom = %v, want the active pane", g.zoom)
	}
	if n := countText(tt, "Terminal"); n != 1 {
		t.Fatalf("zoomed: terminal views = %d, want 1", n)
	}
	tt.Type("x")
	tt.Frame()
	waitWritten(t, sh2, "x")

	// Restore: the split is back and the keyboard is still on the active pane.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if g.zoom != nil {
		t.Fatal("zoom did not clear")
	}
	if n := countText(tt, "Terminal"); n != 2 {
		t.Fatalf("restored: terminal views = %d, want 2", n)
	}
	tt.Type("y")
	tt.Frame()
	waitWritten(t, sh2, "xy")

	// Splitting while enlarged clears the zoom and divides the enlarged pane:
	// the tab is back in its tree layout with three panes.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM) // zoom again
	if !a.splitActivePane(splitLR) {
		t.Fatal("split under zoom refused")
	}
	if g.zoom != nil {
		t.Fatal("splitting under zoom kept the zoom")
	}
	if n := len(g.panes()); n != 3 {
		t.Fatalf("panes after splitting the enlarged one = %d, want 3", n)
	}
	tt.Frame()
	// Only the panes with a live session draw a terminal; the third is still
	// connecting (the headless test has no agent to dial with).
	if n := countText(tt, "Terminal"); n != 2 {
		t.Fatalf("after the split: terminal views = %d, want 2", n)
	}
}

// TestActivePaneFollowsClickAndShortcut: clicking a pane's terminal makes it
// the active pane (mygo's click focus, seen through FocusWithin — review M2),
// and what is typed afterwards goes to that pane's shell.
func TestActivePaneFollowsClickAndShortcut(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, sh1, sh2 := splitLiveTab(t, a, "prod", "staging", splitLR)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	// Start with the left pane active.
	press(tt, ui.Ctrl|ui.Alt|ui.Shift, ui.KeyLeft)
	if a.activeTerminal() != p1 {
		t.Fatalf("active = %v, want the left pane", a.activeTerminal())
	}

	// Click inside the right pane's terminal: below its title bar, in the
	// middle of its half of the window.
	r, ok := tt.Find("staging")
	if !ok {
		t.Fatalf("the right pane's title bar is missing: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W+30, r.Y+200)
	tt.Frame()
	if got := g.active; got != p2 {
		t.Fatalf("clicking the right pane left the active pane = %v", got)
	}
	if a.activeTerminal() != p2 {
		t.Fatalf("activeTerminal = %v, want the clicked pane", a.activeTerminal())
	}
	tt.Type("k")
	tt.Frame()
	waitWritten(t, sh2, "k")
	if got := sh1.writtenString(); got != "" {
		t.Fatalf("the click sent typing to the wrong pane: %q", got)
	}

	// Clicking the left pane's terminal switches back.
	rl, ok := tt.Find("prod")
	if !ok {
		t.Fatalf("the left pane's title bar is missing: %v", tt.Texts())
	}
	tt.ClickAt(rl.X+30, rl.Y+200)
	tt.Frame()
	if g.active != p1 {
		t.Fatalf("clicking the left pane left the active pane = %v", g.active)
	}
	tt.Type("w")
	tt.Frame()
	waitWritten(t, sh1, "w")
}

// TestSplitShortcutsDoNotCollide: the split keys act on panes while the #23
// keys keep their meanings (Ctrl+Shift+W closes the tab, Ctrl+Alt+digit
// switches tabs), and the table itself has no two actions on one key.
func TestSplitShortcutsDoNotCollide(t *testing.T) {
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	p1, _, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{p1}
	a.groups = nil
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	// Ctrl+Shift+\ splits the pane. The new pane is the active one; with no
	// agent in a headless test its dial fails, so it has no terminal yet: the
	// left shortcut goes back to the live pane before splitting again.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyBackslash)
	if n := len(a.groupAt(0).panes()); n != 2 {
		t.Fatalf("Ctrl+Shift+\\ split: %d panes", n)
	}
	press(tt, ui.Ctrl|ui.Alt|ui.Shift, ui.KeyLeft)
	if a.activeTerminal() != p1 {
		t.Fatal("Ctrl+Alt+Shift+Left did not go back to the live pane")
	}
	// Ctrl+Shift+- splits the live pane again, downwards.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyMinus)
	if n := len(a.groupAt(0).panes()); n != 3 {
		t.Fatalf("Ctrl+Shift+- split: %d panes", n)
	}
	// Ctrl+Shift+X closes the active pane only; the tab stays.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyX)
	if n := len(a.groupAt(0).panes()); n != 2 || len(a.tabs) != 1 {
		t.Fatalf("Ctrl+Shift+X: %d panes, %d tabs", len(a.groupAt(0).panes()), len(a.tabs))
	}
	// Ctrl+Shift+M zooms the active pane, and again restores it.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if a.groupAt(0).zoom == nil {
		t.Fatal("Ctrl+Shift+M did not zoom")
	}
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if a.groupAt(0).zoom != nil {
		t.Fatal("Ctrl+Shift+M did not restore")
	}
	// Ctrl+Shift+W still closes the whole tab (with its panes).
	press(tt, ui.Ctrl|ui.Shift, ui.KeyW)
	if len(a.tabs) != 0 || len(a.groups) != 0 {
		t.Fatalf("Ctrl+Shift+W left %d tabs", len(a.tabs))
	}

	// The keys of the table are all distinct (no split key took a #23 key):
	// TestShortcutTableIsSafe walks the whole table; here the split ids are
	// checked to be there and to sit in their own group of the page.
	want := map[string]string{
		"pane:split_right": "Ctrl+Shift+\\",
		"pane:split_down":  "Ctrl+Shift+-",
		"pane:focus_left":  "Ctrl+Alt+Shift+Left",
		"pane:focus_right": "Ctrl+Alt+Shift+Right",
		"pane:focus_up":    "Ctrl+Alt+Shift+Up",
		"pane:focus_down":  "Ctrl+Alt+Shift+Down",
		"pane:close":       "Ctrl+Shift+X",
		"pane:zoom":        "Ctrl+Shift+M",
	}
	for id, keys := range want {
		if got := shortcutHint(id); got != keys {
			t.Fatalf("shortcutHint(%q) = %q, want %q", id, got, keys)
		}
	}
}

// TestAIContextAndTerminalInputTargetTheActivePane: the AI's context (host,
// screen) and its terminal tools (terminal_fill / terminal_exec) follow the
// active pane of a split (issue #26).
func TestAIContextAndTerminalInputTargetTheActivePane(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.aiEng = &ai.Engine{}
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, sh1, sh2 := splitLiveTab(t, a, "prod", "staging", splitLR)

	tgt := a.aiTerminalTarget()
	if tgt == nil || tgt.name != "staging" || tgt.host != p2.cmdHost {
		t.Fatalf("aiTerminalTarget = %+v, want the active pane (staging)", tgt)
	}
	cfg := &config.AIConfig{}
	cfg.Context.IncludeServerInfo = true
	if out := a.aiContextFor(cfg, nil); !strings.Contains(out, "alias: staging") {
		t.Fatalf("the AI context is not about the active pane: %q", out)
	}
	if host := a.completerPanelHost(); host != "staging" {
		t.Fatalf("completerPanelHost = %q, want staging", host)
	}
	// terminal_fill / terminal_exec write to the active pane's shell only.
	tgt.host.Send([]byte("z"))
	if got := sh2.writtenString(); got != "z" {
		t.Fatalf("the active pane's shell got %q", got)
	}
	if got := sh1.writtenString(); got != "" {
		t.Fatalf("the AI wrote to the other pane: %q", got)
	}

	// Make the other pane active: everything follows.
	if !a.setActivePane(g, p1) {
		t.Fatal("setActivePane failed")
	}
	tgt = a.aiTerminalTarget()
	if tgt == nil || tgt.name != "prod" || tgt.host != p1.cmdHost {
		t.Fatalf("aiTerminalTarget after the switch = %+v, want prod", tgt)
	}
	if out := a.aiContextFor(cfg, nil); !strings.Contains(out, "alias: prod") {
		t.Fatalf("the AI context did not follow the active pane: %q", out)
	}
	if host := a.completerPanelHost(); host != "prod" {
		t.Fatalf("completerPanelHost after the switch = %q, want prod", host)
	}
}

// TestTempHostStaysWhileAnyPaneUsesIt: two panes of one temporary connection
// keep its record alive until the last of them closes, and adoptTempSpec
// updates every pane of the host (issue #26).
func TestTempHostStaysWhileAnyPaneUsesIt(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()

	spec := tempSpecFor("ops", "127.0.0.1:1")
	alias, err := ag.RegisterTempHost("ops@127.0.0.1:1", spec)
	if err != nil {
		t.Fatal(err)
	}
	p1 := &terminalTab{id: 1, host: alias, label: alias, temp: spec, status: tabFailed, err: "boom",
		forwardPane: newForwardPane()}
	p2 := &terminalTab{id: 2, host: alias, label: alias, temp: spec, status: tabFailed, err: "boom",
		forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{p1}
	a.groups = nil
	a.activeTab = 0
	g := a.groupAt(0)
	if !g.split(p1, splitLR, p2) {
		t.Fatal("split failed")
	}
	a.setActivePane(g, p2)

	// One pane closes: the other still uses the record, so it stays.
	if !a.closePane(p2) {
		t.Fatal("closePane failed")
	}
	if ag.TempHostSpec(alias) == nil {
		t.Fatal("the record was forgotten while a pane still used it")
	}
	// adapt: adoptTempSpec reaches every pane of the host.
	spec2 := tempSpecFor("ops2", "127.0.0.1:2")
	if !g.split(p1, splitLR, p2) {
		t.Fatal("split back failed")
	}
	a.setActivePane(g, p2)
	a.adoptTempSpec(alias, spec2)
	for _, p := range g.panes() {
		if p.temp != spec2 {
			t.Fatalf("adoptTempSpec missed pane %d", p.id)
		}
		if p.temp == nil {
			t.Fatalf("pane %d lost its temp spec", p.id)
		}
	}
	// Closing the tab (the last pane) forgets the record.
	a.closeTab(0)
	if ag.TempHostSpec(alias) != nil {
		t.Fatal("the record stayed after the last pane closed")
	}
}

// TestRetryKeepsThePaneInItsPlace: retrying a failed pane dials it again where
// it stands — the leaf keeps its place in the split, the sibling is untouched,
// and the temporary connection's record is not forgotten on the way (issue #26).
func TestRetryKeepsThePaneInItsPlace(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, _, _ := splitLiveTab(t, a, "prod", "staging", splitLR)

	p2.status = tabFailed
	p2.err = "dial died"
	a.retryTab(p2)

	if got := g.panes(); len(got) != 2 || got[0] != p1 || got[1] != p2 {
		t.Fatalf("retry changed the tree: %v", got)
	}
	if g.active != p2 || a.activeTerminal() != p2 {
		t.Fatal("retry moved the keyboard")
	}
	if p2.term != nil || p2.shell != nil {
		t.Fatal("retry kept the old session")
	}
	if p2.status != tabConnecting || p2.err != tr("agent 未就绪") {
		t.Fatalf("after retry: status=%v err=%q, want a fresh dial", p2.status, p2.err)
	}
	if p1.closed || p1.term == nil {
		t.Fatal("retry touched the other pane")
	}
}

// TestSplitALocalPaneOpensAnotherLocalShell: a local shell pane splits into
// another local shell, not into an SSH session (issue #26).
func TestSplitALocalPaneOpensAnotherLocalShell(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	tb, _, _ := focusTab(t, a, 1, "本地终端", true)
	sh := localshell.Shell{Key: "nope", Label: "本地终端", Command: []string{"definitely-not-a-real-binary-xyz"}}
	tb.localShell = &sh
	a.tabs = []*terminalTab{tb}
	a.groups = nil
	a.activeTab = 0
	if !a.splitActivePane(splitLR) {
		t.Fatal("split of a local pane refused")
	}
	g := a.groupAt(0)
	panes := g.panes()
	if len(panes) != 2 {
		t.Fatalf("panes = %d, want 2", len(panes))
	}
	np := panes[1]
	if !np.isLocal() || np.localShell == nil || np.localShell == &sh {
		t.Fatalf("the new pane is not a local shell of its own: %+v", np.localShell)
	}
	if np.localShell.Key != sh.Key || np.host != tb.host {
		t.Fatalf("the new pane copied the wrong shell: %+v host=%q", np.localShell, np.host)
	}
	if np.shell != nil || np.cmds != nil {
		t.Fatal("a local pane got a remote session")
	}
	if g.active != np {
		t.Fatal("the new pane is not the active one")
	}
}

// TestSplitStateOnTheHeap: the split state stays off terminalTab, which keeps
// inside its size budget (perf_test.go); the split structures are small.
func TestSplitStateOnTheHeap(t *testing.T) {
	const limit = 1024
	if got := unsafe.Sizeof(terminalTab{}); got > limit {
		t.Fatalf("terminalTab grew to %d bytes (limit %d)", got, limit)
	}
	t.Logf("terminalTab=%d tabGroup=%d splitNode=%d",
		unsafe.Sizeof(terminalTab{}), unsafe.Sizeof(tabGroup{}), unsafe.Sizeof(splitNode{}))
	if got := unsafe.Sizeof(splitNode{}); got > 64 {
		t.Fatalf("splitNode is %d bytes, larger than it should be", got)
	}
	if got := unsafe.Sizeof(tabGroup{}); got > 48 {
		t.Fatalf("tabGroup is %d bytes, larger than it should be", got)
	}
}

// TestWindowSplitKeysWorkOverATextInput: the split keys are window shortcuts, so
// a focused text field does not eat them; and the table leaves the editor's own
// keys alone (Ctrl+Shift+Z is redo, Ctrl+C/V are copy/paste) (issue #26, S4).
func TestWindowSplitKeysWorkOverATextInput(t *testing.T) {
	for _, sc := range guiShortcutList {
		if sc.mods == ui.Ctrl|ui.Shift && (sc.key == ui.KeyZ || sc.key == ui.KeyC || sc.key == ui.KeyV) {
			t.Fatalf("%s (%s) would steal an edit command key", sc.keys, sc.id)
		}
	}
	a := readyApp(demoHosts...)
	p1, p2 := splitPane(1, "prod"), splitPane(2, "prod")
	g := newGroup(p1)
	if !g.split(p1, splitLR, p2) {
		t.Fatal("split failed")
	}
	a.tabs = []*terminalTab{p1}
	a.groups = []*tabGroup{g}
	a.activeTab = 0
	if !a.setActivePane(g, p2) {
		t.Fatal("setActivePane failed")
	}
	var input string
	tt := ui.NewTester(func(c *ui.Context) {
		a.shortcuts(c)
		ui.Column(c).Fill().Children(func() {
			ui.TextInput(c, &input).AutoFocus()
		})
	}, 600, 400)
	tt.Frame()
	tt.Type("hi")
	tt.Frame()
	if input != "hi" {
		t.Fatalf("the text input did not take the typing: %q", input)
	}
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if g.zoom == nil {
		t.Fatal("Ctrl+Shift+M did not reach the window shortcut while a text input was focused")
	}
	if input != "hi" {
		t.Fatalf("the input took the window key: %q", input)
	}
	// The toggle again puts the split back.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyM)
	if g.zoom != nil {
		t.Fatal("Ctrl+Shift+M did not restore the split")
	}
}
