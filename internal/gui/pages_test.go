package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The seven standalone pages are tabs of the main window now: the menu row's
// button always opened a window of its own, and now it opens a page tab on the
// strip beside the sessions (pages.go).

// TestMenuButtonOpensPageTab: 设置 on the menu row puts the settings page on the
// strip as a tab, the content area shows the page, and its ✕ closes the tab
// and goes back to the session side.
func TestMenuButtonOpensPageTab(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click 设置: %v", err)
	}
	tt.Frame()
	if a.activePage != pageSettings || !a.pageOpen(pageSettings) {
		t.Fatalf("设置 did not open as the page in front: active=%q pages=%v", a.activePage, a.pages)
	}
	tab, ok := tt.Find("切换到 设置")
	if !ok {
		t.Fatalf("the strip has no page tab for 设置: %v", tt.Texts())
	}
	if !tt.HasText("窗口外观") {
		t.Fatalf("the content area is not the settings page: %v", tt.Texts())
	}
	// The page tab sits on the tab row, under the menu row.
	row, _ := tt.Find("主页")
	if tab.Y < row.Y-row.H || tab.Y > row.Y+row.H+4 {
		t.Errorf("the page tab is at y=%.0f..%.0f, not on the tab row (%.0f..%.0f)", tab.Y, tab.Y+tab.H, row.Y, row.Y+row.H)
	}

	// Its ✕ closes the page tab and returns to the session side.
	if err := tt.Click("关闭页面 设置"); err != nil {
		t.Fatalf("click the page tab's ✕: %v", err)
	}
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("closing the page tab left it in front: active=%q", a.activePage)
	}
	if a.pageOpen(pageSettings) {
		t.Fatalf("the page tab is still open: %v", a.pages)
	}
	if tt.HasText("窗口外观") {
		t.Fatalf("the closed page is still what the window shows: %v", tt.Texts())
	}
	if _, ok := tt.Find("切换到 设置"); ok {
		t.Fatalf("the closed page tab is still on the strip: %v", tt.Texts())
	}
}

// TestPageOpenIsSingleton: opening a page that is already a tab only brings it
// to the front — it never adds a second tab — and a different page adds its
// own tab, after the first.
func TestPageOpenIsSingleton(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openSettings()
	a.openSettings()
	if len(a.pages) != 1 || a.pages[0] != pageSettings {
		t.Fatalf("opening 设置 twice made %v", a.pages)
	}
	a.openServers()
	a.openServers()
	if len(a.pages) != 2 || a.pages[1] != pageServers {
		t.Fatalf("the page tabs are %v, want settings then servers", a.pages)
	}
	if a.activePage != pageServers {
		t.Fatalf("the page just opened is not in front: active=%q", a.activePage)
	}
	// Back to the first page: still two tabs, the first one in front.
	a.openSettings()
	if len(a.pages) != 2 || a.activePage != pageSettings {
		t.Fatalf("re-opening 设置 changed the tabs: pages=%v active=%q", a.pages, a.activePage)
	}
}

// TestEscStepsOutOfAPageAndKeepsItsTab: Esc with a page in front returns to
// the session side and leaves the page's tab on the strip — only the tab's ✕
// closes a page. A click on the page tab brings it back.
func TestEscStepsOutOfAPageAndKeepsItsTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openSettings()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("the settings page is not in front: active=%q", a.activePage)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Esc did not step out of the page: active=%q", a.activePage)
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("Esc closed the page tab; only its ✕ does: pages=%v", a.pages)
	}
	if _, ok := tt.Find("切换到 设置"); !ok {
		t.Fatalf("Esc took the page tab off the strip: %v", tt.Texts())
	}
	if tt.HasText("窗口外观") {
		t.Fatalf("the page is still what the window shows after Esc: %v", tt.Texts())
	}
	if !tt.HasText("连接") {
		t.Fatalf("the session side did not come back after Esc: %v", tt.Texts())
	}

	// The tab is still there: a click on it brings the page back.
	if r, ok := tt.Find("切换到 设置"); !ok {
		t.Fatalf("the page tab is not on the strip: %v", tt.Texts())
	} else {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("clicking the page tab did not bring the page back: active=%q", a.activePage)
	}
	if !tt.HasText("窗口外观") {
		t.Fatalf("the page did not come back: %v", tt.Texts())
	}
}

