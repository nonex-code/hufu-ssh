package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ai"
)

// The AI Copilot is the eighth page of the main window's tab strip, and the one
// page with a second form: the sidebar beside the sessions. The menu row's
// button and Ctrl+Shift+A open the page tab (single meaning for one entry); the
// sidebar is switched from the page's own header (停靠为侧栏 / 取消侧栏). The
// panel's state (a.aiPanel) is the same in both forms, so nothing is duplicated.

// TestCopilotOpensAsAPageTab: the menu button puts AI Copilot on the strip as a
// page tab whose body is the panel, filling the content area; a second click is
// the singleton every page is, and it never touches the sidebar.
func TestCopilotOpensAsAPageTab(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	// 新建标签 → 页面 → AI Copilot: the menu row is the title bar now.
	if err := tt.Click("新建标签"); err != nil {
		t.Fatalf("click 新建标签: %v", err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("AI Copilot")); err != nil {
		t.Fatalf("choose 页面 → AI Copilot: %v", err)
	}
	tt.Frame()
	if a.activePage != pageCopilot || !a.pageOpen(pageCopilot) {
		t.Fatalf("AI Copilot did not open as the page in front: active=%q pages=%v", a.activePage, a.pages)
	}
	if a.aiPanel.open {
		t.Fatal("opening the page also docked the sidebar; the page's switch owns that")
	}
	if _, ok := tt.Find("切换到 AI Copilot"); !ok {
		t.Fatalf("the strip has no AI Copilot page tab: %v", tt.Texts())
	}
	// The page's body is the panel itself: its tabs, its input row.
	for _, want := range []string{"对话", "历史", "命令", "上下文", "发送"} {
		if !tt.HasText(want) {
			t.Errorf("the AI Copilot page is missing %q: %v", want, tt.Texts())
		}
	}
	// It fills the content area: the input row sits at the bottom of the
	// window, not at a sidebar's height.
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatalf("the input row is missing from the page: %v", tt.Texts())
	}
	if send.Y+controlH > 701 {
		t.Fatalf("the input row is at y=%.0f, off the 700-DIP window", send.Y+controlH)
	}
	if send.X < 0 {
		t.Fatalf("the input row is at x=%.0f", send.X)
	}

	// Singleton: opening it again adds no second tab.
	a.openCopilot()
	a.openCopilot()
	if len(a.pages) != 1 {
		t.Fatalf("opening AI Copilot twice made %v", a.pages)
	}
}

// TestCopilotPageDockSwitch: the page's header switches the sidebar — 停靠为侧栏
// docks the panel beside the sessions (and goes back to the session side, so
// the dock is what you see), 取消侧栏 undocks it and leaves the page where it
// is. The sidebar's own ✕ still folds the sidebar, and the sidebar's tab button
// opens the page tab instead of a second window.
func TestCopilotPageDockSwitch(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	a.openCopilot()
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()

	if _, ok := tt.Find("停靠为侧栏"); !ok {
		t.Fatalf("the page has no 停靠为侧栏 switch: %v", tt.Texts())
	}
	if _, ok := tt.Find("折叠面板"); ok {
		t.Fatal("the page shows the sidebar's fold button; a page tab is closed by its ✕")
	}
	if _, ok := tt.Find("作为标签页打开"); ok {
		t.Fatal("the page offers to open itself as a tab")
	}
	if err := tt.Click("停靠为侧栏"); err != nil {
		t.Fatalf("click 停靠为侧栏: %v", err)
	}
	tt.Frame()
	if !a.aiPanel.open {
		t.Fatal("停靠为侧栏 did not dock the sidebar")
	}
	if a.activePage != "" {
		t.Fatalf("停靠为侧栏 left the page in front, so the dock is not what shows: active=%q", a.activePage)
	}
	if !a.pageOpen(pageCopilot) {
		t.Fatalf("停靠为侧栏 closed the page tab: %v", a.pages)
	}
	if !tt.HasText("对话") || !tt.HasText("发送") {
		t.Fatalf("the docked sidebar is not drawn beside the session: %v", tt.Texts())
	}

	// The sidebar's tab button opens the page tab — one way to a separate
	// window (the tab's tear-off), not a second window of its own.
	if _, ok := tt.Find("折叠面板"); !ok {
		t.Fatalf("the sidebar has no fold button: %v", tt.Texts())
	}
	if err := tt.Click("作为标签页打开"); err != nil {
		t.Fatalf("click 作为标签页打开: %v", err)
	}
	tt.Frame()
	if a.activePage != pageCopilot || len(a.pages) != 1 {
		t.Fatalf("the sidebar's tab button did not bring the page forward: active=%q pages=%v", a.activePage, a.pages)
	}
	if !a.aiPanel.open {
		t.Fatal("opening the page from the sidebar undocked the sidebar")
	}
	// Back on the page, the switch now reads 取消侧栏.
	if _, ok := tt.Find("取消侧栏"); !ok {
		t.Fatalf("the page has no 取消侧栏 switch while the sidebar is docked: %v", tt.Texts())
	}
	if err := tt.Click("取消侧栏"); err != nil {
		t.Fatalf("click 取消侧栏: %v", err)
	}
	tt.Frame()
	if a.aiPanel.open {
		t.Fatal("取消侧栏 did not undock the sidebar")
	}
	if a.activePage != pageCopilot {
		t.Fatalf("取消侧栏 left the page: active=%q", a.activePage)
	}

	// The sidebar's own ✕ folds the sidebar, and it is the sidebar's alone.
	a.aiPanel.open = true
	a.activePage = ""
	tt.Frame()
	if err := tt.Click("折叠面板"); err != nil {
		t.Fatalf("click 折叠面板: %v", err)
	}
	tt.Frame()
	if a.aiPanel.open {
		t.Fatal("折叠面板 did not fold the sidebar")
	}
	if !a.pageOpen(pageCopilot) {
		t.Fatalf("folding the sidebar closed the page tab: %v", a.pages)
	}
}

