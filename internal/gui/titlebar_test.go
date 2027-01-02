package gui

import (
	"image/color"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// menu row button labels in the order they must read from left to right (#25).
// AI Copilot is absent from these tests (no AI engine), so it is not listed.
//
// The pages (活动日志 / 命令补全 / 脚本库 / 命令策略 / AI Copilot) are not buttons
// on this row any more: the row is the window's title bar, and every page is
// opened from the new-tab menu's 页面 submenu (design #109 D2).
var titleBarMenuLabels = []string{
	"服务器管理",
	"复制 MCP 配置",
	"设置",
	"帮助",
	"锁定",
}

func themeLabel(t *testing.T, tt *ui.Tester) string {
	t.Helper()
	for _, l := range tt.Texts() {
		if strings.HasPrefix(l, "主题：") {
			return l
		}
	}
	t.Fatalf("no quick theme button in %v", tt.Texts())
	return ""
}

// TestTitleBarHasTwoRows: the title bar is a menu row on top (inside the title
// bar height, where the native window buttons are) and a tab row beneath it.
func TestTitleBarHasTwoRows(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}, {id: 2, host: "staging"}}
	tt := ui.NewTester(a.view, 1000, 700)

	// The menu row sits in the title bar, above the tab row.
	for _, label := range titleBarMenuLabels {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("menu row is missing %q: %v", label, tt.Texts())
		}
		if r.Y+r.H > titleBarH {
			t.Errorf("%q is at y=%.0f..%.0f, outside the %.0f-tall menu row", label, r.Y, r.Y+r.H, titleBarH)
		}
	}
	home, ok := tt.Find("主页")
	if !ok {
		t.Fatalf("home tab missing: %v", tt.Texts())
	}
	if home.Y < titleBarH {
		t.Errorf("the home tab starts at y=%.0f, inside the menu row (%.0f)", home.Y, titleBarH)
	}
	if home.Y+home.H > titleBarH+controlH+10 {
		t.Errorf("the tab row is %.0f tall below the menu row, want about %.0f", home.Y+home.H-titleBarH, controlH)
	}
	// The tab row starts at the left edge (its own padding, not the menu's).
	if home.X > 16 {
		t.Errorf("the tab row starts at x=%.0f, want the left padding", home.X)
	}
	// The brand is at the left of the menu row, left of the first button.
	brand, ok := tt.Find("虎符 hufu-ssh")
	if !ok {
		t.Fatalf("the menu row has no product name: %v", tt.Texts())
	}
	first, _ := tt.Find("服务器管理")
	if brand.X >= first.X {
		t.Errorf("brand at x=%.0f is not left of the first menu button (x=%.0f)", brand.X, first.X)
	}
	if brand.X < 8 {
		t.Errorf("brand at x=%.0f is inside the window edge", brand.X)
	}
	// Settings, help and lock are on the menu row, in that order.
	set, _ := tt.Find("设置")
	help, _ := tt.Find("帮助")
	lock, _ := tt.Find("锁定")
	if !(set.X < help.X && help.X < lock.X) {
		t.Errorf("system buttons out of order: settings=%.0f help=%.0f lock=%.0f", set.X, help.X, lock.X)
	}
}

// TestTitleBarMenuOrderAndGroups: the menu buttons read in order, and the gap
// between two groups is wider than the gap inside one (each stripGroup draws a
// hairline between them).
func TestTitleBarMenuOrderAndGroups(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)

	rects := make([]ui.Rect, 0, len(titleBarMenuLabels))
	for _, label := range titleBarMenuLabels {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("menu row is missing %q", label)
		}
		rects = append(rects, r)
	}
	for i := 1; i < len(rects); i++ {
		if rects[i].X <= rects[i-1].X+rects[i-1].W {
			t.Errorf("%q (x=%.0f) is not right of %q (x=%.0f..%.0f)",
				titleBarMenuLabels[i], rects[i].X, titleBarMenuLabels[i-1], rects[i-1].X, rects[i-1].X+rects[i-1].W)
		}
	}
	// Gaps: 设置→帮助→锁定 are one group (the system group); 服务器管理→复制 MCP
	// 配置 crosses a group boundary.
	gap := func(i int) float32 { return rects[i].X - (rects[i-1].X + rects[i-1].W) }
	inGroup := gap(3) // 设置 → 帮助
	between := gap(1) // 服务器管理 → 复制 MCP 配置
	if between <= inGroup {
		t.Errorf("the group boundary gap (%.0f) must exceed the in-group gap (%.0f)", between, inGroup)
	}
	// The quick theme button is its own group, between the MCP button and
	// the system group.
	mcp, _ := tt.Find("复制 MCP 配置")
	theme, ok := tt.Find(themeLabel(t, tt))
	if !ok {
		t.Fatal("no quick theme button")
	}
	set, _ := tt.Find("设置")
	if !(mcp.X+mcp.W < theme.X && theme.X+theme.W < set.X) {
		t.Errorf("theme button (x=%.0f) is not between MCP (x=%.0f..%.0f) and settings (x=%.0f)",
			theme.X, mcp.X, mcp.X+mcp.W, set.X)
	}
}