// TestSessionTabClickLeavesAPage: a click on a session tab puts the session
// area back in front (leaving the page's tab open) and hands the keyboard back
// to that session's terminal.
func TestSessionTabClickLeavesAPage(t *testing.T) {
	a := readyApp(demoHosts...)
	tb, _, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	a.openSettings()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("the settings page is not in front: active=%q", a.activePage)
	}
	// The page in front: the terminal of the session behind it has no keyboard.
	if tt.Focused("Terminal") {
		t.Fatal("the terminal behind a page still has the keyboard")
	}
	r, ok := tt.Find("切换到 prod")
	if !ok {
		t.Fatalf("the session tab is not on the strip: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("clicking the session tab left the page in front: active=%q", a.activePage)
	}
	if a.activeTab != 0 {
		t.Fatalf("clicking the session tab did not select it: activeTab=%d", a.activeTab)
	}
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("clicking the session tab did not hand the keyboard back to its terminal")
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("the page tab closed when the session came forward: pages=%v", a.pages)
	}
	// The page's tab is still there: a click brings the page back in front.
	if pr, ok := tt.Find("切换到 设置"); !ok {
		t.Fatalf("the page tab is gone from the strip: %v", tt.Texts())
	} else {
		tt.ClickAt(pr.X+pr.W/2, pr.Y+pr.H/2)
	}
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("clicking the page tab did not bring the page back: active=%q", a.activePage)
	}
}

// TestAllSevenPagesOpenAsTabs: each of the seven pages opens its own place on
// the strip and draws itself in the content area — not in a window of its own.
func TestAllSevenPagesOpenAsTabs(t *testing.T) {
	cases := []struct {
		id     string
		open   func(a *App)
		title  string
		marker string
	}{
		{pageSettings, func(a *App) { a.openSettings() }, "设置", "窗口外观"},
		{pageServers, func(a *App) { a.openServers() }, "资产", "服务器 · 2"},
		{pageOps, func(a *App) { a.openOps() }, "脚本库", "脚本库"},
		{pageActivity, func(a *App) { a.openActivity() }, "审计", "活动日志 · "},
		{pageCompleter, func(a *App) { a.openCompleterPanel() }, "命令补全", "最常用命令"},
		{pageHelp, func(a *App) { a.openHelp() }, "帮助", "快速开始"},
		// The copilot page with no engine behind it (this app has none) says
		// AI is off — see copilot_page_test.go for the page with an engine.
		{pageCopilot, func(a *App) { a.openCopilot() }, "AI Copilot", "AI 未启用"},
	}
	for _, tc := range cases {
		a := readyApp(demoHosts...)
		tc.open(a)
		if a.activePage != tc.id || !a.pageOpen(tc.id) {
			t.Fatalf("%s: open did not make it the page in front: active=%q pages=%v", tc.id, a.activePage, a.pages)
		}
		tt := ui.NewTester(a.view, 1200, 800)
		tt.Frame()
		if _, ok := tt.Find("切换到 " + tc.title); !ok {
			t.Errorf("%s: no page tab %q on the strip: %v", tc.id, "切换到 "+tc.title, tt.Texts())
		}
		if !tt.HasText(tc.marker) {
			t.Errorf("%s: the page content is missing %q: %v", tc.id, tc.marker, tt.Texts())
		}
		if pageTitle(tc.id) != tc.title {
			t.Errorf("%s: pageTitle is %q, want %q", tc.id, pageTitle(tc.id), tc.title)
		}
		// Esc steps out and leaves the tab open; the next page starts clean.
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if a.activePage != "" {
			t.Errorf("%s: Esc did not step out: active=%q", tc.id, a.activePage)
		}
		if !a.pageOpen(tc.id) {
			t.Errorf("%s: Esc closed the page tab: pages=%v", tc.id, a.pages)
		}
	}
}

