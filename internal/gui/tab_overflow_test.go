package gui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// overflowTabs builds an app with n sessions called host-01 … host-NN (the first
// tab is the active one).
func overflowTabs(n int) *App {
	a := readyApp(demoHosts...)
	for i := 1; i <= n; i++ {
		host := fmt.Sprintf("host-%02d", i)
		a.tabs = append(a.tabs, &terminalTab{id: i, host: host, label: host, forwardPane: newForwardPane()})
	}
	a.activeTab = 0
	return a
}

func tabHost(i int) string { return fmt.Sprintf("host-%02d", i+1) }

// TestTabRowCompressesBeforeOverflowing is issue #33's first two points, at the
// widths the issue names with 10 and 20 tabs: tabs shrink inside [min,max], the
// row only overflows when even the narrowest does not fit; every visible tab
// (and always the active one) stays inside the window, and the overflow
// controls show up only when the row overflows.
func TestTabRowCompressesBeforeOverflowing(t *testing.T) {
	cases := []struct {
		w, n     int
		overflow bool
	}{
		{1200, 10, false},
		{900, 10, false},
		{600, 10, true},
		{1200, 20, true},
		{900, 20, true},
		{600, 20, true},
		{1600, 10, false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%dpx_%dtabs", tc.w, tc.n), func(t *testing.T) {
			a := overflowTabs(tc.n)
			tt := ui.NewTester(a.view, tc.w, 700)
			tt.Frame()
			l := a.tabRow
			if l.overflow != tc.overflow {
				t.Fatalf("overflow = %v, want %v (tabW=%.1f viewport=%.1f content=%.1f)", l.overflow, tc.overflow, l.tabW, l.viewportW, l.contentW)
			}
			if l.tabW < tabMinW || l.tabW > tabMaxW {
				t.Fatalf("tab width %.1f outside [%.0f, %.0f]", l.tabW, tabMinW, tabMaxW)
			}
			visible, full := 0, 0
			for i := 0; i < tc.n; i++ {
				r, ok := tt.Find("切换到 " + tabHost(i))
				if !ok {
					continue
				}
				// A tab at the edge of the viewport is clipped by the scroll
				// container (its label rect is the visible part, possibly
				// empty): it is never wider than a tab and never sticks out of
				// the window.
				if r.W > tabMaxW+0.5 {
					t.Fatalf("tab %d is %.1f wide, want at most %.0f", i+1, r.W, tabMaxW)
				}
				if r.W <= 0 {
					continue
				}
				visible++
				if r.W >= tabMinW-0.5 {
					full++
				}
				if r.X < -0.5 || r.X+r.W > float32(tc.w)+0.5 {
					t.Fatalf("tab %d at x=%.1f..%.1f sticks out of the %d px window", i+1, r.X, r.X+r.W, tc.w)
				}
				if !tc.overflow && (r.W < l.tabW-0.5 || r.W > l.tabW+0.5) {
					t.Fatalf("tab %d is %.1f wide in a row that fits, want %.1f (every tab the same width)", i+1, r.W, l.tabW)
				}
			}
			if tc.overflow {
				if visible >= tc.n {
					t.Fatalf("overflowing row shows all %d tabs", tc.n)
				}
				if full < 4 {
					t.Fatalf("only %d tabs fully visible at %d px", full, tc.w)
				}
				for _, want := range []string{"向左滚动标签", "向右滚动标签", "全部标签"} {
					if _, ok := tt.Find(want); !ok {
						t.Fatalf("overflowing row has no %q: %v", want, tt.Texts())
					}
				}
			} else {
				if visible != tc.n {
					t.Fatalf("%d of %d tabs visible although the row fits", visible, tc.n)
				}
				for _, bad := range []string{"向左滚动标签", "向右滚动标签", "全部标签"} {
					if _, ok := tt.Find(bad); ok {
						t.Fatalf("a row that fits shows %q", bad)
					}
				}
			}
			// The active tab (the first one) is always in the window.
			r, ok := tt.Find("切换到 " + tabHost(0))
			if !ok || r.X < -0.5 || r.X+r.W > float32(tc.w)+0.5 {
				t.Fatalf("the active tab is not visible: ok=%v rect=%+v", ok, r)
			}
		})
	}
}

