package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Any tab of the main window — a session or a page — can be dragged past the
// window's edge and let go there: the tab leaves the strip and arrives in a
// window of its own (detached.go). Headless there is no window to make, so the
// tests hand in a seam (a.newWindowFn) that records what the app asked for.

// windowSpy stands in for mygo.NewWindow: it records the options the app asks
// for and makes no window.
type windowSpy struct{ opts []mygo.WindowOptions }

func (s *windowSpy) newWindow(o mygo.WindowOptions) *mygo.Window {
	s.opts = append(s.opts, o)
	return nil
}

// dragOut presses (fx, fy), drags to (tx, ty) in four steps and lets go there,
// as a person drags a tab out of the window.
func dragOut(tt *ui.Tester, fx, fy, tx, ty float32) {
	tt.Press(fx, fy)
	for k := 1; k <= 4; k++ {
		f := float32(k) / 4
		tt.Move(fx+(tx-fx)*f, fy+(ty-fy)*f)
	}
	tt.Release(tx, ty)
	tt.Frame()
}

// TestTearOffSessionTab: a session tab dragged past the window's edge becomes a
// window of its own: the window is asked for with the tab's name, the tab
// leaves a.tabs (the tabs behind it close up, the activeTab is corrected), and
// the app remembers the window in a.detached.
func TestTearOffSessionTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}, {id: 2, host: "staging"}}
	a.groups = []*tabGroup{newGroup(a.tabs[0]), newGroup(a.tabs[1])}
	a.activeTab = 0
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tab, ok := tt.Find("切换到 prod")
	if !ok {
		t.Fatalf("the prod tab is not on the strip: %v", tt.Texts())
	}
	dragOut(tt, tab.X+tab.W/2, tab.Y+tab.H/2, 1040, tab.Y+tab.H/2)

	if len(spy.opts) != 1 {
		t.Fatalf("dragging a tab past the edge made %d windows, want 1", len(spy.opts))
	}
	o := spy.opts[0]
	if o.Title != "hufu-ssh — prod" {
		t.Errorf("the torn-out window is called %q, want %q", o.Title, "hufu-ssh — prod")
	}
	if o.Width != defaultWidth || o.Height != defaultHeight {
		t.Errorf("a session window opened %dx%d, want the main window's default %dx%d",
			o.Width, o.Height, defaultWidth, defaultHeight)
	}
	if o.X < 0 || o.Y < 0 {
		t.Errorf("the window opened at %d,%d, not near the pointer", o.X, o.Y)
	}
	if o.Content == nil {
		t.Error("the torn-out window has no content")
	}
	if len(a.tabs) != 1 || a.tabs[0].host != "staging" {
		t.Fatalf("a.tabs after the tear-off is %v, want only staging", a.tabs)
	}
	if len(a.groups) != 1 {
		t.Fatalf("a.groups did not lose the tab: %d", len(a.groups))
	}
	if a.activeTab != -1 {
		t.Errorf("activeTab is %d after the tab in front left, want -1 (home)", a.activeTab)
	}
	if len(a.detached) != 1 || a.detached[0].tab == nil || a.detached[0].tab.host != "prod" {
		t.Fatalf("a.detached is %+v, want the prod tab", a.detached)
	}
	if a.detached[0].win != nil {
		t.Error("the headless seam returned nil, so the record must have no window")
	}
	// The strip lost the tab: it left with its window.
	tt.Frame()
	if _, ok := tt.Find("切换到 prod"); ok {
		t.Fatalf("the torn-out tab is still on the strip: %v", tt.Texts())
	}
}

// TestTearOffPageTab: a page tab dragged out becomes a window too, and the
// page's state stays on the App — the window draws the same page.
func TestTearOffPageTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.settingsTab = "language"
	a.openSettings()
	a.openServers() // two pages: settings, servers (servers in front)
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tab, ok := tt.Find("切换到 设置")
	if !ok {
		t.Fatalf("the 设置 page tab is not on the strip: %v", tt.Texts())
	}
	dragOut(tt, tab.X+tab.W/2, tab.Y+tab.H/2, -30, tab.Y+tab.H/2)

	if len(spy.opts) != 1 {
		t.Fatalf("dragging a page tab past the edge made %d windows, want 1", len(spy.opts))
	}
	o := spy.opts[0]
	if o.Title != "hufu-ssh — 设置" {
		t.Errorf("the torn-out page window is called %q, want %q", o.Title, "hufu-ssh — 设置")
	}
	if o.Width != detachedPageW || o.Height != detachedPageH {
		t.Errorf("a page window opened %dx%d, want %dx%d", o.Width, o.Height, detachedPageW, detachedPageH)
	}
	if len(a.pages) != 1 || a.pages[0] != pageServers {
		t.Fatalf("a.pages after the tear-off is %v, want only servers", a.pages)
	}
	if a.activePage != pageServers {
		t.Fatalf("the page in front is %q; the torn-off page was not in front", a.activePage)
	}
	if len(a.detached) != 1 || a.detached[0].page != pageSettings {
		t.Fatalf("a.detached is %+v, want the settings page", a.detached)
	}

	// The window's view draws the page that was torn out.
	d := a.detached[0]
	dt := ui.NewTester(func(c *ui.Context) { a.detachedWindowView(c, d) }, 900, 620)
	dt.Frame()
	for _, want := range []string{"设置", "关闭窗口", "界面语言"} {
		if !dt.HasText(want) {
			t.Errorf("the torn-out settings window is missing %q: %v", want, dt.Texts())
		}
	}
}