// TestCopilotPageTearsOut: the AI Copilot is a page tab like the other seven,
// so it drags out into a window of its own, and that window draws the panel.
func TestCopilotPageTearsOut(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	a.openCopilot()
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tab, ok := tt.Find("切换到 AI Copilot")
	if !ok {
		t.Fatalf("the AI Copilot page tab is not on the strip: %v", tt.Texts())
	}
	dragOut(tt, tab.X+tab.W/2, tab.Y+tab.H/2, 1040, tab.Y+tab.H/2)

	if len(spy.opts) != 1 {
		t.Fatalf("dragging the AI Copilot tab past the edge made %d windows, want 1", len(spy.opts))
	}
	if spy.opts[0].Title != "hufu-ssh — AI Copilot" {
		t.Errorf("the torn-out window is called %q, want %q", spy.opts[0].Title, "hufu-ssh — AI Copilot")
	}
	if len(a.pages) != 0 || a.activePage != "" {
		t.Fatalf("the torn-out page stayed on the strip: pages=%v active=%q", a.pages, a.activePage)
	}
	if len(a.detached) != 1 || a.detached[0].page != pageCopilot {
		t.Fatalf("a.detached is %+v, want the AI Copilot page", a.detached)
	}
	if a.aiPanel.open {
		t.Fatal("tearing the page out docked the sidebar")
	}

	d := a.detached[0]
	dt := ui.NewTester(func(c *ui.Context) { a.detachedWindowView(c, d) }, 800, 600)
	dt.Frame()
	for _, want := range []string{"AI Copilot", "对话", "发送", "关闭窗口"} {
		if !dt.HasText(want) {
			t.Errorf("the torn-out AI Copilot window is missing %q: %v", want, dt.Texts())
		}
	}
	// In a window of its own the panel still fills the room, and the dock
	// switch is still there.
	if send, ok := dt.Find("发送"); !ok || send.Y+controlH > 601 {
		t.Fatalf("the torn-out panel's input row is off the window: ok=%v rect=%+v", ok, send)
	}
	if _, ok := dt.Find("停靠为侧栏"); !ok {
		t.Errorf("the torn-out AI Copilot window has no dock switch: %v", dt.Texts())
	}
}

