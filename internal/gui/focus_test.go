package gui

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// waitWritten waits for the terminal widget's input queue to hand what was
// typed to the shell. mygo writes that queue on its own goroutine
// (plugins/terminal/terminal.go:1441-1464, inputQueue.run), so a Frame alone
// does not mean the bytes reached the Conn: reading the fake shell right after
// Type races with it and red a few times in a hundred runs (review #418).
func waitWritten(t *testing.T, sh interface{ writtenString() string }, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sh.writtenString() == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the shell got %q, want %q", sh.writtenString(), want)
}

// quietShell is a fakeShell whose Read blocks, so the terminal widget's reader
// does not see EOF and close the terminal while the test drives its view.
type quietShell struct {
	fakeShell
	block chan struct{}
	once  sync.Once
}

func (s *quietShell) Read(p []byte) (int, error) {
	if s.block != nil {
		<-s.block
	}
	return s.fakeShell.Read(p)
}

func (s *quietShell) closeBlock() { s.once.Do(func() { close(s.block) }) }

// focusTab wires one live tab (or a tab still connecting when live is false)
// whose terminal is the real widget over a quiet fake shell: what the test
// types reaches the shell only if the keyboard focus is on the terminal.
func focusTab(t *testing.T, a *App, id int, host string, live bool) (*terminalTab, *quietShell, *terminal.Terminal) {
	t.Helper()
	sh := &quietShell{block: make(chan struct{})}
	tb := &terminalTab{id: id, host: host, label: host, status: tabConnecting, forwardPane: newForwardPane()}
	if !live {
		t.Cleanup(sh.closeBlock)
		return tb, sh, nil
	}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	term, err := terminal.New(terminal.Options{Conn: opts.Conn})
	if err != nil {
		sh.closeBlock()
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() {
		sh.closeBlock()
		term.Close()
	})
	tb.term = asTermWidget(term)
	tb.status = tabLive
	if tb.cmdHost != nil {
		tb.cmdHost.w = term
	}
	return tb, sh, term
}

// TestTypingKeepsTheTerminalFocusedThroughTheCompleter is issue #20's first
// symptom: while typing, the candidate strip comes up and goes away again. The
// terminal used to move into and out of a column as it changed, which gave the
// terminal a new element on every change and took the keyboard focus with the
// old one — keys typed from then on reached nobody.
func TestTypingKeepsTheTerminalFocusedThroughTheCompleter(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	seedRecord(t, a, "prod", "kubectl get pods")
	tb, sh, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatalf("a new terminal did not get the focus: %v", tt.Texts())
	}

	// Typing: the shell gets it.
	tt.Type("kub")
	tt.Frame()
	waitWritten(t, sh, "kub")

	// Candidates come up: the strip is drawn under the terminal.
	tb.completer.Refresh()
	tt.Frame()
	if len(tb.completer.Suggest()) == 0 {
		t.Fatal("no candidates to show")
	}
	if !tt.HasText("Ctrl+1…8 或点击接受 · Tab 归 shell") {
		t.Fatalf("the candidate panel is missing: %v", tt.Texts())
	}
	if !tt.Focused("Terminal") {
		t.Fatal("showing the candidate panel took the keyboard away from the terminal")
	}
	tt.Type("e")
	tt.Frame()
	waitWritten(t, sh, "kube")

	// Candidates go away again (what was typed matches nothing): the terminal
	// still has the keyboard, and stays on the same element.
	tt.Type("zz")
	tb.completer.Refresh()
	tt.Frame()
	if got := len(tb.completer.Suggest()); got != 0 {
		t.Fatalf("the strip still has %d candidates", got)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("closing the candidate strip took the keyboard away from the terminal")
	}
	tt.Type("q")
	tt.Frame()
	waitWritten(t, sh, "kubezzq")
}

