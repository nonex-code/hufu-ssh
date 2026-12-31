package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
)

// stubShortcutContainers gives the container pane a probe that answers at once,
// so the shortcut tests never reach a daemon.
func stubShortcutContainers(tb *terminalTab) {
	tb.containerPane.hooks = &containerHooks{
		probe: func(context.Context, string) (container.ProbeResult, error) {
			return container.ProbeResult{}, nil
		},
		run:   func(context.Context, string, string, bool, int64) (string, error) { return "", nil },
		write: func(context.Context, string, string, bool) (string, string, error) { return "", "", nil },
	}
}

// press sends a key and runs the frame the action asks for.
func press(tt *ui.Tester, mods ui.Modifiers, key ui.Key) {
	tt.Key(mods, key)
	tt.Frame()
}

func TestShortcutTabs(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{
		{id: 1, host: "one", forwardPane: newForwardPane()},
		{id: 2, host: "two", forwardPane: newForwardPane()},
	}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1000, 700)

	// Ctrl+Shift+T goes back to the start page, where a new connection is made.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyT)
	if a.activeTab != -1 {
		t.Fatalf("after Ctrl+Shift+T: activeTab = %d, want the home page", a.activeTab)
	}
	// On the home page it stays there.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyT)
	if a.activeTab != -1 {
		t.Fatalf("Ctrl+Shift+T on the home page moved to %d", a.activeTab)
	}

	// Ctrl+Alt+digit switches to that session tab.
	press(tt, ui.Ctrl|ui.Alt, ui.Key2)
	if a.activeTab != 1 {
		t.Fatalf("after Ctrl+Alt+2: activeTab = %d, want 1", a.activeTab)
	}
	press(tt, ui.Ctrl|ui.Alt, ui.Key1)
	if a.activeTab != 0 {
		t.Fatalf("after Ctrl+Alt+1: activeTab = %d, want 0", a.activeTab)
	}
	// A number past the last tab does nothing.
	press(tt, ui.Ctrl|ui.Alt, ui.Key9)
	if a.activeTab != 0 {
		t.Fatalf("Ctrl+Alt+9 went to %d", a.activeTab)
	}

	// Ctrl+Shift+W closes the tab in front; on the home page it does nothing.
	press(tt, ui.Ctrl|ui.Shift, ui.KeyT)
	press(tt, ui.Ctrl|ui.Shift, ui.KeyW)
	if len(a.tabs) != 2 {
		t.Fatalf("Ctrl+Shift+W on the home page closed a tab: %d left", len(a.tabs))
	}
	press(tt, ui.Ctrl|ui.Alt, ui.Key2)
	press(tt, ui.Ctrl|ui.Shift, ui.KeyW)
	if len(a.tabs) != 1 || a.tabs[0].id != 1 || a.activeTab != 0 {
		t.Fatalf("after Ctrl+Shift+W: %d tabs, activeTab %d", len(a.tabs), a.activeTab)
	}
}

