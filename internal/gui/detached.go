package gui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Tearing a tab out into a window of its own.
//
// Any tab of the main window — a session or a page — can be dragged out. The
// drag itself is mygo's (ui.Drag / ui.Drop, the same one that reorders the
// tabs); what decides a tear-off is ui.DragMissed: a value let go over no
// element taking it reports where it was let go in the window's coordinates,
// and mygo's own doc names this case ("outside the window when it was let go
// past its edge, as to tear a tab out into a window of its own", ui/dragdrop.go).
//
// That the pointer's moves and its release still reach us out there is the
// platform's doing, and I checked it rather than assumed it: on Windows the
// surface takes the mouse capture on a button down (SetCapture in
// internal/windows/surface.go, released on the up), so WM_MOUSEMOVE and
// WM_LBUTTONUP keep coming to our window with client coordinates outside its
// rectangle — negative, or past its size. A release inside the window (over
// the page, say) is a missed drop too, but its point is inside: that is a drag
// that dropped nothing, and the tab stays where it is. Only a point outside
// the main window tears the tab out.
//
// What a torn-out window does not do (known boundaries, not bugs):
//   - There is no way back: a detached tab cannot be dragged into the main
//     window to merge again. Closing its window closes the session (or drops
//     the page tab); opening the page again from the menu opens a new tab.
//   - A detached session window shows that tab's terminal only — the main
//     window's split panes and its toolbar (files / forwards / monitor /
//     containers) are not offered there. The tab carries its active pane: the
//     other panes of a split close with the tab it left.
//   - activeTerminal(), and everything the main window keys on its own tabs
//     (Ctrl+Tab, Ctrl+Alt+N, F5, the toolbar, syncTitle), do not see a
//     detached session: it is no longer one of a.tabs.
//   - A page keeps its state on the App (clusterSt, ops, settingsTab, …), so a
//     detached page is the same page in another window; closing that window
//     only drops the tab.

// detachedWindow is one tab torn out of the main window: exactly one tab, a
// session or a page, in a window of its own.
type detachedWindow struct {
	win  *mygo.Window // nil in a headless test (the seam returned none)
	tab  *terminalTab // the session it holds; nil for a page
	page string       // the page id it holds; "" for a session
	done bool         // its close has been handled once
}

// The sizes a torn-out window opens with: a session takes the main window's
// default size, a page the 980×680 the cluster window used.
const (
	detachedPageW = 980
	detachedPageH = 680
	detachedMinW  = 560
	detachedMinH  = 420
)

// title is what the torn-out window is called: the tab's own name, in the
// main window's title form.
func (d *detachedWindow) title() string {
	if d.tab != nil {
		return "hufu-ssh — " + d.tab.host
	}
	return "hufu-ssh — " + pageTitle(d.page)
}

// tearOff is a tab dragged out of the main window, waiting for the tab row to
// finish building so the tabs are not cut out from under it.
type tearOff struct {
	tabID int      // the group id of a session tab; 0 for a page
	page  string   // the page id; "" for a session
	at    ui.Point // where it was let go, in the main window's coordinates
}

// outsideWindow reports whether p is past the main window's content edge.
func outsideWindow(c *ui.Context, p ui.Point) bool {
	w, h := c.Size()
	if w <= 0 || h <= 0 {
		return false
	}
	return p.X < 0 || p.Y < 0 || p.X > w || p.Y > h
}

// tearOffSession moves the session tab at i out into a window of its own. The
// tab leaves a.tabs and a.groups (the activeTab is corrected as closeTab
// corrects it); the pane itself moves to the new window rather than closing.
func (a *App) tearOffSession(i int, at ui.Point) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	a.syncGroups()
	tb := a.tabs[i]
	g := a.groupAt(i)
	// The new window takes the tab's active pane; the other panes of a split
	// belonged to the tab that is gone, so they close with it.
	var others []*terminalTab
	if g != nil {
		for _, p := range g.panes() {
			if p != tb {
				others = append(others, p)
			}
		}
	}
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
	d := &detachedWindow{tab: tb}
	a.detached = append(a.detached, d)
	for _, p := range others {
		a.closePaneResources(p)
	}
	a.openDetachedWindow(d, at, defaultWidth, defaultHeight)
	a.askTerminalFocus()
	a.invalidate()
}

// tearOffPage moves a page tab out into a window of its own. The page's state
// stays on the App: the new window renders the same page.
func (a *App) tearOffPage(id string, at ui.Point) {
	idx := a.pageIndex(id)
	if idx < 0 {
		return
	}
	a.pages = append(a.pages[:idx], a.pages[idx+1:]...)
	if a.activePage == id {
		a.activePage = ""
		a.askTerminalFocus()
	}
	if id == pageHelp {
		// The web view belongs to the main window, so a torn-out help page
		// shows the native text view instead (helpDetach).
		a.helpDetach()
	}
	d := &detachedWindow{page: id}
	a.detached = append(a.detached, d)
	a.openDetachedWindow(d, at, detachedPageW, detachedPageH)
	a.invalidate()
}

