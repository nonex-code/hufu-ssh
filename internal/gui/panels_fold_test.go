package gui

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ai"
)

// One fold language (audit P2-2): every disclosure in the window speaks what
// the tables speak — the 22-DIP ▸/▾ marker from panelsChevron (fold rows and
// fold controls) over the panelsExpand block (its own ground, the 2-DIP accent
// bar, the 14-DIP indent). No themed ui.Collapsible is left, and no chevron
// *icon* stands for a fold.

// TestNoOtherFoldIdiomLeftInSource: the gui package's sources use one fold
// vocabulary. ui.Collapsible is gone; the only chevron icons left are the two
// 7px menu affordances (a button that opens a popover), which are not folds.
func TestNoOtherFoldIdiomLeftInSource(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package directory: %v", err)
	}
	// icon("chevron-…") allowed outside icons.go: the 7px popover affordance on
	// a menu button. Anything else must use panelsChevron / the panelsFold row.
	allowed := map[string]string{
		"terminal.go":     "the 7px popover affordance on a menu button",
		"views.go":        "the 7px popover affordance on the all-themes menu button",
		"serverpicker.go": "the 7px popover affordance on the server picker menu button",
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "icons.go" {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		if strings.Contains(src, "ui.Collapsible") {
			t.Errorf("%s still draws a themed ui.Collapsible: use panelsFold (▸/▾ + panelsExpand)", name)
		}
		if strings.Contains(src, `icon("chevron-`) && allowed[name] == "" {
			t.Errorf("%s draws a chevron icon as a fold marker: use panelsChevron", name)
		}
	}
}

// TestPanelsFoldDrawsTheTablesMarker: panelsFold is a panelsRow with a label —
// ▸ while closed, ▾ (accent) while open — and the open block is a panelsExpand
// (its fields sit 2 + 14 DIP in from the form's edge, not flush with it).
func TestPanelsFoldDrawsTheTablesMarker(t *testing.T) {
	a := readyApp(demoHosts...)
	a.openEditor("")
	tt := ui.NewTester(a.editorView, 560, 660)
	tt.Frame()
	if n := countRowLabels(tt, "▸"); n != 3 {
		t.Fatalf("the three optional sections must show ▸ while closed, got %d: %v", n, tt.Texts())
	}
	if n := countRowLabels(tt, "▾"); n != 0 {
		t.Fatalf("nothing is open yet, got %d ▾: %v", n, tt.Texts())
	}
	if err := tt.Click("高级"); err != nil {
		t.Fatalf("click 高级: %v", err)
	}
	tt.Frame()
	if n := countRowLabels(tt, "▾"); n != 1 {
		t.Fatalf("the open section must show one ▾, got %d: %v", n, tt.Texts())
	}
	if n := countRowLabels(tt, "▸"); n != 2 {
		t.Fatalf("the two closed sections must still show ▸, got %d: %v", n, tt.Texts())
	}
	// The block under it is a panelsExpand: the accent bar (2 DIP) and the
	// indent (14 DIP) stand between the form's edge and its fields.
	notes, ok := tt.Find("备注")
	label, lok := tt.Find("名称")
	if !ok || !lok {
		t.Fatalf("fields missing: 备注=%v 名称=%v", ok, lok)
	}
	if d := notes.X - label.X; d < 10 || d > 20 {
		t.Errorf("the open block's fields start %.0f DIP right of the form's own (want the 2+14 indent)", d)
	}
	// A second click folds it again.
	if err := tt.Click("高级"); err != nil {
		t.Fatalf("click 高级 again: %v", err)
	}
	tt.Frame()
	if n := countRowLabels(tt, "▾"); n != 0 {
		t.Fatalf("the section did not fold back: %v", tt.Texts())
	}
}

// TestAIPanelFoldsUseTheSameMarker: the assistant's thought, tool and event
// groups are fold rows like the tables' — ▸ closed, ▾ open — not the themed
// collapsible's arrow.
func TestAIPanelFoldsUseTheSameMarker(t *testing.T) {
	a := readyApp(demoHosts...)
	// A session in front, so the main area is the terminal and not the home
	// page: its server rows carry fold markers of their own (panelsRow).
	a.tabs = []*terminalTab{{id: 1, host: "prod", status: tabLive, forwardPane: newForwardPane()}}
	a.activeTab = 0
	a.aiPanel.open = true
	a.aiEng = &ai.Engine{}
	a.aiPanel.messages = []aiPanelMsg{
		{role: "ai", done: true, parts: []aiPanelPart{
			{kind: "reasoning", text: "先确认主机。"},
			{kind: "tools", tools: []aiToolCard{{id: "c1", name: "ssh_exec", status: "done", result: "ok"}}},
			{kind: "events", events: []aiPanelEvent{{Kind: "notice", Text: "done"}}},
		}},
	}
	tt := ui.NewTester(a.view, 900, 800)
	tt.Frame()
	if n := countRowLabels(tt, "▸"); n != 3 {
		t.Fatalf("the three folded groups must show ▸, got %d: %v", n, tt.Texts())
	}
	if n := countRowLabels(tt, "▾"); n != 0 {
		t.Fatalf("nothing is open yet, got %d ▾: %v", n, tt.Texts())
	}
	if err := tt.Click("思考过程"); err != nil {
		t.Fatalf("open the thought: %v", err)
	}
	tt.Frame()
	if n := countRowLabels(tt, "▾"); n != 1 {
		t.Fatalf("the open thought must show ▾, got %d: %v", n, tt.Texts())
	}
	if !tt.HasText("先确认主机。") {
		t.Fatalf("the thought did not open: %v", tt.Texts())
	}
	// The tool card's own marker is the same glyph: still ▸ inside a group
	// that is closed, ▾ once the card itself is open.
	tt2 := ui.NewTester(a.view, 900, 800)
	tt2.Frame()
	if err := tt2.Click("工具调用 · 1"); err != nil {
		t.Fatalf("open the tool group: %v", err)
	}
	tt2.Frame()
	if !tt2.HasText("ssh_exec") {
		t.Fatalf("the tool group did not open: %v", tt2.Texts())
	}
	// The group is ▾ and the card inside it is ▸ until it is clicked.
	if err := tt2.Click("ssh_exec"); err != nil {
		t.Fatalf("open the tool card: %v", err)
	}
	tt2.Frame()
	if !tt2.HasText("ok") {
		t.Fatalf("the tool card did not open: %v", tt2.Texts())
	}
}

// TestConnectFailureErrorFold: the failed session's raw error is a fold row in
// the same language.
func TestConnectFailureErrorFold(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "demo", err: "dial tcp 10.0.0.9:22: connectex: connection refused", forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if n := countRowLabels(tt, "▸"); n == 0 {
		t.Fatalf("the raw-error fold must show ▸ while closed: %v", tt.Texts())
	}
	if tt.HasText("connection refused") {
		t.Fatalf("the raw error must start folded: %v", tt.Texts())
	}
	if err := tt.Click("原始错误"); err != nil {
		t.Fatalf("open the raw error: %v", err)
	}
	tt.Frame()
	if !tt.HasText("connection refused") {
		t.Fatalf("the raw error did not open: %v", tt.Texts())
	}
	if n := countRowLabels(tt, "▾"); n != 1 {
		t.Fatalf("the open raw-error fold must show ▾, got %d: %v", n, tt.Texts())
	}
}