// TestTearOffActivePageClearsTheFront: tearing off the page that is in front
// leaves the session side showing, as closing its tab does.
func TestTearOffActivePageClearsTheFront(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openSettings()
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tab, ok := tt.Find("切换到 设置")
	if !ok {
		t.Fatalf("the 设置 page tab is not on the strip: %v", tt.Texts())
	}
	dragOut(tt, tab.X+tab.W/2, tab.Y+tab.H/2, 1040, tab.Y+tab.H/2)
	if len(spy.opts) != 1 {
		t.Fatalf("made %d windows, want 1", len(spy.opts))
	}
	if a.activePage != "" {
		t.Fatalf("the torn-off page is still in front: active=%q", a.activePage)
	}
	if len(a.pages) != 0 {
		t.Fatalf("the page tab is still on the strip: %v", a.pages)
	}
	tt.Frame()
	if tt.HasText("窗口外观") {
		t.Fatalf("the torn-off page is still what the main window shows: %v", tt.Texts())
	}
}

// TestTabDroppedInsideTheWindowStaysPut: a drag let go over the window's own
// content is a missed drop too, but its point is inside — nothing is torn out.
func TestTabDroppedInsideTheWindowStaysPut(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}, {id: 2, host: "staging"}}
	a.groups = []*tabGroup{newGroup(a.tabs[0]), newGroup(a.tabs[1])}
	a.activeTab = 0
	a.openSettings()
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tab, ok := tt.Find("切换到 prod")
	if !ok {
		t.Fatalf("the prod tab is not on the strip: %v", tt.Texts())
	}
	dragOut(tt, tab.X+tab.W/2, tab.Y+tab.H/2, 500, 400)
	if len(spy.opts) != 0 {
		t.Fatalf("a tab dropped inside the window made %d windows", len(spy.opts))
	}
	if len(a.tabs) != 2 {
		t.Fatalf("a tab dropped inside the window left the strip: %v", a.tabs)
	}
	if len(a.detached) != 0 {
		t.Fatalf("a tab dropped inside the window was torn out: %+v", a.detached)
	}
	if len(a.pages) != 1 {
		t.Fatalf("the page tab was touched: %v", a.pages)
	}
}

// TestTearOffSessionClosesTheOtherSplitPanes: a torn-out tab carries its active
// pane; the other panes of a split belonged to the tab that left, so they close.
func TestTearOffSessionClosesTheOtherSplitPanes(t *testing.T) {
	a := readyApp(demoHosts...)
	tb1 := &terminalTab{id: 1, host: "prod"}
	tb2 := &terminalTab{id: 2, host: "staging"}
	g := newGroup(tb1)
	g.root = &splitNode{dir: splitLR, share: 50,
		first:  &splitNode{leaf: tb1},
		second: &splitNode{leaf: tb2}}
	g.active = tb1
	a.tabs = []*terminalTab{tb1}
	a.groups = []*tabGroup{g}
	a.activeTab = 0
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	a.tearOffSession(0, ui.Point{X: 900, Y: 300})
	if len(spy.opts) != 1 {
		t.Fatalf("made %d windows, want 1", len(spy.opts))
	}
	if tb1.closed {
		t.Fatal("the torn-out pane was closed")
	}
	if !tb2.closed {
		t.Fatal("the other pane of the split was left behind open")
	}
	if len(a.detached) != 1 || a.detached[0].tab != tb1 {
		t.Fatalf("the detached window does not hold the active pane: %+v", a.detached)
	}
}