// TestCycleTabReachesPageTabs: Ctrl+Tab walks every tab of the strip in the
// strip's own order — the start page, the sessions, then the page tabs in the
// order they were opened — so a page tab (设置, 资产 …) is reachable from the
// keyboard and not with the mouse only (user, 2027-02). Ctrl+Shift+Tab walks the
// same order backwards. A page in front is named by activePage alone: landing on
// a session leaves the page and asks the keyboard back to its terminal.
func TestCycleTabReachesPageTabs(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{
		{id: 1, host: "one", forwardPane: newForwardPane()},
		{id: 2, host: "two", forwardPane: newForwardPane()},
	}
	a.openPage(pageSettings)
	a.openPage(pageServers) // pages: 设置 then 资产, in the order they were opened
	a.activeTab = -1
	a.activePage = ""

	steps := []struct {
		tab  int
		page string
	}{
		{0, ""},           // the start page -> the first session
		{1, ""},           // the second session
		{1, pageSettings}, // the first page tab; the session stays under it
		{1, pageServers},  // the second page tab
		{-1, ""},          // and around to the start page
	}
	for i, st := range steps {
		a.refocusTerm = false
		a.cycleTab(1)
		if a.activeTab != st.tab || a.activePage != st.page {
			t.Fatalf("after %d Ctrl+Tab: activeTab=%d activePage=%q, want activeTab=%d activePage=%q",
				i+1, a.activeTab, a.activePage, st.tab, st.page)
		}
		if a.activePage != "" && !a.pageOpen(a.activePage) {
			t.Fatalf("after %d Ctrl+Tab: the page in front %q is not an open page tab: %v", i+1, a.activePage, a.pages)
		}
		// A page in front owns the keyboard; a session in front asks for its
		// terminal back.
		if want := st.page == ""; a.refocusTerm != want {
			t.Fatalf("after %d Ctrl+Tab: refocusTerm=%v, want %v (activePage=%q)", i+1, a.refocusTerm, want, a.activePage)
		}
		if len(a.tabs) != 2 || len(a.pages) != 2 {
			t.Fatalf("after %d Ctrl+Tab: the tabs changed: %d sessions, pages %v", i+1, len(a.tabs), a.pages)
		}
	}

	// Backwards from the start page: the last page tab, then the one before it,
	// then the last session — each page tab left behind the session it covers.
	// The start page was the tab in front, so the session stays where it was.
	back := []struct {
		tab  int
		page string
	}{
		{-1, pageServers},
		{-1, pageSettings},
		{1, ""},
		{0, ""},
		{-1, ""},
	}
	for i, st := range back {
		a.cycleTab(-1)
		if a.activeTab != st.tab || a.activePage != st.page {
			t.Fatalf("after %d Ctrl+Shift+Tab: activeTab=%d activePage=%q, want activeTab=%d activePage=%q",
				i+1, a.activeTab, a.activePage, st.tab, st.page)
		}
	}
}