// activeVisible fails unless tab i is on screen and inside the window.
func activeVisible(t *testing.T, tt *ui.Tester, a *App, i, width int) {
	t.Helper()
	if a.activeTab != i {
		t.Fatalf("activeTab = %d, want %d", a.activeTab, i)
	}
	r, ok := tt.Find("切换到 " + tabHost(i))
	if !ok {
		t.Fatalf("the active tab %d is not on screen: %v", i+1, tt.Texts())
	}
	if r.X < -0.5 || r.X+r.W > float32(width)+0.5 {
		t.Fatalf("the active tab %d at x=%.1f..%.1f is outside the %d px window", i+1, r.X, r.X+r.W, width)
	}
}

// TestTabRowOverflowWithPageTabs: the page tabs share the row with the
// sessions. The layout counts both, the row overflows when even the narrowest
// tab cannot hold them all, the page tab in front is scrolled into view, and
// the all-tabs menu lists the pages too.
func TestTabRowOverflowWithPageTabs(t *testing.T) {
	const width = 900
	a := overflowTabs(10)
	a.pages = []string{pageSettings, pageServers, pageOps, pageActivity, pageCompleter, pageHelp}
	a.activePage = pageHelp // the last tab of the row
	tt := ui.NewTester(a.view, width, 700)
	tt.Frame()

	l := a.tabRow
	n := len(a.tabs) + len(a.pages)
	if !l.overflow {
		t.Fatalf("10 sessions and 6 pages do not overflow at %d px (tabW=%.1f)", width, l.tabW)
	}
	if l.tabW < tabMinW || l.tabW > tabMaxW {
		t.Fatalf("tab width %.1f outside [%.0f, %.0f]", l.tabW, tabMinW, tabMaxW)
	}
	if want := float32(n)*l.tabW + tabNewW + float32(n)*tabGap; l.contentW-want > 0.01 || want-l.contentW > 0.01 {
		t.Fatalf("contentW %.2f does not count the %d sessions and %d pages (want %.2f)",
			l.contentW, len(a.tabs), len(a.pages), want)
	}
	// The page tab in front is the last one: the row scrolled to its end to
	// show it.
	if a.tabScroll.X <= 0 {
		t.Fatalf("the row did not scroll to show the active page tab: scroll=%.1f", a.tabScroll.X)
	}
	r, ok := tt.Find("切换到 " + pageTitle(pageHelp))
	if !ok || r.W <= 0 || r.X < -0.5 || r.X+r.W > width+0.5 {
		t.Fatalf("the active page tab is not on screen: ok=%v rect=%+v scroll=%.1f", ok, r, a.tabScroll.X)
	}
	// No page tab draws wider than a tab.
	for _, id := range a.pages {
		rr, ok := tt.Find("切换到 " + pageTitle(id))
		if !ok || rr.W <= 0 {
			continue
		}
		if rr.W > tabMaxW+0.5 {
			t.Errorf("the %s page tab is %.1f wide, want at most %.0f", id, rr.W, tabMaxW)
		}
	}
	// The overflow controls are the ones an overflowing row shows.
	for _, want := range []string{"向左滚动标签", "向右滚动标签", "全部标签"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("overflowing row with page tabs has no %q: %v", want, tt.Texts())
		}
	}
	// The all-tabs menu carries every session and every page.
	if err := tt.Click("全部标签"); err != nil {
		t.Fatalf("open the all-tabs menu: %v", err)
	}
	tt.Frame()
	items := tt.Menu()
	for _, want := range []string{"● " + tabHost(0), pageTitle(pageSettings), pageTitle(pageOps), pageTitle(pageHelp)} {
		found := false
		for _, it := range items {
			if it == want {
				found = true
			}
		}
		if !found {
			t.Errorf("the all-tabs menu is missing %q: %v", want, items)
		}
	}
}

