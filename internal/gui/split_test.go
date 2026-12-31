package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The tab split (split.go): the content area holds two tabs, the global tab
// strip is unchanged, and the tab in the active pane is the active tab. One
// pane (a.split == nil) behaves exactly as it always did: no pane bars at all.

func containsString(list []string, s string) bool {
	for _, it := range list {
		if it == s {
			return true
		}
	}
	return false
}

// splitTestApp is an app with two session tabs (prod, staging) and the first
// one in front.
func splitTestApp() *App {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{
		{id: 1, host: "prod", label: "prod", forwardPane: newForwardPane()},
		{id: 2, host: "staging", label: "staging", forwardPane: newForwardPane()},
	}
	a.activeTab = 0
	return a
}

// TestTabSplitRightOpensANewTabPagePane: Ctrl+Shift+\ splits the content area:
// the tab in front keeps the first pane, the second pane starts on the new-tab
// page and is active at once (activeTab -1, activePage ""), both panes carry
// their own thin bar, and the left one sits left of the right one.
func TestTabSplitRightOpensANewTabPagePane(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	// One pane: no pane bars, the active tab fills the area.
	if a.split != nil {
		t.Fatal("the app starts split")
	}
	if _, ok := tt.Find("切换这一格的标签 1"); ok {
		t.Fatalf("a single pane must not draw a pane bar: %v", tt.Texts())
	}

	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	if a.split == nil {
		t.Fatal("Ctrl+Shift+\\ did not split the content area")
	}
	if a.split.dir != splitLR {
		t.Fatalf("Ctrl+Shift+\\ split %v, want left|right", a.split.dir)
	}
	// The new pane is the active one and shows the new-tab page.
	if a.activeTab != -1 || a.activePage != "" {
		t.Fatalf("the new pane is not the new-tab page in front: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	if a.split.active != 1 {
		t.Fatalf("the new pane is not the active one: active=%d", a.split.active)
	}
	// The tab that was in front sits in the first pane.
	if a.split.other.tab == nil || a.split.other.tab.host != "prod" {
		t.Fatalf("the first pane does not hold prod: %+v", a.split.other)
	}
	bar1, ok1 := tt.Find("切换这一格的标签 1")
	bar2, ok2 := tt.Find("切换这一格的标签 2")
	if !ok1 || !ok2 {
		t.Fatalf("both panes must draw their bar (▾ and ✕): %v", tt.Texts())
	}
	if bar1.X >= bar2.X {
		t.Errorf("pane 1 (x=%.0f) is not left of pane 2 (x=%.0f) in a left|right split", bar1.X, bar2.X)
	}
	// The strip still lists both tabs, and the new-tab page is what the active
	// pane shows (the start page's quick field).
	if !tt.HasText("切换到 prod") || !tt.HasText("切换到 staging") {
		t.Fatalf("the global strip lost a tab: %v", tt.Texts())
	}
	if !tt.HasText("输入 user@host 后按 Enter 连接；+ 新建配置") {
		t.Fatalf("the new pane is not the new-tab page: %v", tt.Texts())
	}
	// Both pane bars carry the ✕ and the ▾.
	if _, ok := tt.Find("关闭 prod"); !ok {
		t.Errorf("pane 1's ✕ (关闭 prod) is missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("关闭 新建标签页"); !ok {
		t.Errorf("pane 2's ✕ (关闭 新建标签页) is missing: %v", tt.Texts())
	}
}

// TestTabSplitDownPutsTheNewPaneBelow: Ctrl+Shift+- splits top/bottom.
func TestTabSplitDownPutsTheNewPaneBelow(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyMinus)
	tt.Frame()
	if a.split == nil || a.split.dir != splitTB {
		t.Fatalf("Ctrl+Shift+- did not split top/bottom: %+v", a.split)
	}
	bar1, ok1 := tt.Find("切换这一格的标签 1")
	bar2, ok2 := tt.Find("切换这一格的标签 2")
	if !ok1 || !ok2 {
		t.Fatalf("both panes must draw their bar: %v", tt.Texts())
	}
	if bar1.Y >= bar2.Y {
		t.Errorf("pane 1 (y=%.0f) is not above pane 2 (y=%.0f) in a top/bottom split", bar1.Y, bar2.Y)
	}
}

// TestTabSplitFromTheTabMenu: the split items are on the tab's right-click menu
// too, and they do the same as the keys.
func TestTabSplitFromTheTabMenu(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	r, ok := tt.Find("切换到 prod")
	if !ok {
		t.Fatalf("the prod tab is not on the strip: %v", tt.Texts())
	}
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(withShortcut(tr("左右分屏"), "pane:split_right")); err != nil {
		t.Fatalf("choose 左右分屏: %v", err)
	}
	tt.Frame()
	if a.split == nil || a.split.dir != splitLR {
		t.Fatalf("the tab's context menu did not split left|right: %+v", a.split)
	}
	if a.split.other.tab == nil || a.split.other.tab.host != "prod" {
		t.Fatalf("the tab that was clicked is not in the first pane: %+v", a.split.other)
	}
}

// TestTabSplitPickMenu: a pane's ▾ puts any tab there — a session, a page, or
// the new-tab page — and that pane becomes the active one. A tab that is
// already in the other pane trades places with this one instead of being shown
// twice.
func TestTabSplitPickMenu(t *testing.T) {
	a := splitTestApp()
	a.openSettings() // a page tab on the strip
	a.tabs[0].host = "prod"
	a.activeTab = -1
	a.activePage = pageSettings
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = 设置 (the page that was in front), pane 1 = new-tab page (active)
	if a.split.other.page != pageSettings {
		t.Fatalf("pane 0 did not keep the page in front: %+v", a.split.other)
	}
	if a.activeTab != -1 || a.activePage != "" {
		t.Fatalf("the new pane is not the new-tab page: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}

	// Put a session in pane 2 through its ▾.
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("● staging"); err != nil {
		t.Fatalf("choose staging in pane 2: %v", err)
	}
	tt.Frame()
	if a.split.active != 1 || a.activeTab != 1 || a.activePage != "" {
		t.Fatalf("pane 2 does not show staging in front: active=%d activeTab=%d activePage=%q", a.split.active, a.activeTab, a.activePage)
	}

	// A page into pane 2, through the same ▾.
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾ again: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(pageTitle(pageSettings)); err != nil {
		t.Fatalf("choose 设置 in pane 2: %v", err)
	}
	tt.Frame()
	if a.activePage != pageSettings || a.activeTab != -1 || a.split.active != 1 {
		t.Fatalf("pane 2 does not show the settings page: active=%d activeTab=%d activePage=%q", a.split.active, a.activeTab, a.activePage)
	}
	// The settings page was pane 1's: choosing it here trades the two panes, so
	// pane 1 now holds what pane 2 held (staging).
	if a.split.other.tab == nil || a.split.other.tab.host != "staging" {
		t.Fatalf("pane 1 did not take staging when the page traded places: %+v", a.split.other)
	}

	// Choosing the tab the other pane holds trades the two panes.
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾ a third time: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("● prod"); err != nil {
		t.Fatalf("choose prod in pane 2: %v", err)
	}
	tt.Frame()
	if a.split.active != 1 || a.activeTab != 0 {
		t.Fatalf("pane 2 did not take prod: active=%d activeTab=%d", a.split.active, a.activeTab)
	}
	if a.split.other.tab == nil || a.split.other.tab.host != "staging" {
		t.Fatalf("pane 1 lost staging when pane 2 took prod: %+v", a.split.other)
	}

	// And 新建标签页 puts the start page back in the pane.
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾ a fourth time: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(tr("新建标签页")); err != nil {
		t.Fatalf("choose 新建标签页: %v", err)
	}
	tt.Frame()
	if a.activeTab != -1 || a.activePage != "" {
		t.Fatalf("pane 2 is not the new-tab page: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	// The tab that was in pane 2 (prod) is still on the strip.
	if len(a.tabs) != 2 || !tt.HasText("切换到 prod") {
		t.Fatalf("the tabs left the strip: %v", a.tabs)
	}
}

// TestTabSplitClickAndShortcutMakeAPaneActive: a pointer press inside a pane
// (its bar or its content) makes its tab the active one, and so does
// Ctrl+Alt+Shift+方向 across the split; the keyboard goes to the active pane's
// terminal.
func TestTabSplitClickAndShortcutMakeAPaneActive(t *testing.T) {
	a := readyApp(demoHosts...)
	tb1, _, _ := focusTab(t, a, 1, "prod", true)
	tb2, _, _ := focusTab(t, a, 2, "staging", true)
	a.tabs = []*terminalTab{tb1, tb2}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = prod (its terminal), pane 1 = the new-tab page (active).
	if a.split.active != 1 || a.activeTab != -1 {
		t.Fatalf("after the split: active=%d activeTab=%d, want the new pane on the start page", a.split.active, a.activeTab)
	}

	// Pressing pane 1's bar makes it (prod) the active pane; its terminal
	// takes the keyboard.
	if err := tt.Click("分屏格 1"); err != nil {
		t.Fatalf("click pane 1's bar: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.split == nil || a.split.active != 0 || a.activeTab != 0 {
		t.Fatalf("clicking pane 1's bar did not make it active: %+v activeTab=%d", a.split, a.activeTab)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("the active pane's terminal does not hold the keyboard")
	}

	// Ctrl+Alt+Shift+Right crosses to the other pane (the start page).
	tt.Key(ui.Ctrl|ui.Alt|ui.Shift, ui.KeyRight)
	tt.Frame()
	if a.split.active != 1 || a.activeTab != -1 || a.activePage != "" {
		t.Fatalf("Ctrl+Alt+Shift+Right did not cross to pane 2: active=%d activeTab=%d activePage=%q", a.split.active, a.activeTab, a.activePage)
	}
	// Ctrl+Alt+Shift+Left comes back: the terminal is the keyboard's again.
	tt.Key(ui.Ctrl|ui.Alt|ui.Shift, ui.KeyLeft)
	tt.Frame()
	tt.Frame()
	if a.split.active != 0 || a.activeTab != 0 {
		t.Fatalf("Ctrl+Alt+Shift+Left did not come back to pane 1: active=%d activeTab=%d", a.split.active, a.activeTab)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("the terminal of the pane we came back to does not hold the keyboard")
	}

	// Give pane 2 staging, then press inside pane 1's terminal: pane 1 is the
	// active one again (activeTab prod).
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("● staging"); err != nil {
		t.Fatalf("choose staging for pane 2: %v", err)
	}
	tt.Frame()
	if a.split.active != 1 || a.activeTab != 1 {
		t.Fatalf("pane 2 should show staging: active=%d activeTab=%d", a.split.active, a.activeTab)
	}
	// Press inside pane 1's terminal (the only Terminal on screen).
	if r, ok := tt.Find("Terminal"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Frame()
	}
	if a.split.active != 0 || a.activeTab != 0 {
		t.Fatalf("a press inside pane 1's terminal did not make it active: active=%d activeTab=%d", a.split.active, a.activeTab)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("the pressed pane's terminal does not hold the keyboard")
	}
}

// TestTabSplitStripClickOnTheOtherPanesTabSwaps: clicking on the strip the tab
// the other pane holds shows it in the active pane and puts what the active
// pane showed into the other pane — a tab is never shown twice.
func TestTabSplitStripClickOnTheOtherPanesTabSwaps(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = prod, pane 1 = new-tab page (active).
	if err := tt.Click("切换这一格的标签 2"); err != nil {
		t.Fatalf("open pane 2's ▾: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("● staging"); err != nil {
		t.Fatalf("choose staging for pane 2: %v", err)
	}
	tt.Frame()
	if a.split.active != 1 || a.activeTab != 1 {
		t.Fatalf("pane 2 should show staging: active=%d activeTab=%d", a.split.active, a.activeTab)
	}
	// Click prod on the strip: it is pane 1's tab, so the two panes trade.
	if r, ok := tt.Find("切换到 prod"); !ok {
		t.Fatalf("the prod tab is not on the strip: %v", tt.Texts())
	} else {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	if a.activeTab != 0 || a.activePage != "" {
		t.Fatalf("the strip click did not bring prod to the front: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	if a.split.other.tab == nil || a.split.other.tab.host != "staging" {
		t.Fatalf("the other pane should hold staging after the trade: %+v", a.split.other)
	}
	if a.split.other.tab == a.tabs[a.activeTab] {
		t.Fatal("the same tab is in both panes")
	}
}

// TestTabSplitZoomAndShare: the divider drags (the share is remembered on the
// split) and Ctrl+Shift+M enlarges the active pane and restores it.
func TestTabSplitZoomAndShare(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	if a.split.share != 50 {
		t.Fatalf("a fresh split has share %.0f, want 50", a.split.share)
	}
	// Drag the divider to the left: the first pane gets narrower.
	divider, y := float32(1200)*a.split.share/100, float32(760)/2
	tt.Press(divider, y)
	tt.Move(divider-150, y)
	tt.Release(divider-150, y)
	tt.Frame()
	if a.split == nil || a.split.share >= 50 {
		t.Fatalf("dragging the divider left did not shrink pane 1: %+v", a.split)
	}
	share := a.split.share

	// Ctrl+Shift+M enlarges the active pane: only one pane's bar is drawn.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyM)
	tt.Frame()
	if !a.split.zoom {
		t.Fatal("Ctrl+Shift+M did not enlarge the active pane")
	}
	if _, ok := tt.Find("切换这一格的标签 2"); !ok {
		t.Fatalf("the enlarged pane's bar is missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("切换这一格的标签 1"); ok {
		t.Fatalf("the other pane is still drawn while one is enlarged: %v", tt.Texts())
	}
	// And back.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyM)
	tt.Frame()
	if a.split.zoom {
		t.Fatal("Ctrl+Shift+M did not restore the split")
	}
	if _, ok := tt.Find("切换这一格的标签 1"); !ok {
		t.Fatalf("the restored split is missing pane 1's bar: %v", tt.Texts())
	}
	if a.split.share != share {
		t.Errorf("the share moved: %.1f, want %.1f", a.split.share, share)
	}
}

// TestTabSplitCtrlShiftXKeepsTheSession: Ctrl+Shift+X takes the active pane
// away; the tab stays on the strip and the session is not closed. With one
// pane it does nothing.
func TestTabSplitCtrlShiftXKeepsTheSession(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	// One pane: nothing to take away.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyX)
	tt.Frame()
	if a.split != nil {
		t.Fatal("Ctrl+Shift+X with one pane changed the split")
	}
	if len(a.tabs) != 2 {
		t.Fatalf("Ctrl+Shift+X with one pane closed a tab: %v", a.tabs)
	}

	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// Make pane 1 (prod's pane: pane 0 holds prod) active by clicking its bar,
	// then take it away.
	if err := tt.Click("分屏格 1"); err != nil {
		t.Fatalf("click pane 1's bar: %v", err)
	}
	tt.Frame()
	if a.split == nil || a.split.active != 0 {
		t.Fatalf("pane 1 is not active: %+v", a.split)
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyX)
	tt.Frame()
	if a.split != nil {
		t.Fatalf("Ctrl+Shift+X did not take the pane away: %+v", a.split)
	}
	if len(a.tabs) != 2 || a.tabs[0].closed || a.tabs[1].closed {
		t.Fatalf("Ctrl+Shift+X closed a session: %v", a.tabs)
	}
	if a.activeTab != 0 {
		t.Fatalf("the active tab is %d after taking the other pane away, want 0 (prod)", a.activeTab)
	}
	if _, ok := tt.Find("切换这一格的标签 1"); ok {
		t.Fatalf("the pane bars are still drawn on a single pane: %v", tt.Texts())
	}
}

// TestTabSplitCloseInsideAndOutsideTheSplit: closing a tab that sits in a pane
// takes the pane with it (the other pane's tab fills the area); closing a tab
// that is not in the split leaves the split alone.
func TestTabSplitCloseInsideAndOutsideTheSplit(t *testing.T) {
	a := splitTestApp()
	a.tabs = append(a.tabs, &terminalTab{id: 3, host: "third", label: "third", forwardPane: newForwardPane()})
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = prod, pane 1 = new-tab page (active).

	// Put staging in pane 2 (so both panes hold sessions).
	a.setPaneTab(1, tabPaneRef{tab: a.tabs[1]})
	tt.Frame()
	if a.split == nil || a.split.other.tab == nil || a.split.other.tab.host != "prod" {
		t.Fatalf("unexpected panes: %+v", a.split)
	}
	// Close "third" (not in the split): the split stays.
	a.closeTabByID(3)
	tt.Frame()
	if a.split == nil {
		t.Fatal("closing a tab outside the split took the split away")
	}
	if len(a.tabs) != 2 {
		t.Fatalf("tabs after closing third: %v", a.tabs)
	}

	// Close the active pane's tab (staging): its pane goes, prod fills the
	// area and is the active tab.
	if a.activeTab != 1 {
		t.Fatalf("the active tab is %d, want staging (1)", a.activeTab)
	}
	a.closeTabByID(2)
	tt.Frame()
	if a.split != nil {
		t.Fatalf("closing the active pane's tab left the split: %+v", a.split)
	}
	if len(a.tabs) != 1 || a.tabs[0].host != "prod" {
		t.Fatalf("tabs after the close: %v", a.tabs)
	}
	if a.activeTab != 0 {
		t.Fatalf("the surviving pane's tab is not in front: activeTab=%d", a.activeTab)
	}
	tt.Frame()
	if _, ok := tt.Find("切换这一格的标签 1"); ok {
		t.Fatalf("the pane bars survived the collapse: %v", tt.Texts())
	}
	// No session was closed by the collapse itself.
	if a.tabs[0].closed {
		t.Fatal("the surviving session was closed")
	}
}

// TestTabSplitCloseOtherPaneTab: closing the tab in the OTHER pane also takes
// that pane with it; the active tab stays in front.
func TestTabSplitCloseOtherPaneTab(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = prod, pane 1 = new-tab page (active). Put staging in pane 2.
	a.setPaneTab(1, tabPaneRef{tab: a.tabs[1]})
	tt.Frame()
	// Close pane 0's tab (prod) through the pane bar ✕ of pane 1... pane 0 is
	// not active: its ✕ closes prod.
	if err := tt.Click("关闭 prod"); err != nil {
		t.Fatalf("click pane 1's ✕: %v", err)
	}
	tt.Frame()
	if a.split != nil {
		t.Fatalf("closing the other pane's tab left the split: %+v", a.split)
	}
	if len(a.tabs) != 1 || a.tabs[0].host != "staging" {
		t.Fatalf("tabs after closing prod: %v", a.tabs)
	}
	if a.activeTab != 0 {
		t.Fatalf("the active tab is %d, want staging (0)", a.activeTab)
	}
}

// TestTabSplitPagePane: a page sits in a pane, its ✕ closes the page tab (and
// the pane), and Esc from the session-side pane keeps working.
func TestTabSplitPagePane(t *testing.T) {
	a := splitTestApp()
	a.openSettings()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("the settings page is not in front: %q", a.activePage)
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = 设置 (the page), pane 1 = new-tab page (active).
	if a.split.other.page != pageSettings {
		t.Fatalf("pane 0 does not hold the page: %+v", a.split.other)
	}
	// Esc steps out of the page in the active pane (the new-tab page has no
	// page in front): activeTab/activePage stay put.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.split == nil || a.activeTab != -1 || a.activePage != "" {
		t.Fatalf("Esc disturbed the split: split=%v activeTab=%d activePage=%q", a.split != nil, a.activeTab, a.activePage)
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("Esc closed the page tab: %v", a.pages)
	}
	// The page pane's ✕ closes the page tab, and the pane with it.
	if err := tt.Click("关闭 设置"); err != nil {
		t.Fatalf("click the page pane's ✕: %v", err)
	}
	tt.Frame()
	if a.split != nil {
		t.Fatalf("closing the page pane's tab left the split: %+v", a.split)
	}
	if a.pageOpen(pageSettings) {
		t.Fatalf("the page tab is still open: %v", a.pages)
	}
}

// TestTabSplitTearOffTabInAPane: tearing a tab that sits in a pane out into a
// window takes its pane with it; the other pane becomes the single view.
func TestTabSplitTearOffTabInAPane(t *testing.T) {
	a := splitTestApp()
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	// pane 0 = prod, pane 1 = new-tab page (active).
	// Tear off staging (on the strip, not in a pane): the split stays.
	a.tearOffSession(1, ui.Point{X: 1300, Y: 200})
	if len(spy.opts) != 1 {
		t.Fatalf("tearing off staging made %d windows, want 1", len(spy.opts))
	}
	if a.split == nil {
		t.Fatal("tearing off a tab outside the split took the split away")
	}
	// Tear off prod (pane 0): its pane goes, the split collapses to one pane.
	a.tearOffSession(0, ui.Point{X: 1300, Y: 200})
	if len(spy.opts) != 2 {
		t.Fatalf("tearing off prod made %d windows in all, want 2", len(spy.opts))
	}
	if a.split != nil {
		t.Fatalf("tearing off a tab in a pane left the split: %+v", a.split)
	}
	tt.Frame()
	if _, ok := tt.Find("切换这一格的标签 1"); ok {
		t.Fatalf("the pane bars survived the tear-off: %v", tt.Texts())
	}
}

// TestTabSplitOpensAPageWhileSplit: with the content area split, the menu row
// still opens a page tab — it lands in the active pane — and the split stays.
func TestTabSplitOpensAPageWhileSplit(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyBackslash)
	tt.Frame()
	if a.split == nil {
		t.Fatal("no split")
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click 设置 on the menu row: %v", err)
	}
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("the page did not open in the active pane: activePage=%q", a.activePage)
	}
	if a.split == nil || a.split.other.tab == nil || a.split.other.tab.host != "prod" {
		t.Fatalf("opening a page disturbed the other pane: %+v", a.split)
	}
	if !tt.HasText("界面语言") && !tt.HasText("窗口外观") {
		t.Fatalf("the settings page is not what the active pane shows: %v", tt.Texts())
	}
	// Ctrl+Tab walks the whole strip in the active pane. The settings page tab
	// is the last tab, so the next one is the start page; the other pane keeps
	// its tab (prod) meanwhile.
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activePage != "" || a.activeTab != -1 {
		t.Fatalf("Ctrl+Tab did not move the active pane to the start page: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	if a.split == nil || a.split.other.tab == nil || a.split.other.tab.host != "prod" {
		t.Fatalf("Ctrl+Tab disturbed the other pane: %+v", a.split)
	}
	// The next one is the first session. prod was the other pane's tab: coming
	// to the front, the panes trade, so a tab is never shown twice.
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activePage != "" || a.activeTab != 0 {
		t.Fatalf("Ctrl+Tab did not move the active pane to the first session: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	if a.split == nil || !a.split.other.empty() {
		t.Fatalf("the panes did not trade when prod came to the front: %+v", a.split.other)
	}
	if a.split.other.tab == a.tabs[a.activeTab] {
		t.Fatal("the same tab is in both panes")
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("Ctrl+Tab closed the settings page tab: %v", a.pages)
	}
}

// TestTabSplitMenuFromTheToolbar: the tab toolbar's 分屏 button opens the split
// menu: split right/down, enlarge/restore the active pane and take the active
// pane away — the last two disabled while there is one pane.
func TestTabSplitMenuFromTheToolbar(t *testing.T) {
	a := splitTestApp()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if err := tt.Click(tr("分屏")); err != nil {
		t.Fatalf("open the toolbar's 分屏 menu: %v", err)
	}
	tt.Frame()
	items := tt.Menu()
	for _, want := range []string{
		withShortcut(tr("左右分屏"), "pane:split_right"),
		withShortcut(tr("上下分屏"), "pane:split_down"),
		withShortcut(tr("放大或还原当前分屏"), "pane:zoom"),
		withShortcut(tr("关闭当前分屏"), "pane:close"),
	} {
		if !containsString(items, want) {
			t.Fatalf("the split menu is missing %q: %v", want, items)
		}
	}
	if err := tt.ChooseMenuItem(withShortcut(tr("左右分屏"), "pane:split_right")); err != nil {
		t.Fatalf("choose 左右分屏: %v", err)
	}
	tt.Frame()
	if a.split == nil || a.split.dir != splitLR {
		t.Fatalf("the toolbar menu did not split left|right: %+v", a.split)
	}
	// With a split, 关闭当前分屏 takes the active pane away and keeps the tabs.
	if err := tt.Click(tr("分屏")); err != nil {
		t.Fatalf("open the toolbar's 分屏 menu again: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(withShortcut(tr("关闭当前分屏"), "pane:close")); err != nil {
		t.Fatalf("choose 关闭当前分屏: %v", err)
	}
	tt.Frame()
	if a.split != nil {
		t.Fatalf("关闭当前分屏 did not take the pane away: %+v", a.split)
	}
	if len(a.tabs) != 2 {
		t.Fatalf("关闭当前分屏 closed a session: %v", a.tabs)
	}
}

// TestTabSplitShortcutsStayDistinct: the split keys sit in the shortcut table
// with the keys the brief names, and a shortcut key is never bound twice.
func TestTabSplitShortcutsStayDistinct(t *testing.T) {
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
			t.Errorf("shortcut %s is %q, want %q", id, got, keys)
		}
	}
	seen := map[string]string{}
	for _, sc := range guiShortcutList {
		combo := sc.keys
		if prev, dup := seen[combo]; dup {
			t.Errorf("%s is bound twice: %s and %s", combo, prev, sc.id)
		}
		seen[combo] = sc.id
	}
}

// TestEnglishTabSplitHasNoChinese: the pane bars, the ▾ menu and the split
// messages are translated.
func TestEnglishTabSplitHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a := splitTestApp()
	a.openSettings()
	setLanguage("en")
	a.splitArea(splitLR)
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.ContainsAny(text, "切换这一格的标签关闭新建标签页") {
			t.Fatalf("Chinese leaked into the English split view: %q", text)
		}
	}
	for _, want := range []string{"Switch the tab of this pane 1", "Switch the tab of this pane 2"} {
		if !tt.HasText(want) {
			t.Fatalf("the English pane bar is missing %q: %v", want, tt.Texts())
		}
	}
}