// TestCycleTabWithOnlyPagesOpen: a window with no session at all still cycles
// through its page tabs — the page tab is a tab, so the keyboard must reach it.
func TestCycleTabWithOnlyPagesOpen(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openPage(pageSettings)
	a.activeTab = -1
	a.activePage = ""
	a.cycleTab(1)
	if a.activePage != pageSettings || a.activeTab != -1 {
		t.Fatalf("Ctrl+Tab to the only page tab: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	a.cycleTab(1)
	if a.activePage != "" || a.activeTab != -1 {
		t.Fatalf("Ctrl+Tab wrapped to activeTab=%d activePage=%q, want the start page", a.activeTab, a.activePage)
	}
	// Nothing to cycle through at all: Ctrl+Tab is a no-op, not a crash.
	b := readyApp(demoHosts...)
	b.cycleTab(1)
	b.cycleTab(-1)
	if b.activeTab != -1 || b.activePage != "" || len(b.pages) != 0 {
		t.Fatalf("Ctrl+Tab on an empty window changed it: activeTab=%d activePage=%q pages=%v", b.activeTab, b.activePage, b.pages)
	}
}

// TestShortcutCtrlTabReachesAPageTab: the key the user reported — Ctrl+Tab in a
// rendered window must bring a page tab (设置) to the front and back to the start
// page, while Ctrl+Alt+N still counts session tabs only.
func TestShortcutCtrlTabReachesAPageTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{{id: 1, host: "one", forwardPane: newForwardPane()}}
	a.activeTab = -1
	a.openSettings()
	a.activePage = "" // the page tab is open on the strip, the session side is in front
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()

	// home -> the first session -> the 设置 page tab.
	press(tt, ui.Ctrl, ui.KeyTab)
	if a.activeTab != 0 || a.activePage != "" {
		t.Fatalf("Ctrl+Tab from the start page: activeTab=%d activePage=%q, want the session", a.activeTab, a.activePage)
	}
	press(tt, ui.Ctrl, ui.KeyTab)
	if a.activePage != pageSettings {
		t.Fatalf("Ctrl+Tab did not bring the 设置 page tab to the front: activeTab=%d activePage=%q", a.activeTab, a.activePage)
	}
	if !tt.HasText("窗口外观") {
		t.Fatalf("the page tab in front is not what the window shows: %v", tt.Texts())
	}
	// Ctrl+Alt+2 is past the last session tab: it does nothing, and it never
	// picks a page tab by number (the shortcuts page says 会话标签).
	press(tt, ui.Ctrl|ui.Alt, ui.Key2)
	if a.activePage != pageSettings || a.activeTab != 0 {
		t.Fatalf("Ctrl+Alt+2 with one session: activeTab=%d activePage=%q, want the page still in front", a.activeTab, a.activePage)
	}
	// From the last tab of the strip Ctrl+Tab wraps to the start page.
	press(tt, ui.Ctrl, ui.KeyTab)
	if a.activePage != "" || a.activeTab != -1 {
		t.Fatalf("Ctrl+Tab from the page tab: activeTab=%d activePage=%q, want the start page", a.activeTab, a.activePage)
	}
}

func TestShortcutPanes(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "demo", forwardPane: newForwardPane()}
	stubShortcutContainers(tb)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)

	steps := []struct {
		key  ui.Key
		want tabMode
	}{
		{ui.Key2, modeFiles},
		{ui.Key3, modeForward},
		{ui.Key4, modeMonitor},
		{ui.Key5, modeContainer},
		{ui.Key1, modeTerminal},
	}
	for _, st := range steps {
		press(tt, ui.Ctrl|ui.Shift, st.key)
		if tb.mode() != st.want {
			t.Fatalf("after Ctrl+Shift+%v: mode = %v, want %v", st.key, tb.mode(), st.want)
		}
	}
	// The key of the pane already showing leaves it open, as the button does:
	// pressing it twice must not toggle the pane away.
	press(tt, ui.Ctrl|ui.Shift, ui.Key2)
	press(tt, ui.Ctrl|ui.Shift, ui.Key2)
	if tb.mode() != modeFiles {
		t.Fatalf("Ctrl+Shift+2 twice: mode = %v, want files", tb.mode())
	}

	// A local shell has no remote panes: the pane keys leave it alone.
	sh := localshell.Shell{Key: "cmd", Label: "命令提示符 (cmd)"}
	lt := &terminalTab{
		id: 2, host: sh.Label, label: sh.Label, status: tabLive,
		forwardPane: newForwardPane(), localShell: &sh,
	}
	a.tabs = append(a.tabs, lt)
	a.activeTab = 1
	tt.Frame()
	for _, k := range []ui.Key{ui.Key2, ui.Key3, ui.Key4, ui.Key5} {
		press(tt, ui.Ctrl|ui.Shift, k)
		if lt.mode() != modeTerminal {
			t.Fatalf("local shell switched to %v on Ctrl+Shift+%v", lt.mode(), k)
		}
	}

	// On the home page there is no session to switch.
	a.activeTab = -1
	tt.Frame()
	press(tt, ui.Ctrl|ui.Shift, ui.Key2)
	if a.activeTab != -1 || lt.mode() != modeTerminal {
		t.Fatalf("a pane key on the home page did something: activeTab %d, mode %v", a.activeTab, lt.mode())
	}
}

func TestShortcutRefreshPanes(t *testing.T) {
	cases := []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Ctrl+Shift+R", ui.Ctrl | ui.Shift, ui.KeyR},
		{"F5", 0, ui.KeyF5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := readyApp(demoHosts...)
			tb := &terminalTab{id: 1, host: "demo", forwardPane: newForwardPane()}
			tb.containerPane.open = true
			stubShortcutContainers(tb)
			a.tabs = []*terminalTab{tb}
			a.activeTab = 0
			tt := ui.NewTester(a.view, 1200, 700)

			before := tb.containerPane.gen
			press(tt, tc.mods, tc.key)
			if tb.containerPane.gen != before+1 {
				t.Fatalf("after %s: gen = %d, want %d", tc.name, tb.containerPane.gen, before+1)
			}
		})
	}
}