// TestCycleTabFromAPageShowsTheSession: Ctrl+Tab and Ctrl+Alt+N are the
// keyboard's tab switches, so while a page is in front they leave it — the
// switch is never a change of state nobody can see. Ctrl+Tab walks the whole
// strip (首页 → 会话 → 页面, views.go: cycleTab), so from a page tab the next one
// is the start page; Ctrl+Alt+N names a session and goes straight there.
// Ctrl+Shift+W closes the tab in front, which is the page tab then.
func TestCycleTabFromAPageShowsTheSession(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}, {id: 2, host: "staging"}}
	a.activeTab = -1
	a.openSettings()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	// The page tab is the last tab of the strip, so Ctrl+Tab wraps around to
	// the start page.
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Ctrl+Tab left the page in front: active=%q", a.activePage)
	}
	if a.activeTab != -1 {
		t.Fatalf("Ctrl+Tab from the page went to activeTab=%d, want the start page (-1)", a.activeTab)
	}
	if tt.HasText("窗口外观") {
		t.Fatalf("the page is still what the window shows after Ctrl+Tab: %v", tt.Texts())
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("Ctrl+Tab closed the page tab: %v", a.pages)
	}

	// From the start page Ctrl+Tab walks the sessions and then the page tabs
	// again: the pages are part of the loop.
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activeTab != 0 || a.activePage != "" {
		t.Fatalf("Ctrl+Tab from the start page: activeTab=%d activePage=%q, want the first session", a.activeTab, a.activePage)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activeTab != 1 || a.activePage != "" {
		t.Fatalf("Ctrl+Tab cycled to activeTab=%d activePage=%q, want the second session", a.activeTab, a.activePage)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if a.activePage != pageSettings {
		t.Fatalf("Ctrl+Tab after the last session: activeTab=%d activePage=%q, want the page tab", a.activeTab, a.activePage)
	}

	// Ctrl+Alt+2 with the page in front: that session shows.
	a.activeTab = 0
	a.activePage = pageSettings
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Alt, ui.Key2)
	tt.Frame()
	if a.activePage != "" || a.activeTab != 1 {
		t.Fatalf("Ctrl+Alt+2 with a page in front: active=%q activeTab=%d, want the second session", a.activePage, a.activeTab)
	}

	// Ctrl+Alt+1 when the session it names is already the activeTab behind the
	// page: it still comes back, it is not swallowed as "already there".
	a.activeTab = 0
	a.activePage = pageSettings
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Alt, ui.Key1)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Ctrl+Alt+1 with a page in front was swallowed: active=%q", a.activePage)
	}

	// Ctrl+Shift+W is "关闭当前标签": with a page in front that is the page.
	a.activeTab = 0
	a.activePage = pageSettings
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	tt.Frame()
	if a.activePage != "" || a.pageOpen(pageSettings) {
		t.Fatalf("Ctrl+Shift+W with a page in front did not close the page: active=%q pages=%v", a.activePage, a.pages)
	}
	if len(a.tabs) != 2 {
		t.Fatalf("Ctrl+Shift+W closed the session behind the page: %v", a.tabs)
	}

	// With the session in front again, Ctrl+Shift+W is the session tab it was.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	tt.Frame()
	if len(a.tabs) != 1 || a.tabs[0].host != "staging" {
		t.Fatalf("Ctrl+Shift+W with a session in front closed %v, want just prod gone", a.tabs)
	}
}