// TestTabRowActiveAlwaysVisible is issue #33's third point: switching tabs
// (the Ctrl+Alt+N shortcut, a click, setting the active tab), opening and
// closing a tab, and resizing the window all leave the active tab on screen.
func TestTabRowActiveAlwaysVisible(t *testing.T) {
	const width = 900
	a := overflowTabs(20)
	tt := ui.NewTester(a.view, width, 700)
	tt.Frame()
	activeVisible(t, tt, a, 0, width)

	// Ctrl+Alt+9 switches to the ninth tab, which must come into view.
	tt.Key(ui.Ctrl|ui.Alt, ui.Key9)
	tt.Frame()
	activeVisible(t, tt, a, 8, width)

	// A tab far down the row (as a click or a cycle would leave it).
	a.activeTab = 18
	a.askTerminalFocus()
	tt.Frame()
	activeVisible(t, tt, a, 18, width)

	// A new tab opens at the end and is the active one.
	a.addTab(&terminalTab{id: 99, host: "host-99", label: "host-99", forwardPane: newForwardPane()})
	a.activeTab = len(a.tabs) - 1
	tt.Frame()
	if a.activeTab != 20 {
		t.Fatalf("activeTab = %d, want the new tab", a.activeTab)
	}
	r, ok := tt.Find("切换到 host-99")
	if !ok || r.X < -0.5 || r.X+r.W > float32(width)+0.5 {
		t.Fatalf("the new tab is not on screen: ok=%v rect=%+v", ok, r)
	}

	// Closing it brings the tab before it forward, still in the window.
	a.closeTab(20)
	tt.Frame()
	activeVisible(t, tt, a, 19, width)

	// A wider window fits more tabs and recomputes; the active tab stays put.
	tt.SetSize(1400, 700)
	tt.Frame()
	if a.tabRow.overflow {
		t.Fatalf("20 tabs still overflow at 1400 px (tabW=%.1f)", a.tabRow.tabW)
	}
	activeVisible(t, tt, a, 19, 1400)
	// And a narrower one overflows again with the active tab in view.
	tt.SetSize(600, 700)
	tt.Frame()
	if !a.tabRow.overflow {
		t.Fatalf("20 tabs do not overflow at 600 px (tabW=%.1f)", a.tabRow.tabW)
	}
	activeVisible(t, tt, a, 19, 600)
}