// TestCopilotPageWithoutEngine: with no AI engine behind it the page is not
// blank — it says AI is off and offers the way to the AI settings, rather than
// drawing a panel that cannot send anything.
func TestCopilotPageWithoutEngine(t *testing.T) {
	a := readyApp(demoHosts...)
	if a.aiEng != nil {
		t.Fatal("the test app has an AI engine")
	}
	a.openCopilot()
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("AI 未启用：在设置里配置 API Key 并开启 Copilot") {
		t.Fatalf("the AI Copilot page with no engine is missing the hint: %v", tt.Texts())
	}
	if _, ok := tt.Find("发送"); ok {
		t.Fatalf("the panel is drawn with no engine behind it: %v", tt.Texts())
	}
	if _, ok := tt.Find("切换到 AI Copilot"); !ok {
		t.Fatalf("the page tab is missing: %v", tt.Texts())
	}
	if err := tt.Click("打开 AI 设置"); err != nil {
		t.Fatalf("click 打开 AI 设置: %v", err)
	}
	tt.Frame()
	if a.activePage != pageSettings || a.settingsTab != "ai" {
		t.Fatalf("打开 AI 设置 did not open the AI page of the settings: active=%q tab=%q", a.activePage, a.settingsTab)
	}

	// An engine that failed to start says why instead.
	b := readyApp(demoHosts...)
	b.aiErr = "upstream 502"
	b.openCopilot()
	bt := ui.NewTester(b.view, 1000, 700)
	bt.Frame()
	if !bt.HasText("upstream 502") {
		t.Fatalf("the page with a failed AI init is missing the error: %v", bt.Texts())
	}
}

// TestCopilotPageEscAndClose: the AI Copilot page obeys the page-tab rules like
// the other seven: Esc steps back to the session side and leaves the tab open.
func TestCopilotPageEscAndClose(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	a.openCopilot()
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Esc did not step out of the AI Copilot page: active=%q", a.activePage)
	}
	if !a.pageOpen(pageCopilot) {
		t.Fatalf("Esc closed the AI Copilot page tab: %v", a.pages)
	}
	// A torn-out page keeps its panel state when the window closes: the page
	// has no cleanup of its own (pageClosed does nothing for it), and the
	// conversation is on the App.
	a.newWindowFn = (&windowSpy{}).newWindow
	a.aiPanel.messages = []aiPanelMsg{{role: "user", text: "keep me", done: true}}
	a.tearOffPage(pageCopilot, ui.Point{X: 1200, Y: 100})
	a.closeDetachedWindow(a.detached[0])
	if len(a.aiPanel.messages) != 1 || a.aiPanel.messages[0].text != "keep me" {
		t.Fatalf("closing the torn-out AI Copilot window dropped the conversation: %+v", a.aiPanel.messages)
	}
	// And with the tab closed too (the last place showing the page), the
	// conversation is still the App's — re-opening shows it again.
	a.closePage(pageCopilot)
	if len(a.aiPanel.messages) != 1 {
		t.Fatalf("closing the AI Copilot page tab dropped the conversation: %+v", a.aiPanel.messages)
	}
	a.openCopilot()
	tt.Frame()
	if !tt.HasText("keep me") {
		t.Fatalf("the re-opened AI Copilot page lost the conversation: %v", tt.Texts())
	}
}

// TestCopilotPageEnglish: the page's own controls are translated too — the dock
// switch and the no-engine hint (the panel's other text is as it was).
func TestCopilotPageEnglish(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })

	a := readyApp(demoHosts...)
	a.openCopilot()
	b := readyApp(demoHosts...)
	b.aiEng = &ai.Engine{}
	b.openCopilot()
	// readyApp sets the language back to zh: switch after making the apps.
	setLanguage("en")

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("Open AI settings") || tt.HasText("打开 AI 设置") {
		t.Fatalf("the English empty state was not translated: %v", tt.Texts())
	}
	if !tt.HasText("AI is off") {
		t.Fatalf("the English no-engine hint is missing: %v", tt.Texts())
	}

	bt := ui.NewTester(b.view, 1000, 700)
	bt.Frame()
	if !bt.HasText("Dock as sidebar") || bt.HasText("停靠为侧栏") {
		t.Fatalf("the English dock switch was not translated: %v", bt.Texts())
	}
	// Whatever the panel's language, the page tab carries the page's name.
	if _, ok := bt.Find("Switch to AI Copilot"); !ok {
		t.Fatalf("the English page tab is missing: %v", bt.Texts())
	}
}

// TestCopilotPanelStillRendersInTheSidebar: the sidebar form is unchanged by
// the page — same header, same input row, and the session is still beside it.
func TestCopilotPanelStillRendersInTheSidebar(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	a.aiPanel.open = true
	for i := 0; i < 3; i++ {
		a.aiPanel.messages = append(a.aiPanel.messages, aiPanelMsg{role: "user", text: strings.Repeat("问 ", 20), done: true})
	}
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	for _, want := range []string{"对话", "发送", "连接"} {
		if !tt.HasText(want) {
			t.Errorf("the sidebar is missing %q: %v", want, tt.Texts())
		}
	}
	if len(a.pages) != 0 {
		t.Fatalf("the sidebar opened a page tab: %v", a.pages)
	}
}