// TestConnectionHandsTheKeyboardToTheTerminal is issue #20's second symptom: a
// tab that has just connected must already have the keyboard, without a click.
// The terminal takes the place the "正在连接 …" column had, so its element is
// born fresh and AutoFocus gives it the focus.
func TestConnectionHandsTheKeyboardToTheTerminal(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}

	// A tab while the session is still being dialled.
	sh := &quietShell{block: make(chan struct{})}
	tb := &terminalTab{id: 1, host: "prod", label: "prod", status: tabConnecting, forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.HasText("正在连接") {
		t.Fatalf("a dialling tab does not say so: %v", tt.Texts())
	}
	if tt.Focused("Terminal") {
		t.Fatal("there is no terminal yet, and the focused check claims one")
	}

	// The session answers: wireCommands + attachTerminal, as openTerminalWith
	// does on the main thread.
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	if !a.attachTerminal(tb, opts) {
		t.Fatal("attachTerminal failed")
	}
	t.Cleanup(func() {
		sh.closeBlock()
		if tb.term != nil {
			_ = tb.term.Close()
		}
	})
	tt.Frame()
	if tt.HasText("正在连接") {
		t.Fatalf("the connecting line is still on screen: %v", tt.Texts())
	}
	if !tt.Focused("Terminal") {
		t.Fatal("the freshly connected terminal did not get the keyboard")
	}
	tt.Type("x")
	tt.Frame()
	waitWritten(t, sh, "x")
}

// TestTabSwitchKeepsTheKeyboardOnTheTerminal: switching tabs (click or
// Ctrl+Tab) leaves the keyboard on the terminal of the tab that comes forward,
// and what is typed then goes to that tab's shell and no other.
func TestTabSwitchKeepsTheKeyboardOnTheTerminal(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	tb1, sh1, _ := focusTab(t, a, 1, "prod", true)
	tb2, sh2, _ := focusTab(t, a, 2, "staging", true)
	a.tabs = []*terminalTab{tb1, tb2}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	tt.Type("a")
	tt.Frame()
	waitWritten(t, sh1, "a")

	// Click the other tab.
	rect, ok := tt.Find("切换到 staging")
	if !ok {
		t.Fatalf("the second tab is not on the strip: %v", tt.Texts())
	}
	tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if a.activeTab != 1 {
		t.Fatalf("activeTab = %d, want 1", a.activeTab)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("switching tab left the keyboard nowhere")
	}
	tt.Type("b")
	tt.Frame()
	waitWritten(t, sh2, "b")
	// Tab 1's shell had nothing typed to it since its write was confirmed
	// above, so its bytes are settled and must be unchanged.
	if got := sh1.writtenString(); got != "a" {
		t.Fatalf("tab 1's shell got %q after the switch, want %q", got, "a")
	}

	// Ctrl+Shift+Tab cycles back to the first tab, keyboard included.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Frame()
	if a.activeTab != 0 {
		t.Fatalf("activeTab = %d after Ctrl+Shift+Tab, want 0", a.activeTab)
	}
	if !tt.Focused("Terminal") {
		t.Fatal("Ctrl+Shift+Tab left the keyboard nowhere")
	}
	tt.Type("c")
	tt.Frame()
	waitWritten(t, sh1, "ac")
}

// TestToolbarClickLeavesTheKeyboardForTheTerminal: a mode button is an action,
// not a place to stay. Clicking a pane's button and coming back to the
// terminal (Esc, the 终端 button) leaves the keyboard on the terminal rather
// than on the button that was clicked.
func TestToolbarClickLeavesTheKeyboardForTheTerminal(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	tb, sh, _ := focusTab(t, a, 1, "prod", true)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("the terminal did not start focused")
	}

	if err := tt.Click("文件"); err != nil {
		t.Fatalf("click the files button: %v", err)
	}
	tt.Frame()
	if tb.mode() != modeFiles {
		t.Fatalf("mode = %v, want the files pane", tb.mode())
	}
	// Esc comes back to the terminal (the window shortcut), and the keyboard
	// is the terminal's again.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tb.mode() != modeTerminal {
		t.Fatalf("mode = %v after Esc, want the terminal", tb.mode())
	}
	if !tt.Focused("Terminal") {
		t.Fatal("coming back to the terminal left the keyboard on the toolbar")
	}
	tt.Type("z")
	tt.Frame()
	waitWritten(t, sh, "z")
}
