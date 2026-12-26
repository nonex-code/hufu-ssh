package gui

import (
	"testing"
)

// splitPane is a bare terminalTab for the split-tree tests: the model needs no
// session (issue #26).
func splitPane(id int, host string) *terminalTab {
	return &terminalTab{id: id, host: host, label: host, forwardPane: newForwardPane(), status: tabLive}
}

// TestSplitTreePure: the tree, on its own, before any widget is involved.
func TestSplitTreePure(t *testing.T) {
	p0, p1, p2 := splitPane(1, "h"), splitPane(2, "h"), splitPane(3, "h")
	g := newGroup(p0)
	if g.id != p0.id || g.active != p0 || len(g.panes()) != 1 || g.panes()[0] != p0 {
		t.Fatalf("new group = %+v panes=%v", g, g.panes())
	}
	if !g.split(p0, splitLR, p1) {
		t.Fatal("split p0 right failed")
	}
	if !g.split(p0, splitTB, p2) {
		t.Fatal("split p0 down failed")
	}
	// Display order: the first child's leaves, then the second's.
	got := g.panes()
	if len(got) != 3 || got[0] != p0 || got[1] != p2 || got[2] != p1 {
		t.Fatalf("panes = %p %p %p", got[0], got[1], got[2])
	}
	if !g.contains(p2) || g.contains(splitPane(9, "h")) {
		t.Fatal("contains is wrong")
	}
	// Neighbours along both axes, in both directions.
	if nb := g.neighbor(p0, splitLR, true); nb != p1 {
		t.Fatalf("right of p0 = %v, want p1", nb)
	}
	if nb := g.neighbor(p1, splitLR, false); nb != p0 {
		t.Fatalf("left of p1 = %v, want p0", nb)
	}
	if nb := g.neighbor(p0, splitTB, true); nb != p2 {
		t.Fatalf("below p0 = %v, want p2", nb)
	}
	if nb := g.neighbor(p2, splitTB, false); nb != p0 {
		t.Fatalf("above p2 = %v, want p0", nb)
	}
	if nb := g.neighbor(p0, splitLR, false); nb != nil {
		t.Fatalf("left of the leftmost = %v, want nil", nb)
	}
	if nb := g.neighbor(p1, splitTB, true); nb != nil {
		t.Fatalf("below p1 (no vertical split on its side) = %v, want nil", nb)
	}

	// Removing a leaf folds its parent onto the sibling, keeping the share the
	// parent had.
	if !g.remove(p2) {
		t.Fatal("remove p2 failed")
	}
	if got := g.panes(); len(got) != 2 || got[0] != p0 || got[1] != p1 {
		t.Fatalf("after removing p2, panes = %v", got)
	}
	if g.root.leaf != nil || g.root.dir != splitLR || g.root.share != 50 {
		t.Fatalf("root after collapse = %+v", g.root)
	}
	if g.remove(p1) != true {
		t.Fatal("remove p1 failed")
	}
	if got := g.panes(); len(got) != 1 || got[0] != p0 {
		t.Fatalf("after removing p1, panes = %v", got)
	}
	if g.remove(p0) {
		t.Fatal("the only pane cannot be removed")
	}
	if g.remove(splitPane(9, "h")) {
		t.Fatal("a pane that is not in the group cannot be removed")
	}
	if g.split(splitPane(9, "h"), splitLR, splitPane(10, "h")) {
		t.Fatal("cannot split a pane that is not in the group")
	}
}

// TestTabGroupMigrationKeepsSinglePaneBehaviour: a tab built the old way (only
// a.tabs set, no a.groups) still behaves like a single-pane tab, and groupAt
// writes the group it makes back so a split sticks (issue #26, review S1).
func TestTabGroupMigrationKeepsSinglePaneBehaviour(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := splitPane(1, "prod")
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	if a.activeTerminal() != tb {
		t.Fatal("activeTerminal does not return the tab")
	}
	g := a.groupAt(0)
	if g == nil || len(g.panes()) != 1 || g.panes()[0] != tb || g.active != tb {
		t.Fatalf("groupAt = %+v", g)
	}
	if len(a.groups) != 1 || a.groups[0] != g {
		t.Fatalf("groupAt did not write the group back: %v", a.groups)
	}
	if a.groupAt(0) != g {
		t.Fatal("groupAt made a second group for the same tab")
	}
	// A split of that tab stays: it is the stored group that changed.
	p := splitPane(2, "prod")
	if !g.split(tb, splitLR, p) {
		t.Fatal("split failed")
	}
	if got := a.groupAt(0).panes(); len(got) != 2 {
		t.Fatalf("the split did not stick: %v", got)
	}
	// A stale slot (it no longer holds tabs[i]) is rebuilt from a.tabs[i].
	a.groups[0] = newGroup(splitPane(9, "other"))
	if got := a.groupAt(0); got.active != tb || !got.contains(tb) {
		t.Fatalf("stale group not rebuilt: %+v", got)
	}
	// closeTab cleans every pane and keeps the slices aligned.
	a.closeTab(0)
	if len(a.tabs) != 0 || len(a.groups) != 0 {
		t.Fatalf("after closeTab: tabs=%d groups=%d", len(a.tabs), len(a.groups))
	}
	if !tb.closed {
		t.Fatal("closing the tab did not close the pane")
	}
}