// TestHomeShortcutFromAPageShowsTheStartPage: Ctrl+Shift+T goes to the start
// page. With a page in front it leaves the page and shows the start page — the
// same rule as the other tab keys: never a change of state nobody can see. It
// comes back even when the start page is already the (covered) activeTab.
func TestHomeShortcutFromAPageShowsTheStartPage(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}}
	a.activeTab = 0
	a.openSettings()
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	tt.Key(ui.Ctrl|ui.Shift, ui.KeyT)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Ctrl+Shift+T left the page in front: active=%q", a.activePage)
	}
	if a.activeTab != -1 {
		t.Fatalf("Ctrl+Shift+T did not go to the start page: activeTab=%d", a.activeTab)
	}
	if tt.HasText("窗口外观") {
		t.Fatalf("the page is still what the window shows after Ctrl+Shift+T: %v", tt.Texts())
	}
	if !a.pageOpen(pageSettings) {
		t.Fatalf("Ctrl+Shift+T closed the page tab: %v", a.pages)
	}

	// The start page is already the activeTab and a page covers it: the key
	// still brings the start page back instead of being swallowed.
	a.activeTab = -1
	a.activePage = pageSettings
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyT)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Ctrl+Shift+T with the start page behind a page was swallowed: active=%q", a.activePage)
	}
}

// TestOpsPageEscDoesNotCloseItsTab: the script library is one of the seven page
// tabs and obeys the main window's Esc like the other six — Esc steps back to
// the session side and the tab stays on the strip; only its ✕ closes it. The
// library view does not claim Esc of its own any more (a second window-level
// Esc handler is a loose end even when the first one happens to win).
func TestOpsPageEscDoesNotCloseItsTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openOps()
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	if a.activePage != pageOps || !tt.HasText("脚本库") {
		t.Fatalf("the 脚本库 page is not in front: active=%q texts=%v", a.activePage, tt.Texts())
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Esc did not step out of the 脚本库 page: active=%q", a.activePage)
	}
	if !a.pageOpen(pageOps) || len(a.pages) != 1 {
		t.Fatalf("Esc closed the 脚本库 page tab; only its ✕ does: pages=%v", a.pages)
	}
	if _, ok := tt.Find("切换到 脚本库"); !ok {
		t.Fatalf("Esc took the 脚本库 tab off the strip: %v", tt.Texts())
	}
	if a.ops == nil || !a.ops.open {
		t.Fatalf("Esc cleared the library's own state: %+v", a.ops)
	}

	// A second Esc, now on the session side, leaves the tab where it is.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.activePage != "" || !a.pageOpen(pageOps) {
		t.Fatalf("an Esc on the session side touched the page tab: active=%q pages=%v", a.activePage, a.pages)
	}

	// The tab is still clickable: the page comes back.
	if r, ok := tt.Find("切换到 脚本库"); !ok {
		t.Fatalf("the 脚本库 tab is gone: %v", tt.Texts())
	} else {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	if a.activePage != pageOps {
		t.Fatalf("clicking the 脚本库 tab did not bring the page back: active=%q", a.activePage)
	}
}

// TestPageTitlesAndIcons pins the page list itself: every page has a title and
// an icon, and no two pages share an id.
func TestPageTitlesAndIcons(t *testing.T) {
	ids := append([]string(nil), pageIDs...)
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("page id %q is listed twice", id)
		}
		seen[id] = true
		if pageTitle(id) == "" || pageTitle(id) == id {
			t.Errorf("page %q has no title", id)
		}
		if pageIcon(id) == "" {
			t.Errorf("page %q has no icon", id)
		}
	}
}