// openDetachedWindow creates the window a torn-out tab lives in. The seam is
// a.newWindowFn (nil → mygo.NewWindow): a headless test hands in its own and
// gets nil back, which leaves the record in a.detached without a window.
func (a *App) openDetachedWindow(d *detachedWindow, at ui.Point, w, h int) {
	newWin := a.newWindowFn
	if newWin == nil {
		newWin = mygo.NewWindow
	}
	opts := mygo.WindowOptions{
		Title:     d.title(),
		Width:     w,
		Height:    h,
		MinWidth:  detachedMinW,
		MinHeight: detachedMinH,
		X:         a.detachX(at),
		Y:         a.detachY(at),
		Content:   ui.View(func(c *ui.Context) { a.detachedWindowView(c, d) }),
	}
	win := newWin(opts)
	if win == nil {
		return // headless: the test seam made no window
	}
	d.win = win
	setWindowIcon(win)
	win.OnClosed(func() { a.detachedClosed(d) })
	win.Focus()
}

// detachX / detachY put the new window near the pointer, so it appears where
// the tab was let go. The pointer arrives in the main window's coordinates;
// the main window's own corner turns that into the screen.
func (a *App) detachX(at ui.Point) int {
	x := int(at.X) - 60
	if mw := a.window(); mw != nil {
		if wx, _ := mw.Position(); wx > 0 {
			x += wx
		}
	}
	return max(x, 0)
}

func (a *App) detachY(at ui.Point) int {
	y := int(at.Y) - 16
	if mw := a.window(); mw != nil {
		if _, wy := mw.Position(); wy > 0 {
			y += wy
		}
	}
	return max(y, 0)
}

// detachedWindowView is a torn-out tab's window: a small header (the tab's
// name and a ✕ that closes the window) over the one thing the window holds —
// the session's terminal, or the page itself.
func (a *App) detachedWindowView(c *ui.Context, d *detachedWindow) {
	t := a.applyTheme(c)
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		ui.Row(c).FillWidth().Height(controlH+6).Padding(0, gapWide).Gap(gapSmall).
			AlignItems(ui.Center).Children(func() {
			ui.Text(c, d.tabTitle()).FontSize(fontBody).Bold().Grow(1).SingleLine().
				Tooltip(d.tabTitle())
			label := tr("关闭窗口")
			btn := ui.ButtonBase(c.Key("detached:close")).Label(label).Tooltip(label).
				Width(22).Height(22).Radius(3)
			btn.Children(func() {
				ui.Icon(c, icon("x")).Size(10, 10).TextColor(t.TextMuted)
			})
			if btn.Hovered() {
				btn.Background(t.SurfacePressed)
			}
			if btn.Clicked() {
				a.closeDetachedWindow(d)
			}
		})
		ui.Divider(c)
		switch {
		case d.tab != nil:
			a.detachedSessionView(c, t, d.tab)
		case d.page != "":
			ui.Column(c.Key("detached:page")).Grow(1).FillWidth().Children(func() {
				a.pageView(c, t, d.page)
			})
		}
	})
}

// tabTitle is the tab's own name without the window prefix: what the header
// line shows.
func (d *detachedWindow) tabTitle() string {
	if d.tab != nil {
		return d.tab.host
	}
	return pageTitle(d.page)
}

// detachedSessionView is a torn-out session's body: the terminal itself, with
// the keyboard, and nothing of the main window's pane chrome around it.
func (a *App) detachedSessionView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	switch {
	case tb.term != nil:
		ui.Column(c.Key("detached:term")).Grow(1).FillWidth().Children(func() {
			terminal.View(c.Key("term"), tb.term).Grow(1).FillWidth().AutoFocus()
		})
	case tb.err != "":
		a.connectFailureView(c, t, tb)
	default:
		ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, tr("正在连接 ")+tb.host+" …").FontSize(fontBody).TextColor(t.TextMuted)
		})
	}
}

// closeDetachedWindow closes a torn-out tab's window, as its ✕ does: the
// window closes, and the tab goes with it.
func (a *App) closeDetachedWindow(d *detachedWindow) {
	if d.win != nil {
		d.win.Close() // OnClosed → detachedClosed
		return
	}
	a.detachedClosed(d)
}

// detachedClosed is a torn-out window that is gone: a session closes through
// the same resource release a main-window tab's close uses, a page is only
// dropped (its state lives on the App) — and when that window was the last
// place the page was shown, the page's own cleanup runs, as closing its tab
// runs it (pageClosed: the cluster page cancels its read and run in flight, the
// settings page drops the half-typed master password, the help page destroys
// its web view, …).
func (a *App) detachedClosed(d *detachedWindow) {
	if d.done {
		return
	}
	d.done = true
	kept := a.detached[:0]
	for _, x := range a.detached {
		if x != d {
			kept = append(kept, x)
		}
	}
	a.detached = kept
	if d.tab != nil {
		a.closePaneResources(d.tab)
	}
	if d.page != "" && !a.pageShown(d.page) {
		a.pageClosed(d.page)
	}
	a.invalidate()
}

// closeDetachedAll closes every torn-out window. The main window is going
// away (the app is quitting), so the windows torn out of it go with it.
func (a *App) closeDetachedAll() {
	for _, d := range append([]*detachedWindow(nil), a.detached...) {
		a.closeDetachedWindow(d)
	}
}

// invalidateDetached repaints every torn-out window (a theme change, say).
func (a *App) invalidateDetached() {
	for _, d := range a.detached {
		if d.win != nil {
			d.win.Invalidate()
		}
	}
}