// TestTabRowOverflowControlsScrollAndSwitch is issue #33's second point: the
// arrows scroll the row one tab at a time and stop at its ends, a manual scroll
// is not undone, and the all-tabs menu switches to any tab, which then shows.
func TestTabRowOverflowControlsScrollAndSwitch(t *testing.T) {
	const width = 900
	a := overflowTabs(20)
	tt := ui.NewTester(a.view, width, 700)
	tt.Frame()
	step := a.tabRow.tabW + tabGap
	if a.tabScroll.X != 0 {
		t.Fatalf("the row starts scrolled by %.1f", a.tabScroll.X)
	}

	// At the start the left arrow does nothing.
	if err := tt.Click("向左滚动标签"); err != nil {
		t.Fatalf("left arrow: %v", err)
	}
	tt.Frame()
	if a.tabScroll.X != 0 {
		t.Fatalf("the left arrow scrolled past the start: %.1f", a.tabScroll.X)
	}

	// Each click on the right arrow moves one tab over, until the end.
	clicks := 0
	for a.tabScroll.X < a.tabRow.maxScroll && clicks < 40 {
		if err := tt.Click("向右滚动标签"); err != nil {
			t.Fatalf("right arrow: %v", err)
		}
		tt.Frame()
		clicks++
	}
	if clicks == 0 || clicks >= 40 {
		t.Fatalf("the right arrow took %d clicks to reach the end", clicks)
	}
	if got, want := a.tabScroll.X, a.tabRow.maxScroll; got != want {
		t.Fatalf("scroll X = %.1f, want the end %.1f", got, want)
	}
	if float32(clicks)*step < a.tabRow.maxScroll-step-1 {
		t.Fatalf("%d clicks moved %.1f, less than one tab short of %.1f", clicks, float32(clicks)*step, a.tabRow.maxScroll)
	}
	// The last tab is now on screen, inside the window, and can be clicked.
	r, ok := tt.Find("切换到 " + tabHost(19))
	if !ok || r.X < -0.5 || r.X+r.W > float32(width)+0.5 {
		t.Fatalf("the last tab is not in view after scrolling: ok=%v rect=%+v", ok, r)
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if a.activeTab != 19 {
		t.Fatalf("clicking the last tab gave activeTab = %d", a.activeTab)
	}
	// At the end the right arrow does nothing.
	before := a.tabScroll.X
	if err := tt.Click("向右滚动标签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.tabScroll.X != before {
		t.Fatalf("the right arrow scrolled past the end: %.1f -> %.1f", before, a.tabScroll.X)
	}

	// The left arrow scrolls back.
	if err := tt.Click("向左滚动标签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.tabScroll.X >= before {
		t.Fatalf("the left arrow did not scroll back: %.1f", a.tabScroll.X)
	}
	// A scroll the user made (the wheel does it through the scroll state) is
	// left alone while nothing else changes.
	a.tabScroll.X = 30
	tt.Frame()
	if a.tabScroll.X != 30 {
		t.Fatalf("a manual scroll was undone: %.1f", a.tabScroll.X)
	}

	// The all-tabs menu lists every tab with its dot, and choosing one
	// switches to it and brings it into view.
	if err := tt.Click("全部标签"); err != nil {
		t.Fatalf("all-tabs menu: %v", err)
	}
	tt.Frame()
	var wantMenu []string
	for i := 0; i < 20; i++ {
		wantMenu = append(wantMenu, "● "+tabHost(i))
	}
	if got := strings.Join(tt.Menu(), "|"); got != strings.Join(wantMenu, "|") {
		t.Fatalf("all-tabs menu = %q", got)
	}
	if err := tt.ChooseMenuItem("● " + tabHost(14)); err != nil {
		t.Fatalf("choose host-15: %v", err)
	}
	tt.Frame()
	activeVisible(t, tt, a, 14, width)
}

// TestTabRowDragReorderAndContextMenuStillWork is issue #33's fourth point: the
// drag reorder and the right-click menu survive the new row, with few tabs and
// in an overflowing row alike.
func TestTabRowDragReorderAndContextMenuStillWork(t *testing.T) {
	// A short row: the tab's own text is the drag handle.
	a := readyApp()
	a.tabs = []*terminalTab{
		{id: 1, host: "one", label: "one", forwardPane: newForwardPane()},
		{id: 2, host: "two", label: "two", forwardPane: newForwardPane()},
		{id: 3, host: "three", label: "three", forwardPane: newForwardPane()},
	}
	a.activeTab = 1
	tt := ui.NewTester(a.view, 1000, 700)
	one, ok := tt.Find("切换到 one")
	if !ok {
		t.Fatalf("missing tab one: %v", tt.Texts())
	}
	three, ok := tt.Find("切换到 three")
	if !ok {
		t.Fatalf("missing tab three: %v", tt.Texts())
	}
	dragPointer(tt, one.X+one.W/2, one.Y+one.H/2, three.X+three.W*0.8, three.Y+three.H/2)
	if got := strings.Join(tabIDs(a.tabs), ","); got != "2,3,1" {
		t.Fatalf("drag order = %s, want 2,3,1", got)
	}

	// An overflowing row: dragging one visible tab onto another still works.
	b := overflowTabs(20)
	b.activeTab = 19
	tb := ui.NewTester(b.view, 900, 700)
	tb.Frame()
	from, ok := tb.Find("切换到 " + tabHost(16)) // host-17
	if !ok {
		t.Fatalf("tab host-17 is not on screen: %v", tb.Texts())
	}
	to, ok := tb.Find("切换到 " + tabHost(18)) // host-19
	if !ok {
		t.Fatalf("tab host-19 is not on screen: %v", tb.Texts())
	}
	dragPointer(tb, from.X+from.W/2, from.Y+from.H/2, to.X+to.W*0.8, to.Y+to.H/2)
	if got := strings.Join(tabIDs(b.tabs), ","); got != "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,18,19,17,20" {
		t.Fatalf("overflow drag order = %s", got)
	}

	// The context menu is still there on a tab.
	b2 := overflowTabs(20)
	tb2 := ui.NewTester(b2.view, 900, 700)
	tb2.Frame()
	if err := tb2.RightClick(tabHost(0)); err != nil {
		t.Fatalf("right-click a tab: %v", err)
	}
	tb2.Frame()
	menu := strings.Join(tb2.Menu(), "|")
	for _, want := range []string{"新会话（复制标签）", "断开"} {
		if !strings.Contains(menu, want) {
			t.Fatalf("tab context menu is missing %q: %q", want, menu)
		}
	}
}

// TestTabRowTooltipKeepsTheFullName: a compressed tab clips its text with an
// ellipsis, while the tooltip and the accessible name still carry the whole
// name (issue #33).
func TestTabRowTooltipKeepsTheFullName(t *testing.T) {
	a := overflowTabs(20)
	tt := ui.NewTester(a.view, 600, 700)
	tt.Frame()
	full := "host-05"
	r, ok := tt.Find("切换到 " + full)
	if !ok {
		t.Fatalf("tab %s is not on screen: %v", full, tt.Texts())
	}
	// The row's accessible name is the whole name.
	if !tt.HasText("切换到 " + full) {
		t.Fatalf("the tab lost its full accessible name: %v", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if want := full + " · 拖动可排序；右键可断开"; !tt.HasText(want) {
		t.Fatalf("the tab tooltip does not carry the whole name %q: %v", want, tt.Texts())
	}
}

// TestTabRowOverflowInEnglish: the row's own labels (the arrows and the
// all-tabs menu) are translated.
func TestTabRowOverflowInEnglish(t *testing.T) {
	a := overflowTabs(20)
	tt := ui.NewTester(a.view, 900, 700)
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	tt.Frame()
	for _, want := range []string{"Scroll tabs left", "Scroll tabs right", "All tabs"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the English overflowing row has no %q: %v", want, tt.Texts())
		}
	}
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English tab row leaked Chinese: %q", text)
		}
	}
}