// TestPageTabOverflowLayout: with the sessions and the pages both on the row,
// the layout counts them all: a narrow window overflows, the all-tabs menu
// lists the page tabs too, and picking one from it brings that page forward.
func TestPageTabOverflowLayout(t *testing.T) {
	a := readyApp(demoHosts...)
	for i := 1; i <= 12; i++ {
		tb := &terminalTab{id: i, host: "host-" + string(rune('a'+i))}
		a.tabs = append(a.tabs, tb)
	}
	a.activeTab = 0
	a.openSettings()
	a.openServers()
	a.openOps()
	tt := ui.NewTester(a.view, 820, 700)
	tt.Frame()

	// 12 sessions and 3 pages on 820 DIPs: the row overflows.
	if !a.tabRow.overflow {
		t.Fatalf("the row with %d sessions and %d pages in 820 DIPs did not overflow: %+v",
			len(a.tabs), len(a.pages), a.tabRow)
	}
	n := len(a.tabs) + len(a.pages)
	wantContent := float32(n)*a.tabRow.tabW + tabNewW + float32(n)*tabGap
	if d := a.tabRow.contentW - wantContent; d > 0.01 || d < -0.01 {
		t.Fatalf("contentW %.2f does not count the %d session + %d page tabs (want %.2f)",
			a.tabRow.contentW, len(a.tabs), len(a.pages), wantContent)
	}
	if a.tabRow.maxScroll <= 0 {
		t.Fatalf("an overflowing row must be scrollable: %+v", a.tabRow)
	}
	if _, ok := tt.Find("全部标签"); !ok {
		t.Fatalf("no all-tabs menu on an overflowing row: %v", tt.Texts())
	}
	// Scroll to the end: the page tabs are in the scrollable part of the row.
	a.tabScroll.X = a.tabRow.maxScroll
	a.invalidate()
	tt.Frame()
	if err := tt.Click("全部标签"); err != nil {
		t.Fatalf("open the all-tabs menu: %v", err)
	}
	tt.Frame()
	items := tt.Menu()
	found := false
	for _, it := range items {
		if it == pageTitle(pageOps) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the all-tabs menu does not list the page tabs: %v", items)
	}
	if err := tt.ChooseMenuItem(pageTitle(pageOps)); err != nil {
		t.Fatalf("choose the 脚本库 page from the all-tabs menu: %v", err)
	}
	tt.Frame()
	if a.activePage != pageOps {
		t.Fatalf("choosing 脚本库 in the all-tabs menu did not bring it forward: active=%q", a.activePage)
	}
	// And a session from the same menu leaves the page behind.
	if err := tt.Click("全部标签"); err != nil {
		t.Fatalf("open the all-tabs menu again: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("● host-d"); err != nil {
		t.Fatalf("choose a session from the all-tabs menu: %v", err)
	}
	tt.Frame()
	if a.activePage != "" || a.activeTab != 2 {
		t.Fatalf("choosing a session in the all-tabs menu did not show it: activePage=%q activeTab=%d", a.activePage, a.activeTab)
	}
}

// TestPageTabsRenderInNarrowWindow: every page fits a 720-DIP-wide content area
// as a tab (the narrowest the main window gets) — the page's own body is what
// scrolls, not the window.
func TestPageTabsRenderInNarrowWindow(t *testing.T) {
	for _, id := range []string{pageSettings, pageServers, pageActivity, pageCompleter} {
		a := readyApp(demoHosts...)
		a.pages = []string{id}
		a.activePage = id
		tt := ui.NewTester(a.view, 720, 620)
		tt.Frame()
		// The tab row is still inside the window and shows the page tab.
		if _, ok := tt.Find("切换到 " + pageTitle(id)); !ok {
			t.Errorf("%s: the page tab is missing at 720 wide: %v", id, tt.Texts())
		}
		// Nothing on the page draws past the window's right edge.
		for _, txt := range tt.Texts() {
			r, ok := tt.Find(txt)
			if !ok || strings.TrimSpace(txt) == "" {
				continue
			}
			if r.X+r.W > 721 {
				t.Errorf("%s: %q runs past the right edge at 720 wide: x=%.0f..%.0f", id, txt, r.X, r.X+r.W)
			}
		}
	}
}