// TestClosingDetachedPageRunsItsCleanup: the page a torn-out window held runs
// the same cleanup closing its tab runs — the server page cancels the cluster
// read and run in flight, the settings page drops the half-typed master
// password.
func TestClosingDetachedPageRunsItsCleanup(t *testing.T) {
	// 服务器 (where the clusters live): the read and the run in flight belong
	// to the page being gone.
	a := readyApp(demoHosts...)
	a.newWindowFn = (&windowSpy{}).newWindow
	a.pages = []string{pageServers}
	st := a.ensureCluster()
	st.open = true
	st.loading = true
	st.loadedFor = "alpha"
	st.runRunning = true
	st.runTotal = 3
	cancels := 0
	st.cancel = func() { cancels++ }
	st.runCancel = func() { cancels++ }
	readJob, runJob := st.job, st.runJob

	a.tearOffPage(pageServers, ui.Point{X: 1200, Y: 100})
	if cancels != 0 {
		t.Fatalf("tearing the 服务器 page off ran its cleanup early: %d cancels", cancels)
	}
	a.closeDetachedWindow(a.detached[0])
	if cancels != 2 {
		t.Fatalf("closing the torn-out 服务器 window cancelled %d reads/runs, want 2 (one each)", cancels)
	}
	if st.open || st.loading {
		t.Fatalf("the 服务器 page is still open/loading after its window closed: open=%v loading=%v", st.open, st.loading)
	}
	if st.job != readJob+1 || st.runJob != runJob+1 {
		t.Fatalf("the in-flight read/run were not invalidated: job %d→%d, runJob %d→%d", readJob, st.job, runJob, st.runJob)
	}
	if st.runRunning || st.runCancelling {
		t.Fatalf("the run is still marked running: running=%v cancelling=%v", st.runRunning, st.runCancelling)
	}
	if st.cancel != nil || st.runCancel != nil {
		t.Fatal("the cancelled read/run kept its cancel func")
	}

	// 设置: a half-typed master password does not linger after the window closed.
	b := readyApp(demoHosts...)
	b.newWindowFn = (&windowSpy{}).newWindow
	b.pages = []string{pageSettings}
	b.settingsTab = "security"
	b.passwdOld, b.passwdNew, b.passwdAgain = "old-secret", "new-secret", "new-secret"
	b.tearOffPage(pageSettings, ui.Point{X: 1200, Y: 100})
	if b.passwdOld != "old-secret" {
		t.Fatalf("tearing the 设置 page off cleared the form: %q", b.passwdOld)
	}
	b.closeDetachedWindow(b.detached[0])
	if b.passwdOld != "" || b.passwdNew != "" || b.passwdAgain != "" {
		t.Fatalf("closing the torn-out 设置 window left the master password fields: %q %q %q",
			b.passwdOld, b.passwdNew, b.passwdAgain)
	}
	if b.settingsTab != "security" {
		t.Fatalf("the page's own state (the tab it was on) was lost: %q", b.settingsTab)
	}
}

// TestClosingOneViewOfAPageKeepsTheOtherAlive: a page can be in two places at
// once (torn out, then opened again from the menu). Its cleanup runs when the
// last of them goes, not when one of them does.
func TestClosingOneViewOfAPageKeepsTheOtherAlive(t *testing.T) {
	a := readyApp(demoHosts...)
	a.newWindowFn = (&windowSpy{}).newWindow
	a.openSettings()
	a.tearOffPage(pageSettings, ui.Point{X: 1200, Y: 100})
	a.openSettings() // the same page again, on the strip: the torn-out window still shows it
	if !a.pageOpen(pageSettings) || len(a.detached) != 1 {
		t.Fatalf("the page is not shown in both places: pages=%v detached=%d", a.pages, len(a.detached))
	}
	a.passwdOld = "typed"
	a.closeDetachedWindow(a.detached[0])
	if a.passwdOld != "typed" {
		t.Fatal("closing the torn-out window cleared the state of the page the tab still shows")
	}
	a.closePage(pageSettings)
	if a.passwdOld != "" {
		t.Fatal("closing the page tab (the last view) did not run the page's cleanup")
	}

	// The other way round: the tab goes first, the torn-out window still shows it.
	b := readyApp(demoHosts...)
	b.newWindowFn = (&windowSpy{}).newWindow
	b.openSettings()
	b.tearOffPage(pageSettings, ui.Point{X: 1200, Y: 100})
	b.openSettings()
	b.passwdOld = "typed"
	b.closePage(pageSettings)
	if b.passwdOld != "typed" {
		t.Fatal("closing the page tab cleared the state while a torn-out window still shows the page")
	}
	b.closeDetachedWindow(b.detached[0])
	if b.passwdOld != "" {
		t.Fatal("closing the torn-out window (the last view) did not run the page's cleanup")
	}
}

