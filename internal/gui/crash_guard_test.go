package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Panic guards around the tab / split / shortcut paths (crash.go is the record;
// these are the states that used to be able to take a frame — or the process —
// down).

// TestEveryShortcutIsSafeWithNoTabs: with no session open (and with a split, a
// page in front, and a stale active index), every window shortcut handler runs
// and returns without panicking.
func TestEveryShortcutIsSafeWithNoTabs(t *testing.T) {
	states := []struct {
		name  string
		build func(a *App)
	}{
		{"empty", func(a *App) {}},
		{"stale activeTab", func(a *App) { a.activeTab = 7 }},
		{"negative activeTab", func(a *App) { a.activeTab = -3 }},
		{"page in front", func(a *App) { a.activePage = pageSettings }},
		{"stale page in front", func(a *App) { a.activePage = "gone-page" }},
		{"split on the new-tab page", func(a *App) { a.splitArea(splitLR) }},
		{"split with a stale tab reference", func(a *App) {
			a.split = &tabSplit{dir: splitLR, share: 50, other: tabPaneRef{tab: &terminalTab{id: 99, host: "ghost"}}, active: 1}
		}},
		{"one tab, split", func(a *App) {
			a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
			a.activeTab = 0
			a.splitArea(splitTB)
		}},
	}
	for _, st := range states {
		t.Run(st.name, func(t *testing.T) {
			a := readyApp(demoHosts...)
			st.build(a)
			for _, sc := range guiShortcutList {
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Errorf("shortcut %s (%s) panicked: %v", sc.id, sc.keys, r)
						}
					}()
					sc.run(a)
				}()
			}
			// And the frame after all that draws without panicking.
			tt := ui.NewTester(func(c *ui.Context) {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("the frame after the shortcuts panicked: %v", r)
					}
				}()
				a.view(c)
			}, 1000, 700)
			tt.Frame()
		})
	}
}

// TestSplitDropsAStalePaneReference: a pane whose tab left a.tabs (closed, torn
// out, replaced) or whose page is no longer open falls back to the new-tab page
// instead of drawing a dead tab.
func TestSplitDropsAStalePaneReference(t *testing.T) {
	// A session tab that is no longer on the strip.
	a := readyApp(demoHosts...)
	ghost := &terminalTab{id: 77, host: "ghost", forwardPane: newForwardPane()}
	a.split = &tabSplit{dir: splitLR, share: 50, other: tabPaneRef{tab: ghost}, active: 1}
	tt := ui.NewTester(a.view, 1200, 760)
	tt.Frame()
	if a.split.other.tab != nil {
		t.Fatalf("the stale tab reference survived the frame: %+v", a.split.other)
	}
	if !tt.HasText("输入 user@host 后按 Enter") {
		t.Fatalf("the pane did not fall back to the new-tab page: %v", tt.Texts())
	}

	// A page that is not open.
	b := readyApp(demoHosts...)
	b.split = &tabSplit{dir: splitTB, share: 50, other: tabPaneRef{page: pageSettings}, active: 1}
	bt := ui.NewTester(b.view, 1200, 760)
	bt.Frame()
	if b.split.other.page != "" {
		t.Fatalf("the stale page reference survived the frame: %+v", b.split.other)
	}

	// A stale active index is clamped (or falls back to the start page).
	c := readyApp(demoHosts...)
	c.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	c.activeTab = 5
	ct := ui.NewTester(c.view, 1000, 700)
	ct.Frame()
	if c.activeTab != 0 {
		t.Fatalf("activeTab = %d after the clamp, want 0", c.activeTab)
	}
	if c.activeTerminal() != c.tabs[0] {
		t.Fatal("activeTerminal did not follow the clamped index")
	}
}

// TestActiveTerminalNeverIndexesPastTheSlice: activeTerminal reads the slice
// header once, so even a concurrent close cannot make it index out of range.
func TestActiveTerminalNeverIndexesPastTheSlice(t *testing.T) {
	a := readyApp(demoHosts...)
	for _, tc := range []struct {
		tabs []*terminalTab
		at   int
		want bool
	}{
		{nil, 0, false},
		{[]*terminalTab{{id: 1}}, -1, false},
		{[]*terminalTab{{id: 1}}, 1, false},
		{[]*terminalTab{{id: 1}}, 0, true},
	} {
		a.tabs, a.activeTab = tc.tabs, tc.at
		if got := a.activeTerminal() != nil; got != tc.want {
			t.Errorf("activeTerminal with %d tabs at %d = %v, want %v", len(tc.tabs), tc.at, got, tc.want)
		}
	}
}
