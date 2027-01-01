package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The container list's rows: the table lists entries only, and a click opens
// what belongs to the row under it (containers.go: containerRow and
// containerExpandPanel). These tests pin what every expandable table in this
// wave does: folded by default with no button, a click opens the actions inside
// the window, 日志 shows the log between the row and the row below, a second
// click folds it again, and opening one row folds the one before.

// ctExpandRow clicks a container row to open its panel.
func ctExpandRow(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(name); err != nil {
		t.Fatalf("click the %q row: %v", name, err)
	}
	tt.Frame()
}

// ctShows is HasText's strict sibling: is this exact text in the tree? Labels
// like 日志 and 操作 also appear inside other strings (活动日志, 操作 · redis), so
// "is it drawn" has to be an exact match.
func ctShows(tt *ui.Tester, s string) bool {
	_, ok := tt.Find(s)
	return ok
}

// containerRowLabels are the actions a container row opens: the four writes
// of containerRowActions, the way into the container's own card and the log.
var containerRowLabels = []string{"启动", "停止", "重启", "删除", "更多", "日志"}

// TestContainerRowIsFoldedByDefault: nothing is open until a row is clicked.
func TestContainerRowIsFoldedByDefault(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if got := tb.containerPane.expandFor(); got != "" {
		t.Errorf("a row is open on a fresh list: %q", got)
	}
	// The old 操作 column is gone: the table is a list of entries.
	if ctShows(tt, "操作") {
		t.Errorf("the table still has an 操作 column: %v", tt.Texts())
	}
	for _, label := range containerRowLabels {
		if ctShows(tt, label) {
			t.Errorf("%q is drawn on a folded row: %v", label, tt.Texts())
		}
	}
	// The log is not there either: it is opened by 日志, which is not drawn yet.
	if ctShows(tt, "日志 · redis") || ctShows(tt, "line one") {
		t.Errorf("the log is drawn with no row open: %v", tt.Texts())
	}
	// The chevron says the row can be opened, and no row is open.
	if !ctShows(tt, "▸") {
		t.Errorf("the folded rows show no ▸: %v", tt.Texts())
	}
	if ctShows(tt, "▾") {
		t.Errorf("a row shows ▾ while nothing is open: %v", tt.Texts())
	}
}

// TestContainerRowOpensItsActionsUnderIt: a click opens the row's own actions
// between it and the next row, inside the window even at the 780 minimum.
func TestContainerRowOpensItsActionsUnderIt(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"780x600", 780, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			a, tb := containersPage(t, containerTabList, "")
			tt := ui.NewTester(a.view, sz.w, sz.h)
			ctExpandRow(t, tt, "redis")

			if got := tb.containerPane.expandFor(); got == "" {
				t.Fatal("no row is open after a click")
			}
			row := mustBox(t, tt, "redis")
			next := mustBox(t, tt, "db")
			for _, label := range containerRowLabels {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("%q is missing from the open panel: %v", label, tt.Texts())
				}
				if r.H < 12 {
					t.Errorf("%q is squeezed to %.0fh", label, r.H)
				}
				if r.Y < row.Y+row.H-1 {
					t.Errorf("%q (y=%.0f) is not under the row (y=%.0f..%.0f)", label, r.Y, row.Y, row.Y+row.H)
				}
				if r.Y > next.Y {
					t.Errorf("%q (y=%.0f) is below the next row (y=%.0f)", label, r.Y, next.Y)
				}
			}
			// The open row is marked and the folded one is not.
			if !ctShows(tt, "▾") {
				t.Errorf("the open row shows no ▾: %v", tt.Texts())
			}
			if !ctShows(tt, "▸") {
				t.Errorf("the folded row lost its ▸: %v", tt.Texts())
			}
			checkPageInsideWindow(t, tt, sz.w, sz.h)
		})
	}
}