// TestAllTabsButtonHasItsOwnIcon: the all-tabs menu button carries an icon of
// its own — the "tabs" glyph — not the "audit" one the activity-log button in
// the title bar wears: two buttons of one window with the same mark read as the
// same button (review of #33, S1).
func TestAllTabsButtonHasItsOwnIcon(t *testing.T) {
	tabs, ok := iconSet["tabs"]
	if !ok || tabs == nil {
		t.Fatal(`icons.go has no "tabs" icon for the all-tabs menu button`)
	}
	if audit, ok := iconSet["audit"]; ok && tabs == audit {
		t.Fatal(`the all-tabs button shares the "audit" glyph with the activity log`)
	}
	views, err := os.ReadFile("views.go")
	if err != nil {
		t.Fatalf("read views.go: %v", err)
	}
	body := string(views)
	start := strings.Index(body, "func (a *App) allTabsButton(")
	if start < 0 {
		t.Fatal("views.go has no allTabsButton")
	}
	body = body[start:]
	if end := strings.Index(body, "\nfunc "); end > 0 {
		body = body[:end]
	}
	if !strings.Contains(body, `icon("tabs")`) {
		t.Fatalf("allTabsButton does not paint the tabs icon: %s", body)
	}
	if strings.Contains(body, `icon("audit")`) {
		t.Fatalf("allTabsButton still paints the activity log's audit glyph: %s", body)
	}
}
