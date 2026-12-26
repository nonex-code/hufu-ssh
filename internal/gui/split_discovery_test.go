package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// splitMenuLabels is what a pane's split menu shows, in order.
func splitMenuLabels() []string {
	return []string{
		withShortcut("左右分屏", "pane:split_right"),
		withShortcut("上下分屏", "pane:split_down"),
		"-",
		withShortcut("放大当前分屏", "pane:zoom"),
		withShortcut("关闭当前分屏", "pane:close"),
		"-",
		"切换分屏：点击目标分屏，或 Ctrl+Alt+Shift+方向",
	}
}

// openSplitMenu clicks the split button of the pane whose "split:menu" label is
// at rect and returns the shown menu labels.
func openSplitMenu(t *testing.T, tt *ui.Tester, name string) []string {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no 分屏 button to click: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	return tt.Menu()
}

// TestToolbarSplitEntryOpensTheMenu is issue #31's first point: the split entry
// is a visible toolbar button (not just a shortcut), its tooltip carries the
// key, and its menu lists the split actions with the keys from the shortcut
// table. With one pane, enlarge and close are disabled.
func TestToolbarSplitEntryOpensTheMenu(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	tb, _, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{tb}
	a.groups = nil
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()

	// The button is there, with its key in the tooltip.
	r, ok := tt.Find("分屏")
	if !ok {
		t.Fatalf("the toolbar has no split entry: %v", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if want := withShortcut("分屏", "pane:split_right"); !tt.HasText(want) {
		t.Fatalf("the split button has no tooltip %q: %v", want, tt.Texts())
	}
	tt.Move(0, 0)
	tt.Frame()

	// The button is actually drawn (not a blank box).
	img := tt.Image()
	if ink := inkIn(img, r); ink == 0 {
		t.Fatalf("the split button draws nothing at %+v", r)
	}

	// Its menu: four actions with the keys from the shortcut table, and the
	// last muted line on how to switch panes.
	menu := openSplitMenu(t, tt, "分屏")
	if got, want := strings.Join(menu, "|"), strings.Join(splitMenuLabels(), "|"); got != want {
		t.Fatalf("split menu = %q, want %q", got, want)
	}
	for _, id := range []string{"pane:split_right", "pane:split_down", "pane:zoom", "pane:close"} {
		if k := shortcutHint(id); k == "" {
			t.Fatalf("no shortcut bound to %s", id)
		}
	}

	// One pane: closing the current pane and enlarging are disabled.
	if err := tt.ChooseMenuItem(withShortcut("关闭当前分屏", "pane:close")); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("关闭当前分屏 with one pane = %v, want disabled", err)
	}
	tt.CloseMenu()
	menu = openSplitMenu(t, tt, "分屏")
	if err := tt.ChooseMenuItem(withShortcut("放大当前分屏", "pane:zoom")); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("放大当前分屏 with one pane = %v, want disabled", err)
	}
	tt.CloseMenu()

	// Choosing 左右分屏 splits this pane: two panes now.
	menu = openSplitMenu(t, tt, "分屏")
	if err := tt.ChooseMenuItem(withShortcut("左右分屏", "pane:split_right")); err != nil {
		t.Fatalf("choose 左右分屏: %v", err)
	}
	tt.Frame()
	if n := len(a.groupAt(0).panes()); n != 2 {
		t.Fatalf("after the menu split: %d panes, want 2", n)
	}
	tt.CloseMenu()
}