// TestTitleBarDividerOnlyOnce: exactly one hairline runs across the window
// under the strip, below the tab row.
func TestTitleBarDividerOnlyOnce(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	img := tt.Image()
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	bg := img.RGBAAt(2, h-2)

	isBackground := func(c color.RGBA) bool { return c == bg }
	// A divider row: one colour across the whole width, and not the page
	// background.
	var dividerRows []int
	for y := 0; y < h && float32(y) < titleBarH+controlH+40; y++ {
		c := img.RGBAAt(1, y)
		if isBackground(c) {
			continue
		}
		uniform := true
		for x := 1; x < w-1; x++ {
			if img.RGBAAt(x, y) != c {
				uniform = false
				break
			}
		}
		if uniform {
			dividerRows = append(dividerRows, y)
		}
	}
	if len(dividerRows) == 0 {
		t.Fatalf("no full-width hairline found under the strip")
	}
	// Contiguous rows are one divider.
	groups := 1
	for i := 1; i < len(dividerRows); i++ {
		if dividerRows[i] != dividerRows[i-1]+1 {
			groups++
		}
	}
	if groups != 1 {
		t.Fatalf("found %d full-width hairlines in the strip, want 1 (rows %v)", groups, dividerRows)
	}
	wantY := int(titleBarH + controlH + 8)
	if y := dividerRows[0]; y < wantY-2 || y > wantY+2 {
		t.Errorf("the divider is at y=%d, want about %d (right under the tab row)", y, wantY)
	}
}

// TestTabsRowTakesTheWholeWidth: a crowd of tabs scrolls inside the tab row
// and never moves or squeezes the menu buttons above it.
func TestTabsRowTakesTheWholeWidth(t *testing.T) {
	const width = 900
	one := readyApp(demoHosts...)
	one.tabs = []*terminalTab{{id: 1, host: "prod"}}
	t1 := ui.NewTester(one.view, width, 700)
	before, ok := t1.Find("设置")
	if !ok {
		t.Fatal("no settings button")
	}

	many := readyApp(demoHosts...)
	for i := 0; i < 40; i++ {
		many.tabs = append(many.tabs, &terminalTab{id: i + 1, host: "prod"})
	}
	t2 := ui.NewTester(many.view, width, 700)
	after, ok := t2.Find("设置")
	if !ok {
		t.Fatalf("settings button lost with 40 tabs: %v", t2.Texts())
	}
	if before.X != after.X {
		t.Errorf("the menu row moved with 40 tabs open: settings x %.0f -> %.0f", before.X, after.X)
	}
	// The last menu button still ends inside the window.
	lock, ok := t2.Find("锁定")
	if !ok {
		t.Fatal("lock button missing with 40 tabs")
	}
	if lock.X+lock.W > width {
		t.Errorf("lock button ends at %.0f, past the window (%d)", lock.X+lock.W, width)
	}
	// The menu buttons stay on the menu row and the tabs on the tab row.
	if lock.Y+lock.H > titleBarH {
		t.Errorf("lock button fell off the menu row: y=%.0f..%.0f", lock.Y, lock.Y+lock.H)
	}
	home, ok := t2.Find("主页")
	if !ok {
		t.Fatal("home tab missing with 40 tabs")
	}
	if home.Y < titleBarH {
		t.Errorf("home tab at y=%.0f is inside the menu row", home.Y)
	}
}

// TestTabsStillClickAndSwitch: the tab row stayed interactive under the new
// layout — a tab click switches to it, and the new-tab button is on row 2.
func TestTabsStillClickAndSwitch(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod"}, {id: 2, host: "staging"}}
	a.activeTab = -1
	tt := ui.NewTester(a.view, 1000, 700)

	if err := tt.Click("prod"); err != nil {
		t.Fatalf("clicking a tab: %v", err)
	}
	if a.activeTab != 0 {
		t.Fatalf("activeTab = %d, want 0 after clicking prod", a.activeTab)
	}
	newTab, ok := tt.Find("新建标签")
	if !ok {
		t.Fatal("new-tab button missing")
	}
	if newTab.Y < titleBarH {
		t.Errorf("new-tab button at y=%.0f is in the menu row", newTab.Y)
	}
}

// TestCompleterEntryIsInTheMenuRow (#27): command completion is a window-wide
// tool now. Its button lives on the menu row, and the session toolbar no
// longer carries one.
// TestCompleterEntryIsInTheNewTabMenu (#27, #109 D2): command completion is a
// window-wide page. Its button left the menu row (that row is the title bar),
// and the session toolbar no longer carries one either: the page opens from the
// new-tab menu's 页面 submenu.
func TestCompleterEntryIsInTheNewTabMenu(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1000, 700)

	n := 0
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "命令补全") {
			n++
		}
	}
	if n != 0 {
		t.Fatalf("命令补全 still appears %d times in the window, want 0 (the menu row is the title bar now): %v", n, tt.Texts())
	}
	// The entry is reachable: 新建标签 → 页面 → 命令补全 opens the page as a tab.
	if err := tt.Click("新建标签"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("命令补全")); err != nil {
		t.Fatal(err)
	}
	if a.activePage != pageCompleter || !a.pageOpen(pageCompleter) {
		t.Fatalf("the 命令补全 page did not open as a tab: active=%q pages=%v", a.activePage, a.pages)
	}

	// Global: with no active session the panel still renders.
	a.activeTab = -1
	pt := ui.NewTester(a.completerPanelView, 800, 600)
	for _, want := range []string{"命令补全", "最常用命令", "缩写", "数据"} {
		if !pt.HasText(want) {
			t.Fatalf("completion panel without an active session is missing %q: %v", want, pt.Texts())
		}
	}
}