func TestShortcutGlobalActions(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)

	var got []string
	saveSettings, saveServers := shortcutOpenSettings, shortcutOpenServers
	saveActivity, saveCompleter := shortcutOpenActivity, shortcutOpenCompleter
	saveOps := shortcutOpenOps
	t.Cleanup(func() {
		shortcutOpenSettings, shortcutOpenServers = saveSettings, saveServers
		shortcutOpenActivity, shortcutOpenCompleter = saveActivity, saveCompleter
		shortcutOpenOps = saveOps
	})
	shortcutOpenSettings = func(*App) { got = append(got, "settings") }
	shortcutOpenServers = func(*App) { got = append(got, "servers") }
	shortcutOpenActivity = func(*App) { got = append(got, "activity") }
	shortcutOpenCompleter = func(*App) { got = append(got, "completer") }
	shortcutOpenOps = func(*App) { got = append(got, "ops") }

	for _, c := range []struct {
		key  ui.Key
		want string
	}{
		{ui.KeyE, "settings"},
		{ui.KeyS, "servers"},
		{ui.KeyL, "activity"},
		{ui.KeyH, "completer"},
		{ui.Key6, "ops"},
	} {
		got = nil
		press(tt, ui.Ctrl|ui.Shift, c.key)
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("Ctrl+Shift+%v opened %v, want %q", c.key, got, c.want)
		}
	}

	// Ctrl+Shift+A opens the AI Copilot page tab, as the menu row's button does
	// (singleton, like every page). The sidebar beside the sessions is the
	// page's own 停靠为侧栏 switch now, not a second meaning for this key.
	if a.aiPanel.open {
		t.Fatal("the AI sidebar starts open")
	}
	press(tt, ui.Ctrl|ui.Shift, ui.KeyA)
	if !a.pageOpen(pageCopilot) || a.activePage != pageCopilot {
		t.Fatalf("Ctrl+Shift+A did not open the AI Copilot page: pages=%v active=%q", a.pages, a.activePage)
	}
	if a.aiPanel.open {
		t.Fatal("Ctrl+Shift+A opened the sidebar too; the page's dock switch owns that")
	}
	press(tt, ui.Ctrl|ui.Shift, ui.KeyA)
	if len(a.pages) != 1 || a.activePage != pageCopilot {
		t.Fatalf("a second Ctrl+Shift+A changed the page tabs: pages=%v active=%q", a.pages, a.activePage)
	}
}

// TestShortcutsDoNotStealTerminalKeys locks in the rule behind the scheme: the
// keys a shell or a full-screen program needs reach the focused terminal, while
// the GUI shortcuts are claimed at the window level and act on the panes.
func TestShortcutsDoNotStealTerminalKeys(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "demo", forwardPane: newForwardPane()}
	stubShortcutContainers(tb)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	var got []ui.InputEvent
	tt := ui.NewTester(func(c *ui.Context) {
		a.shortcuts(c)
		ui.Box(c).Focusable().AutoFocus().HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown {
				got = append(got, ev)
				return true
			}
			return false
		})
	}, 600, 400)

	shellKeys := []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Ctrl+C", ui.Ctrl, ui.KeyC},
		{"Ctrl+D", ui.Ctrl, ui.KeyD},
		{"Ctrl+Z", ui.Ctrl, ui.KeyZ},
		{"Ctrl+R", ui.Ctrl, ui.KeyR},
		{"Ctrl+W", ui.Ctrl, ui.KeyW},
		{"Ctrl+L", ui.Ctrl, ui.KeyL},
		{"Ctrl+A", ui.Ctrl, ui.KeyA},
		{"Ctrl+E", ui.Ctrl, ui.KeyE},
		{"Ctrl+K", ui.Ctrl, ui.KeyK},
		{"Ctrl+U", ui.Ctrl, ui.KeyU},
		{"Esc", 0, ui.KeyEscape},
		{"F5", 0, ui.KeyF5},
	}
	for _, k := range shellKeys {
		got = nil
		press(tt, k.mods, k.key)
		if len(got) != 1 || got[0].Key != k.key || got[0].Mods != k.mods {
			t.Fatalf("%s did not reach the focused terminal: %v", k.name, got)
		}
	}

	// A GUI shortcut is claimed before the terminal sees it: the pane changes
	// and the terminal gets nothing.
	got = nil
	press(tt, ui.Ctrl|ui.Shift, ui.Key2)
	if len(got) != 0 {
		t.Fatalf("the terminal received a GUI shortcut: %v", got)
	}
	if tb.mode() != modeFiles {
		t.Fatalf("Ctrl+Shift+2 did not switch the pane: mode = %v", tb.mode())
	}
}