// TestSplitMenuActionsOnASplitPane: with a split, 关闭当前分屏 closes only the
// pane whose menu was used, and the menu's enlarge entry reads 还原当前分屏
// while one pane is enlarged and puts the split back (issue #31).
func TestSplitMenuActionsOnASplitPane(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	g, p1, p2, _, _ := splitLiveTab(t, a, "prod", "staging", splitLR)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()

	// The menu of the left pane (its toolbar button comes first): enlarge puts
	// the split back, then restore brings the two panes back.
	r, ok := tt.Find("分屏")
	if !ok {
		t.Fatalf("no split button on the split panes: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(withShortcut("放大当前分屏", "pane:zoom")); err != nil {
		t.Fatalf("choose 放大当前分屏: %v", err)
	}
	tt.Frame()
	if g.zoom != p1 {
		t.Fatalf("zoom = %v, want the pane whose menu asked (%v)", g.zoom, p1)
	}
	// The zoomed pane's menu now says 还原当前分屏.
	menu := openSplitMenu(t, tt, "分屏")
	wantZoom := splitMenuLabels()
	wantZoom[3] = withShortcut("还原当前分屏", "pane:zoom")
	if got, want := strings.Join(menu, "|"), strings.Join(wantZoom, "|"); got != want {
		t.Fatalf("zoomed split menu = %q, want %q", got, want)
	}
	if err := tt.ChooseMenuItem(withShortcut("还原当前分屏", "pane:zoom")); err != nil {
		t.Fatalf("choose 还原当前分屏: %v", err)
	}
	tt.Frame()
	if g.zoom != nil {
		t.Fatal("还原当前分屏 left the pane enlarged")
	}

	// 关闭当前分屏 closes just the pane of the menu that asked: the left one.
	menu = openSplitMenu(t, tt, "分屏")
	if !containsString(menu, withShortcut("关闭当前分屏", "pane:close")) {
		t.Fatalf("no close entry: %v", menu)
	}
	if err := tt.ChooseMenuItem(withShortcut("关闭当前分屏", "pane:close")); err != nil {
		t.Fatalf("choose 关闭当前分屏: %v", err)
	}
	tt.Frame()
	panes := a.groupAt(0).panes()
	if len(panes) != 1 || panes[0] != p2 || len(a.tabs) != 1 {
		t.Fatalf("after closing one pane from its menu: %d panes (want p2 alone), %d tabs", len(panes), len(a.tabs))
	}
	if !p1.closed {
		t.Fatal("the pane whose menu asked was not the one closed")
	}
}

// TestSplitMenuOnALocalShell: a local shell tab has the same entry and can be
// split from it (issue #31).
func TestSplitMenuOnALocalShell(t *testing.T) {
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
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()

	menu := openSplitMenu(t, tt, "分屏")
	if got, want := strings.Join(menu, "|"), strings.Join(splitMenuLabels(), "|"); got != want {
		t.Fatalf("local split menu = %q, want %q", got, want)
	}
	if err := tt.ChooseMenuItem(withShortcut("上下分屏", "pane:split_down")); err != nil {
		t.Fatalf("choose 上下分屏 on a local tab: %v", err)
	}
	tt.Frame()
	panes := a.groupAt(0).panes()
	if len(panes) != 2 {
		t.Fatalf("local split: %d panes, want 2", len(panes))
	}
	for _, p := range panes {
		if !p.isLocal() {
			t.Fatalf("pane %d is not a local shell", p.id)
		}
	}
}

// TestPaneTitleBarsOnlyWhenSplit is issue #31's second point: a split gives
// every pane a thin title bar (host, and a ✕ that closes just that pane);
// clicking the title bar activates the pane; a lone pane has no title bar.
func TestPaneTitleBarsOnlyWhenSplit(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	p1, sh1, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{p1}
	a.groups = nil
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()

	// One pane: no title bar, no per-pane close button.
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "关闭此分屏") {
			t.Fatalf("a lone pane has a title bar close button: %q", text)
		}
	}

	// Split: two panes, two title bars, each with its host and its own ✕.
	p2, _, _ := focusTab(t, a, 2, "staging", true)
	g := a.groupAt(0)
	if !g.split(p1, splitLR, p2) {
		t.Fatal("split failed")
	}
	a.setActivePane(g, p2)
	a.askTerminalFocus()
	tt.Frame()
	for _, want := range []string{"关闭此分屏 prod", "关闭此分屏 staging"} {
		if !tt.HasText(want) {
			t.Fatalf("the split is missing the title bar button %q: %v", want, tt.Texts())
		}
	}

	// Clicking the left pane's title bar gives it the keyboard.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the left title bar: %v", err)
	}
	tt.Frame()
	if g.active != p1 || a.activeTerminal() != p1 {
		t.Fatalf("clicking the title bar left the active pane = %v", g.active)
	}
	tt.Type("k")
	tt.Frame()
	waitWritten(t, sh1, "k")

	// The ✕ of the right pane closes that pane alone.
	if err := tt.Click("关闭此分屏 staging"); err != nil {
		t.Fatalf("click the right pane's ✕: %v", err)
	}
	tt.Frame()
	if panes := a.groupAt(0).panes(); len(panes) != 1 || panes[0] != p1 {
		t.Fatalf("after the title bar ✕: %d panes, want only prod", len(panes))
	}
	if len(a.tabs) != 1 || !p2.closed {
		t.Fatalf("the tab went with the pane: %d tabs, p2.closed=%v", len(a.tabs), p2.closed)
	}
	// Back to one pane: the title bar is gone again.
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "关闭此分屏") {
			t.Fatalf("the title bar stayed on the lone pane: %q", text)
		}
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestEnglishSplitViewHasNoChinese: the split's own labels — the toolbar entry,
// its menu and the per-pane title bars with their ✕ (the ✕'s accessibility
// label included) — have English entries (review S1).
func TestEnglishSplitViewHasNoChinese(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	splitLiveTab(t, a, "prod", "staging", splitLR)
	// After readyApp, which resets the language to Chinese (as the other
	// English-view tests do).
	setLanguage("en")
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English split view leaked Chinese: %q", text)
		}
	}
	// The entry and its menu speak English too.
	r, ok := tt.Find("Split panes")
	if !ok {
		t.Fatalf("the split entry has no English label: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	for _, want := range []string{
		"Split left/right (Ctrl+Shift+\\)",
		"Split top/bottom (Ctrl+Shift+-)",
		"Enlarge the current pane (Ctrl+Shift+M)",
		"Close the current pane (Ctrl+Shift+X)",
	} {
		if !containsString(tt.Menu(), want) {
			t.Fatalf("the English split menu is missing %q: %v", want, tt.Menu())
		}
	}
	tt.CloseMenu()
}