// TestContainerRowActionStillArmsTheConfirmation: the action buttons moved,
// their meaning did not — a click arms the page's 确认 strip and nothing runs.
func TestContainerRowActionStillArmsTheConfirmation(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "restart" || p.name != "redis" {
		t.Fatalf("pending write = %+v", p)
	}
	if !ctShows(tt, "确认执行：docker restart 'redis'") {
		t.Fatalf("the confirmation strip is missing: %v", tt.Texts())
	}
	// Nothing ran yet: the strip is the page's, and 确认 is what sends it.
	if !ctShows(tt, "确认") || !ctShows(tt, "取消") {
		t.Fatalf("the strip has no buttons: %v", tt.Texts())
	}
}

// TestContainerRowShowsItsLogInThePanel: the log is opened by 日志 inside the
// panel and drawn under the row, and 日志 again puts it away without folding
// the row.
func TestContainerRowShowsItsLogInThePanel(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if ctShows(tt, "line one") {
		t.Fatalf("the log is open before 日志 was pressed: %v", tt.Texts())
	}
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if tb.containerPane.logsName != "redis" || !strings.Contains(tb.containerPane.logs, "line one") {
		t.Fatalf("logs = %q for %q", tb.containerPane.logs, tb.containerPane.logsName)
	}
	if tb.containerPane.logsBusy || tb.containerPane.busy {
		t.Fatal("a busy flag stayed on")
	}
	// The content sits between the row and the row below it.
	row := mustBox(t, tt, "redis")
	next := mustBox(t, tt, "db")
	for _, want := range []string{"日志 · redis", "line one"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("%q is not in the panel: %v", want, tt.Texts())
		}
		if r.Y < row.Y+row.H-1 {
			t.Errorf("%q (y=%.0f) is not under the row (y=%.0f..%.0f)", want, r.Y, row.Y, row.Y+row.H)
		}
		if r.Y > next.Y {
			t.Errorf("%q (y=%.0f) ran past the next row (y=%.0f)", want, r.Y, next.Y)
		}
	}
	checkPageInsideWindow(t, tt, 1200, 900)

	// Pressing 日志 again puts the log away; the row stays open.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志 again: %v", err)
	}
	tt.Frame()
	if ctShows(tt, "line one") || ctShows(tt, "日志 · redis") {
		t.Errorf("the log stayed open: %v", tt.Texts())
	}
	if tb.containerPane.logsName != "" || tb.containerPane.logs != "" {
		t.Errorf("the log state stayed: name=%q logs=%q", tb.containerPane.logsName, tb.containerPane.logs)
	}
	if !ctShows(tt, "启动") {
		t.Errorf("the second 日志 click folded the row: %v", tt.Texts())
	}
}

// TestContainerRowFoldsOnSecondClick: the same row's click closes it again.
func TestContainerRowFoldsOnSecondClick(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if !ctShows(tt, "启动") {
		t.Fatalf("the row did not open: %v", tt.Texts())
	}
	ctExpandRow(t, tt, "redis")
	if got := tb.containerPane.expandFor(); got != "" {
		t.Fatalf("the row stayed open: %q", got)
	}
	for _, label := range containerRowLabels {
		if ctShows(tt, label) {
			t.Errorf("%q is still drawn after folding: %v", label, tt.Texts())
		}
	}
}

// TestContainerRowOpensOneAtATime: opening another row folds the one before it
// with its log, so there is never a second set of buttons on the page.
func TestContainerRowOpensOneAtATime(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if !ctShows(tt, "line one") {
		t.Fatalf("the log did not open: %v", tt.Texts())
	}

	ctExpandRow(t, tt, "db")
	if got := tb.containerPane.expandFor(); got == "" {
		t.Fatal("the second row did not open")
	}
	// The first row's log went with it.
	if tb.containerPane.logsName != "" || ctShows(tt, "line one") || ctShows(tt, "日志 · redis") {
		t.Errorf("the previous row's log stayed: name=%q texts=%v", tb.containerPane.logsName, tt.Texts())
	}
	// The one panel on the page belongs to the second row: its actions sit
	// under db, not under redis.
	row := mustBox(t, tt, "db")
	start, ok := tt.Find("启动")
	if !ok {
		t.Fatalf("the second row's actions are missing: %v", tt.Texts())
	}
	if start.Y < row.Y+row.H-1 {
		t.Errorf("the actions at y=%.0f are not under the db row (y=%.0f..%.0f)", start.Y, row.Y, row.Y+row.H)
	}
	// 日志 now reads the second row's log.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if tb.containerPane.logsName != "db" {
		t.Errorf("logsName = %q, want the row the panel belongs to", tb.containerPane.logsName)
	}
}