// TestShortcutTableIsSafe holds the scheme to its rule: no two actions share a
// key, and no shell control character (Ctrl+letter) or bare key is bound — the
// only Ctrl-without-Shift binding is Ctrl+Tab, which no shell reads as a
// control character.
func TestShortcutTableIsSafe(t *testing.T) {
	seen := map[ui.Modifiers]map[ui.Key]string{}
	for _, sc := range guiShortcutList {
		if seen[sc.mods] == nil {
			seen[sc.mods] = map[ui.Key]string{}
		}
		if prev, ok := seen[sc.mods][sc.key]; ok {
			t.Errorf("%s is bound to both %s and %s", sc.keys, prev, sc.id)
		}
		seen[sc.mods][sc.key] = sc.id

		switch sc.mods {
		case ui.Ctrl:
			if sc.key != ui.KeyTab {
				t.Errorf("%s (%s) binds Ctrl without Shift: a shell control character", sc.keys, sc.id)
			}
		case 0:
			t.Errorf("%s (%s) binds a bare key: a terminal needs it", sc.keys, sc.id)
		}
	}
}

func TestShortcutTooltips(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "demo", forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)

	for _, want := range []struct{ label, tip string }{
		{"详情", "详情 (Ctrl+Shift+4)"},
		{"终端", "终端 (Ctrl+Shift+1)"},
		{"设置", "设置 (Ctrl+Shift+E)"},
		{"主页", "主页 (Ctrl+Shift+T)"},
	} {
		r, ok := tt.Find(want.label)
		if !ok {
			t.Fatalf("missing %q in %v", want.label, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText(want.tip) {
			t.Fatalf("no tooltip %q for %q: %v", want.tip, want.label, tt.Texts())
		}
		tt.Move(0, 0)
		tt.Advance(time.Second)
		tt.Frame()
	}
}

func TestShortcutSettingsPageListsEveryBinding(t *testing.T) {
	a := readyApp(demoHosts...)
	a.settingsTab = "shortcuts"
	tt := ui.NewTester(a.settingsView, 840, 600)

	for _, want := range []string{"快捷键", "键盘操作整个界面", "标签", "面板（当前会话）", "全局"} {
		if !tt.HasText(want) {
			t.Fatalf("the shortcuts page is missing %q: %v", want, tt.Texts())
		}
	}
	for _, sc := range guiShortcutList {
		// The Ctrl+Alt digits are one row of the page, not nine.
		if strings.HasPrefix(sc.id, "tab:goto") {
			continue
		}
		if !tt.HasText(sc.keys) {
			t.Errorf("the shortcuts page does not list %s (%s)", sc.keys, sc.id)
		}
	}
	if !tt.HasText("Ctrl+Alt+1 … Ctrl+Alt+9") {
		t.Errorf("the shortcuts page does not list the tab numbers: %v", tt.Texts())
	}
	// The keys the terminal itself needs are advertised as kept.
	if !tt.HasText("Esc") || !tt.HasText("F5") {
		t.Errorf("the shortcuts page does not say what is left to the terminal: %v", tt.Texts())
	}

	// The page speaks English too.
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the shortcuts page leaked Chinese in English: %q", text)
		}
	}
}

// TestWithShortcut covers the tooltip suffix: a bound action gets its key, an
// unbound one stays plain.
func TestWithShortcut(t *testing.T) {
	if got := withShortcut("详情", "mode:mon"); got != "详情 (Ctrl+Shift+4)" {
		t.Fatalf("withShortcut = %q", got)
	}
	// The 脚本库 window took the reserved sixth slot (Ctrl+Shift+6), under its
	// title bar button (#37).
	if got := withShortcut("脚本库", "strip:ops"); got != "脚本库 (Ctrl+Shift+6)" {
		t.Fatalf("the ops key is not in the tooltip: %q", got)
	}
	if got := withShortcut("锁定", "strip:lock"); got != "锁定" {
		t.Fatalf("an unbound button got a hint: %q", got)
	}
}