// TestGroupsStayParallel (review M1): the invariant tabs[i] == groups[i].active
// survives append, close, permute and setActive, and the group keeps its
// identity through all of them.
func TestGroupsStayParallel(t *testing.T) {
	a := readyApp(demoHosts...)
	check := func(what string) {
		t.Helper()
		if len(a.groups) != len(a.tabs) {
			t.Fatalf("%s: len(tabs)=%d len(groups)=%d", what, len(a.tabs), len(a.groups))
		}
		for i := range a.tabs {
			g := a.groups[i]
			if g == nil {
				t.Fatalf("%s: groups[%d] is nil", what, i)
			}
			if g.active != a.tabs[i] || !g.contains(a.tabs[i]) {
				t.Fatalf("%s: groups[%d].active (%v) != tabs[%d] (%v)", what, i, g.active, i, a.tabs[i])
			}
		}
	}

	// ① append
	t1, t2 := splitPane(1, "prod"), splitPane(2, "staging")
	a.addTabGroup(t1)
	a.addTabGroup(t2)
	a.activeTab = 0
	check("append")
	if len(a.tabs) != 2 || a.tabs[0] != t1 || a.tabs[1] != t2 {
		t.Fatalf("append: tabs = %v %v", a.tabs[0], a.tabs[1])
	}

	// ④ setActive: split tab 0 and make the new pane active.
	g := a.groupAt(0)
	p3 := splitPane(3, "prod")
	if !g.split(t1, splitLR, p3) {
		t.Fatal("split failed")
	}
	if !a.setActivePane(g, p3) {
		t.Fatal("setActivePane reported no change")
	}
	check("setActive")
	if a.activeTerminal() != p3 {
		t.Fatalf("activeTerminal = %v, want the new pane", a.activeTerminal())
	}
	if a.setActivePane(g, p3) {
		t.Fatal("setActivePane to the same pane reported a change")
	}
	// The group keeps its own id although the active pane changed.
	if g.id != t1.id || a.groupIndex(g.id) != 0 {
		t.Fatalf("group id lost: g.id=%d groupIndex=%d", g.id, a.groupIndex(g.id))
	}
	// tabIndex finds the tab by the group id or by any pane id.
	for _, id := range []int{g.id, t1.id, p3.id} {
		if got := a.tabIndex(id); got != 0 {
			t.Fatalf("tabIndex(%d) = %d, want 0", id, got)
		}
	}

	// ③ permute: dragging tab 0 after tab 1 moves the pair and keeps the
	// active tab on the same group and its active pane unchanged.
	a.moveTab(g.id, t2.id, true)
	check("moveTab")
	if len(a.tabs) != 2 || a.tabs[0] != t2 || a.tabs[1] != p3 || a.groups[0].id != t2.id || a.groups[1] != g {
		t.Fatalf("after moveTab: tab0=%v tab1=%v", a.tabs[0].host, a.tabs[1].host)
	}
	if a.activeTab != 1 || a.activeTerminal() != p3 {
		t.Fatalf("activeTab=%d active=%v, want tab 1 with the same active pane", a.activeTab, a.activeTerminal())
	}
	// moveTabToEnd puts a tab after the last one, still in step (the active
	// tab is not the one moving, so it follows its group to index 0).
	a.moveTabToEnd(t2.id)
	check("moveTabToEnd")
	if len(a.tabs) != 2 || a.groups[0] != g || a.groups[1].id != t2.id || a.activeTab != 0 || a.activeTerminal() != p3 {
		t.Fatalf("after moveTabToEnd: activeTab=%d active=%v", a.activeTab, a.activeTerminal())
	}

	// ② closeTabByID of a NON-active pane's id closes its whole tab.
	if !a.setActivePane(g, t1) {
		t.Fatal("setActivePane back failed")
	}
	check("setActive back")
	a.closeTabByID(p3.id)
	check("closeTabByID")
	if len(a.tabs) != 1 || a.tabs[0] != t2 {
		t.Fatalf("closeTabByID(p3): tabs = %d", len(a.tabs))
	}
	if !t1.closed || !p3.closed {
		t.Fatalf("closing the tab did not close both panes: t1=%v p3=%v", t1.closed, p3.closed)
	}

	// ② close: the last tab goes and the slices stay empty and equal.
	a.closeTab(0)
	check("close")
	if len(a.tabs) != 0 || !t2.closed {
		t.Fatalf("after closeTab: tabs=%d t2.closed=%v", len(a.tabs), t2.closed)
	}
}