// TestContainerRowStateIsTidiedUp: leaving the tab and a refresh that drops the
// row fold it with its log (review R3).
func TestContainerRowStateIsTidiedUp(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	cp := &tb.containerPane
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if cp.expandFor() == "" || cp.logsName == "" {
		t.Fatalf("nothing open to tidy: row=%q log=%q", cp.expandFor(), cp.logsName)
	}

	// Leaving the tab takes the panel with it.
	cp.closeContainerRow()
	tt.Frame()
	if cp.expandFor() != "" || cp.logsName != "" || ctShows(tt, "启动") {
		t.Errorf("leaving the tab left the panel: row=%q log=%q", cp.expandFor(), cp.logsName)
	}

	// A refresh that no longer lists the row folds it.
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	cp.containers = cp.containers[1:] // redis is gone from the host
	cp.pruneContainerRow()
	tt.Frame()
	if cp.expandFor() != "" || cp.logsName != "" {
		t.Errorf("a dropped row kept its panel: row=%q log=%q", cp.expandFor(), cp.logsName)
	}
	// The row that is still there keeps its own panel when it is the open one.
	ctExpandRow(t, tt, "db")
	cp.pruneContainerRow()
	if cp.expandFor() == "" {
		t.Errorf("a row still in the list was folded by the refresh")
	}
	_ = a
}

// TestContainerRowPanelHasItsAccentBar: the panel is marked as belonging to the
// row above by the 2 DIP accent bar on its left, set in by ctExpandIndent.
func TestContainerRowPanelHasItsAccentBar(t *testing.T) {
	a, _ := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	img := tt.Image()
	acc := themePaletteOf("light").Accent
	row := mustBox(t, tt, "redis")
	next := mustBox(t, tt, "db")
	for x := int(row.X + ctExpandIndent); x < int(row.X+ctExpandIndent+ctExpandBarW); x++ {
		run, best := 0, 0
		for y := int(row.Y+row.H) - 2; y < int(next.Y); y++ {
			c := img.RGBAAt(x, y)
			if c.R == acc.R && c.G == acc.G && c.B == acc.B {
				run++
				if run > best {
					best = run
				}
			} else {
				run = 0
			}
		}
		if best < 20 {
			t.Errorf("no accent bar at x=%d: the longest run of the accent colour is %dpx", x, best)
		}
	}
}

// TestContainerRowPanelFitsAShortWindow: at 900x600 the log inside the panel
// stays inside the window and in its own capped box (the table scrolls, as it
// always did, when the panel is taller than the rows that are left).
func TestContainerRowPanelFitsAShortWindow(t *testing.T) {
	a, _ := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 900, 600)
	ctExpandRow(t, tt, "redis")
	// The actions alone fit the window at the minimum width and height.
	for _, label := range containerRowLabels {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q is missing: %v", label, tt.Texts())
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > 900 || r.Y+r.H > 600 {
			t.Errorf("%q runs out of the 900x600 window: (%.0f,%.0f) %.0fx%.0f", label, r.X, r.Y, r.W, r.H)
		}
	}
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	r, ok := tt.Find("line one")
	if !ok {
		t.Fatalf("the log is missing: %v", tt.Texts())
	}
	if r.Y+r.H > 600 {
		t.Errorf("the log runs out of the window: %.0f", r.Y+r.H)
	}
	// The log is in its own scroll box, capped at ctExpandLogH: the two lines
	// of this fixture sit inside it, not pushed below the window.
	if r.Y < mustBox(t, tt, "redis").Y {
		t.Errorf("the log (y=%.0f) is above the row it belongs to", r.Y)
	}
}