// TestDetachedSessionWindowView: a torn-out session's window shows the header
// with the tab's name and the session's terminal body; its ✕ closes the window
// and closes the session with it.
func TestDetachedSessionWindowView(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 7, host: "prod"}
	a.tabs = []*terminalTab{tb}
	a.groups = []*tabGroup{newGroup(tb)}
	d := &detachedWindow{tab: tb}
	a.detached = append(a.detached, d)

	dt := ui.NewTester(func(c *ui.Context) { a.detachedWindowView(c, d) }, 800, 500)
	dt.Frame()
	for _, want := range []string{"prod", "关闭窗口", "正在连接 prod …"} {
		if !dt.HasText(want) {
			t.Errorf("the torn-out session window is missing %q: %v", want, dt.Texts())
		}
	}
	if err := dt.Click("关闭窗口"); err != nil {
		t.Fatalf("click the detached window's ✕: %v", err)
	}
	dt.Frame()
	if len(a.detached) != 0 {
		t.Fatalf("closing the window left the detached record: %+v", a.detached)
	}
	if !tb.closed {
		t.Fatal("closing a torn-out session's window did not close the session")
	}
}

// TestClosingDetachedPageWindowDropsTheTab: closing a torn-out page's window
// drops the tab and loses nothing else — the page's state stays on the App, and
// the page does not come back to the strip.
func TestClosingDetachedPageWindowDropsTheTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.pages = []string{pageServers, pageSettings}
	a.activePage = pageServers
	a.settingsTab = "language"
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	a.tearOffPage(pageSettings, ui.Point{X: 1100, Y: 200})
	if len(a.detached) != 1 {
		t.Fatalf("the page was not torn out: %+v", a.detached)
	}
	d := a.detached[0]
	dt := ui.NewTester(func(c *ui.Context) { a.detachedWindowView(c, d) }, 900, 620)
	dt.Frame()
	if !dt.HasText("界面语言") {
		t.Fatalf("the torn-out settings window does not show the settings page: %v", dt.Texts())
	}
	if err := dt.Click("关闭窗口"); err != nil {
		t.Fatalf("click the detached window's ✕: %v", err)
	}
	dt.Frame()
	if len(a.detached) != 0 {
		t.Fatalf("the closed window is still recorded: %+v", a.detached)
	}
	if a.pageOpen(pageSettings) {
		t.Fatalf("closing the torn-out window put the page back on the strip: %v", a.pages)
	}
	if a.activePage != pageServers {
		t.Fatalf("closing another page's window changed the page in front: active=%q", a.activePage)
	}
	if a.settingsTab != "language" {
		t.Fatalf("the page's own state was lost: settingsTab=%q", a.settingsTab)
	}
	// Opening it again from the menu shows the same page, on the strip.
	a.openSettings()
	if a.activePage != pageSettings || !a.pageOpen(pageSettings) {
		t.Fatalf("re-opening the page after its window closed: active=%q pages=%v", a.activePage, a.pages)
	}
}

// TestCloseDetachedWindowWithNoWindow: a detached record whose window is gone
// (headless, or a seam that made none) closes through the same path: the
// session's resources are released and the record is forgotten, once.
func TestCloseDetachedWindowWithNoWindow(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 3, host: "prod"}
	a.tabs = []*terminalTab{tb}
	a.groups = []*tabGroup{newGroup(tb)}
	d := &detachedWindow{tab: tb}
	a.detached = append(a.detached, d)

	a.closeDetachedWindow(d)
	a.closeDetachedWindow(d) // twice is harmless
	if len(a.detached) != 0 {
		t.Fatalf("the detached record survived its close: %+v", a.detached)
	}
	if !tb.closed {
		t.Fatal("the session was not closed")
	}
}

// TestCloseDetachedAllClosesEveryWindow: the main window going away takes the
// windows torn out of it with it.
func TestCloseDetachedAllClosesEveryWindow(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 4, host: "prod"}
	a.tabs = []*terminalTab{tb}
	a.groups = []*tabGroup{newGroup(tb)}
	d1 := &detachedWindow{tab: tb}
	d2 := &detachedWindow{page: pageSettings}
	a.detached = append(a.detached, d1, d2)

	a.closeDetachedAll()
	if len(a.detached) != 0 {
		t.Fatalf("windows torn out of the main window outlived it: %+v", a.detached)
	}
	if !tb.closed {
		t.Fatal("the torn-out session was not closed with the main window")
	}
}
