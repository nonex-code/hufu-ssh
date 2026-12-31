package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The server manager's two-column window (wide, >= serversSplitMinW DIPs): the
// list keeps the left column and the selected host's details and actions show
// in the pane on the right. A narrow window keeps the one list whose rows expand
// under themselves — those tests live in servers_ui_test.go.

// serversSplitApp is the wide-window fixture: the same catalogue the row tests
// use (a favourite with tags and notes, a connected session and a last
// connection) plus a second plain host.
func serversSplitApp() *App {
	a := readyApp(
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key", Favorite: true,
			Tags: []string{"env=prod", "role=web"}, Notes: "gateway"},
		proto.HostInfo{Alias: "staging", User: "ci", Addr: "10.0.0.9:22", Auth: "key"},
	)
	a.recent = []recentConn{{Alias: "prod", At: time.Now().Add(-5 * time.Minute)}}
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	return a
}

// serversPaneRightOf asserts that a label is drawn in the right-hand pane —
// the column the window ends with, serversDetailW wide — and returns its box.
func serversPaneRightOf(t *testing.T, tt *ui.Tester, w int, name string) ui.Rect {
	t.Helper()
	r := mustFind(t, tt, name)
	if r.X < float32(w)-serversDetailW-0.5 {
		t.Errorf("%q sits at x=%.0f, left of the detail pane (which starts at %.0f)",
			name, r.X, float32(w)-serversDetailW)
	}
	return r
}

// TestServersWideWindowShowsTheHostPane: with nothing selected the right column
// says how to use it; a click on a row selects that host (its row is marked) and
// the pane then carries its details and the four actions, under the same keys
// the narrow window's row panel uses.
func TestServersWideWindowShowsTheHostPane(t *testing.T) {
	a := serversSplitApp()
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()

	// Nothing selected: the list has the rows, the pane has the hint.
	hint := serversPaneRightOf(t, tt, 1200, tr("左边选一台服务器，这里显示它的详情和操作"))
	if hint.Y > 400 {
		t.Errorf("the hint (y=%.0f) is not near the top of the pane", hint.Y)
	}
	for _, gone := range []string{"连接 prod", "编辑 prod", "把 prod 移到分组", "删除 prod"} {
		if tt.HasText(gone) {
			t.Fatalf("a row shows %q before it was selected: %v", gone, tt.Texts())
		}
	}
	// The rows are in the left column, with their checkbox.
	row, ok := tt.Find("prod")
	if !ok {
		t.Fatalf("no prod row in the list: %v", tt.Texts())
	}
	if row.X+row.W > float32(1200)-serversDetailW+1 {
		t.Errorf("the prod row (ends x=%.0f) runs into the pane (starts %.0f)",
			row.X+row.W, float32(1200)-serversDetailW)
	}
	mustFind(t, tt, "选择 prod")
	mustFind(t, tt, "deploy@10.0.0.5:22")

	// A click selects it: the pane shows the details and the four actions.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	if a.serversSel != "prod" {
		t.Fatalf("serversSel = %q after clicking the row, want prod", a.serversSel)
	}
	if tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("the hint stayed after a host was selected: %v", tt.Texts())
	}
	for _, want := range []string{"10.0.0.5:22", "deploy", "key", "未分组", "env=prod role=web", "gateway"} {
		if !tt.HasText(want) {
			t.Errorf("the host's %q is not shown: %v", want, tt.Texts())
		}
	}
	for _, want := range []string{"地址", "用户", "认证", "分组", "标签", "备注", "收藏", "转发", "最近连接"} {
		serversPaneRightOf(t, tt, 1200, want)
	}
	for _, want := range []string{"连接 prod", "编辑 prod", "把 prod 移到分组", "删除 prod"} {
		serversPaneRightOf(t, tt, 1200, want)
	}
	if tt.HasText("连接 staging") || tt.HasText("编辑 staging") {
		t.Fatalf("the second host's actions are drawn with prod selected: %v", tt.Texts())
	}

	// Selecting the other row swaps the pane; the first host's actions go.
	if err := tt.Click("staging"); err != nil {
		t.Fatalf("click the staging row: %v", err)
	}
	tt.Frame()
	if a.serversSel != "staging" {
		t.Fatalf("serversSel = %q after clicking staging, want staging", a.serversSel)
	}
	serversPaneRightOf(t, tt, 1200, "编辑 staging")
	if !tt.HasText("10.0.0.9:22") {
		t.Errorf("the staging host's address is not shown: %v", tt.Texts())
	}
	if tt.HasText("连接 prod") || tt.HasText("删除 prod") {
		t.Fatalf("the previous host's actions stayed in the pane: %v", tt.Texts())
	}
}

// TestServersWideWindowMarksTheSelectedRow: the row that is selected carries the
// accent border; the others keep the hairlines.
func TestServersWideWindowMarksTheSelectedRow(t *testing.T) {
	a := serversSplitApp()
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	img := tt.Image()
	pal := themePaletteOf("light")
	acc := pal.Accent
	border := pal.Border
	// The row is one button named 服务器 <alias>: its box is the whole row.
	sel, ok := tt.AccessByRole(ui.RoleButton, tr("服务器 ")+"prod")
	if !ok {
		t.Fatalf("no accessible prod row: %v", tt.Texts())
	}
	r := sel.Bounds
	c := img.RGBAAt(int(r.X), int(r.Y+r.H/2))
	if c.R != acc.R || c.G != acc.G || c.B != acc.B {
		t.Errorf("the selected row's left border is (%d,%d,%d), want the accent (%d,%d,%d)",
			c.R, c.G, c.B, acc.R, acc.G, acc.B)
	}
	other, ok := tt.AccessByRole(ui.RoleButton, tr("服务器 ")+"staging")
	if !ok {
		t.Fatalf("no accessible staging row: %v", tt.Texts())
	}
	o := other.Bounds
	c2 := img.RGBAAt(int(o.X), int(o.Y+o.H/2))
	if c2.R != border.R || c2.G != border.G || c2.B != border.B {
		t.Errorf("an unselected row's border is (%d,%d,%d), want the hairline (%d,%d,%d)",
			c2.R, c2.G, c2.B, border.R, border.G, border.B)
	}
}

// TestServersWideWindowDeleteAsksInThePane: 删除 under the pane's buttons asks
// once more in a strip right under them (inlineConfirmBar), never in a window;
// 取消 folds it, 确认删除 runs the same delete the narrow window runs.
func TestServersWideWindowDeleteAsksInThePane(t *testing.T) {
	a, ag := confirmAgentApp(t, func(cfg *config.Config) error {
		cfg.Hosts["prod"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	})
	a.setHosts([]proto.HostInfo{{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key"}})
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()

	btn := serversPaneRightOf(t, tt, 1200, "删除 prod")
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod: %v", err)
	}
	tt.Frame()
	const ask = "将执行：删除连接 prod"
	strip := serversPaneRightOf(t, tt, 1200, ask)
	if strip.Y <= btn.Y {
		t.Errorf("the confirmation (y=%.0f) is not under the button that asked (y=%.0f)", strip.Y, btn.Y)
	}
	if a.hostsUI.delAlias != "prod" {
		t.Fatalf("delAlias = %q, want prod armed", a.hostsUI.delAlias)
	}
	if _, ok := ag.Config().Hosts["prod"]; !ok {
		t.Fatal("删除 deleted the host before 确认")
	}
	if a.confirmWin != nil || a.confirmReq != nil {
		t.Fatalf("a confirmation window was opened: %v %v", a.confirmWin, a.confirmReq)
	}

	// 取消 folds it and keeps the host (and the selection).
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || a.hostsUI.delAlias != "" {
		t.Fatalf("取消 left the confirmation armed: %q %v", a.hostsUI.delAlias, tt.Texts())
	}
	if _, ok := ag.Config().Hosts["prod"]; !ok {
		t.Fatal("取消 deleted the host")
	}
	if a.serversSel != "prod" {
		t.Fatalf("serversSel = %q after 取消, want the host still selected", a.serversSel)
	}

	// 删除 then 确认删除 removes it, and the pane goes back to the hint.
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	waitGone(t, "the host to go", func() bool {
		_, ok := ag.Config().Hosts["prod"]
		return !ok
	})
	waitGone(t, "the selection to clear", func() bool {
		tt.Frame()
		return a.serversSel == ""
	})
	// With no host left the page is its empty state, and the deleted host's
	// pane is gone with it.
	waitGone(t, "the empty state", func() bool {
		tt.Frame()
		return tt.HasText(tr("还没有服务器。"))
	})
	tt.Frame()
	if tt.HasText("编辑 prod") || tt.HasText("连接 prod") {
		t.Fatalf("the deleted host's pane stayed: %v", tt.Texts())
	}
}

// TestServersWideWindowSelectionFollowsTheList: the selection is dropped when
// the host leaves the list (filtered out, or the page closed) instead of showing
// a host the list no longer has; a narrower window goes back to the expanding
// rows. Nothing is auto-selected in its place.
func TestServersWideWindowSelectionFollowsTheList(t *testing.T) {
	a := serversSplitApp()
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	if a.serversSel != "prod" {
		t.Fatalf("serversSel = %q, want prod", a.serversSel)
	}

	// A filter that hides the selected host drops the selection (and the pane
	// shows the hint again) — it does not pick the host that is left.
	a.serverQuery = "staging"
	tt.Frame()
	if a.serversSel != "" {
		t.Fatalf("serversSel = %q after the filter hid it, want it cleared", a.serversSel)
	}
	if !tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("the pane kept the hidden host: %v", tt.Texts())
	}
	if tt.HasText("编辑 staging") {
		t.Fatalf("a host was auto-selected after the filter: %v", tt.Texts())
	}
	// Clearing the filter brings the list back, still with nothing selected.
	a.serverQuery = ""
	tt.Frame()
	if a.serversSel != "" {
		t.Fatalf("serversSel = %q after clearing the filter, want nothing selected", a.serversSel)
	}

	// Closing the page forgets the selection.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row again: %v", err)
	}
	tt.Frame()
	if a.serversSel != "prod" {
		t.Fatalf("serversSel = %q, want prod", a.serversSel)
	}
	a.closeServers()
	if a.serversSel != "" {
		t.Fatalf("closing the page kept the selection: %q", a.serversSel)
	}

	// A narrow window has no pane: the rows expand under themselves again.
	a.openServers()
	tt = ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	tt.SetSize(900, 700)
	tt.Frame()
	if tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("a narrow window still draws the detail pane: %v", tt.Texts())
	}
	if tt.HasText("连接 prod") {
		t.Fatalf("a narrow window shows the pane's buttons before a row is opened: %v", tt.Texts())
	}
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row in the narrow window: %v", err)
	}
	tt.Frame()
	row := mustFind(t, tt, "prod")
	btn := mustFind(t, tt, "连接 prod")
	if btn.Y <= row.Y {
		t.Errorf("连接 prod (y=%.0f) is not under its row in the narrow window (y=%.0f)", btn.Y, row.Y)
	}
}

// TestServersWideWindowEnglishHasNoChinese: the two-column manager speaks
// English too — the pane's hint, its labels, the badges and the buttons.
func TestServersWideWindowEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a := serversSplitApp()
	setLanguage("en")
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the wide manager leaked Chinese before a pick: %q", text)
		}
	}
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the wide manager leaked Chinese with a host selected: %q", text)
		}
	}
	for _, want := range []string{"Connect prod", "Edit prod", "Delete prod", "Last connection"} {
		if !tt.HasText(want) {
			t.Errorf("the English pane is missing %q: %v", want, tt.Texts())
		}
	}
}

// TestServersWideWindowFitsTheWindow: at 1200x900 the two-column manager stays
// inside the window — the header, filter and bulk rows are full width and keep
// the page padding, the list ends before the pane, the pane keeps its own right
// padding, and no laid-out text runs past either edge.
func TestServersWideWindowFitsTheWindow(t *testing.T) {
	const w, h = 1200, 900
	a := serversRowApp()
	tt := ui.NewTester(a.serversView, w, h)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	paneLeft := float32(w) - serversDetailW

	// The rows above the split are full width: they keep the page padding at
	// the right edge of the window, not the pane's.
	bulk := serversInside(t, tt, "批量传输", w, h, gapWide)
	serversInside(t, tt, "添加服务器", w, h, gapWide)
	splitY := bulk.Y + bulk.H

	// The list stays left of the pane: the selected row's box ends before the
	// pane's hairline (which sits at paneLeft).
	if row, ok := tt.AccessByRole(ui.RoleButton, tr("服务器 ")+"prod"); !ok {
		t.Fatalf("no accessible prod row: %v", tt.Texts())
	} else if row.Bounds.X+row.Bounds.W > paneLeft+0.5 {
		t.Errorf("the prod row (ends x=%.0f) runs into the pane (starts %.0f)",
			row.Bounds.X+row.Bounds.W, paneLeft)
	}

	// The pane's own pieces start at the pane and keep the page padding on the
	// right.
	for _, name := range []string{"最近连接", "删除 prod", "认证"} {
		r := serversInside(t, tt, name, w, h, gapWide)
		if r.X < paneLeft-0.5 {
			t.Errorf("%q sits at x=%.0f, outside the pane (starts %.0f)", name, r.X, paneLeft)
		}
	}

	// No laid-out text leaves the window, and below the split none crosses
	// from the list into the pane's column: a text belongs to one column.
	seen := map[string]bool{}
	for _, txt := range tt.Texts() {
		if seen[txt] {
			continue
		}
		seen[txt] = true
		r, ok := tt.Find(txt)
		if !ok || r.H <= 0 {
			continue
		}
		if r.X < -0.5 || r.X+r.W > float32(w)+0.5 {
			t.Errorf("%q leaves the window sideways: (%.0f,%.0f) %.0fx%.0f", txt, r.X, r.Y, r.W, r.H)
		}
		if r.Y+r.H > float32(h)+0.5 {
			t.Errorf("%q leaves the window downwards: y=%.0f h=%.0f", txt, r.Y, r.H)
		}
		if r.Y > splitY && r.X < paneLeft-0.5 && r.X+r.W > paneLeft+0.5 {
			t.Errorf("%q (x=%.0f..%.0f) straddles the split at %.0f", txt, r.X, r.X+r.W, paneLeft)
		}
	}
}

// TestServersWideWindowLongTextElides: a long alias, group, tag list and note
// still elide to one line in the 1200-wide list (the whole text in the
// tooltip), and the pane the click opens keeps its text inside the pane —
// wrapped, never running off the right edge.
func TestServersWideWindowLongTextElides(t *testing.T) {
	const w, h = 1200, 900
	long := strings.Repeat("prod-eu-central-1-", 5)
	group := strings.Repeat("生产环境核心", 8)
	tags := []string{"env=prod", "role=web", "region=eu-central-1", "team=platform"}
	notes := strings.Repeat("the main gateway ", 8)
	a := readyApp(proto.HostInfo{
		Alias: long, User: "deploy", Addr: "10.20.30.40:2222", Auth: "key",
		Group: group, Tags: tags, Notes: notes, Favorite: true,
	})
	tt := ui.NewTester(a.serversView, w, h)
	tt.Frame()
	paneLeft := float32(w) - serversDetailW

	// The row's lines elide to one line inside the list column. The row's own
	// name is 服务器 <alias>, so the alias text is found by its own text and
	// the row's tooltip carries the whole alias.
	alias := mustFind(t, tt, long)
	if alias.H > 20 {
		t.Errorf("the long alias wrapped onto %.0fpx instead of eliding", alias.H)
	}
	if alias.X+alias.W > paneLeft+0.5 {
		t.Errorf("the long alias (ends x=%.0f) runs into the pane (starts %.0f)", alias.X+alias.W, paneLeft)
	}
	if ai, ok := tt.Access(tr("服务器 ") + long); !ok || ai.Description != long {
		t.Errorf("row tooltip = %q (found=%v), want the whole alias", ai.Description, ok)
	}
	for _, name := range []string{"deploy@10.20.30.40:2222", strings.Join(tags, " "), notes, group} {
		r := mustFind(t, tt, name)
		if r.H > 20 {
			t.Errorf("%q wrapped onto %.0fpx instead of eliding in the list", name, r.H)
		}
		if r.X+r.W > paneLeft+0.5 {
			t.Errorf("%q (ends x=%.0f) runs into the pane (starts %.0f)", name, r.X+r.W, paneLeft)
		}
	}

	// Selecting it fills the pane: the long values are there, and the pane
	// keeps them inside its own column and the window's right padding.
	if err := tt.Click(long); err != nil {
		t.Fatalf("click the long row: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"标签", "备注", "分组", "最近连接", "编辑 " + long} {
		serversPaneRightOf(t, tt, w, want)
	}
	// Nothing may be painted in the page padding at the right edge below the
	// split (the full-width divider line above the columns is not part of this):
	// a wrapped or elided value in the pane that overflowed would show there.
	addr := serversPaneRightOf(t, tt, w, "地址")
	splitY := int(addr.Y) - 10
	if splitY < 0 {
		splitY = 0
	}
	img := tt.Image()
	pal := themePaletteOf("light")
	bg := pal.Background
	for y := splitY; y < h; y++ {
		for x := w - gapWide + 2; x < w; x++ {
			c := img.RGBAAt(x, y)
			if c.R != bg.R || c.G != bg.G || c.B != bg.B {
				t.Fatalf("ink at (%d,%d) inside the window's right padding: (%d,%d,%d) vs background (%d,%d,%d)",
					x, y, c.R, c.G, c.B, bg.R, bg.G, bg.B)
			}
		}
	}
	// And no laid-out text leaves the window.
	for _, txt := range tt.Texts() {
		r, ok := tt.Find(txt)
		if !ok || r.H <= 0 {
			continue
		}
		if r.X < -0.5 || r.X+r.W > float32(w)+0.5 || r.Y+r.H > float32(h)+0.5 {
			t.Errorf("%q leaves the window: (%.0f,%.0f) %.0fx%.0f", txt, r.X, r.Y, r.W, r.H)
		}
	}
}

// TestServersSplitThreshold: the manager splits from serversSplitMinW DIPs of
// window width up and keeps the one list just below it.
func TestServersSplitThreshold(t *testing.T) {
	a := serversSplitApp()
	tt := ui.NewTester(a.serversView, serversSplitMinW, 700)
	tt.Frame()
	if !tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("at %d DIP the manager has no detail pane yet: %v", serversSplitMinW, tt.Texts())
	}
	tt.SetSize(serversSplitMinW-1, 700)
	tt.Frame()
	if tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("at %d DIP the detail pane is still drawn: %v", serversSplitMinW-1, tt.Texts())
	}
	// The narrow side of the line is the expanding row it always was.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	if !tt.HasText("连接 prod") {
		t.Fatalf("at %d DIP the row does not open under itself: %v", serversSplitMinW-1, tt.Texts())
	}
}

// TestServersPageCloseClearsTheSelection: closing the page — its tab's ✕ or the
// window it was torn out into — forgets the selected host and folds the armed
// 删除, the same way closeServers does; opening it again starts from the hint
// and no confirmation. While the page is still shown somewhere (its window is
// torn out), the selection stays.
func TestServersPageCloseClearsTheSelection(t *testing.T) {
	a, _ := confirmAgentApp(t, func(cfg *config.Config) error {
		cfg.Hosts["prod"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	})
	a.setHosts([]proto.HostInfo{{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key"}})
	a.newWindowFn = (&windowSpy{}).newWindow
	a.openServers()
	tt := ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row: %v", err)
	}
	tt.Frame()
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod: %v", err)
	}
	tt.Frame()
	if a.serversSel != "prod" || a.hostsUI.delAlias != "prod" {
		t.Fatalf("before closing: serversSel=%q delAlias=%q", a.serversSel, a.hostsUI.delAlias)
	}

	// Closing the tab (the last view of the page) clears both.
	a.closePage(pageServers)
	if a.serversSel != "" || a.hostsUI.delAlias != "" {
		t.Fatalf("closing the tab kept serversSel=%q delAlias=%q", a.serversSel, a.hostsUI.delAlias)
	}
	// Opening it again starts from the hint, with no confirmation bar.
	a.openServers()
	tt = ui.NewTester(a.serversView, 1200, 900)
	tt.Frame()
	if !tt.HasText(tr("左边选一台服务器，这里显示它的详情和操作")) {
		t.Fatalf("the reopened page lost its hint: %v", tt.Texts())
	}
	for _, gone := range []string{"将执行：删除连接 prod", "编辑 prod", "连接 prod"} {
		if tt.HasText(gone) {
			t.Fatalf("the reopened page still shows %q: %v", gone, tt.Texts())
		}
	}

	// The same through a torn-out window: while that window shows the page the
	// selection stays; closing it clears both.
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click the prod row again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod again: %v", err)
	}
	tt.Frame()
	a.tearOffPage(pageServers, ui.Point{X: 1200, Y: 100})
	if len(a.detached) != 1 {
		t.Fatalf("the page was not torn out: %d windows", len(a.detached))
	}
	if a.serversSel != "prod" || a.hostsUI.delAlias != "prod" {
		t.Fatalf("tearing the page out cleared the state early: serversSel=%q delAlias=%q",
			a.serversSel, a.hostsUI.delAlias)
	}
	a.closeDetachedWindow(a.detached[0])
	if a.serversSel != "" || a.hostsUI.delAlias != "" {
		t.Fatalf("closing the torn-out window kept serversSel=%q delAlias=%q",
			a.serversSel, a.hostsUI.delAlias)
	}
}

// TestServersWideWindowKeepsTheClusterSectionInTheList: a cluster stays a
// section of the left list, expanding to its matrix and run panel there; its
// member rows select the host like any other row, and the pane then shows that
// host's details.
func TestServersWideWindowKeepsTheClusterSectionInTheList(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	a.openServers()
	tt := clusterTester(t, a, "prod", 1200, 1000)
	clusterWaitRead(t, a, tt, "prod", 2)
	if !tt.HasText("监控矩阵 · prod") {
		t.Fatalf("the cluster section did not open in the wide list: %v", tt.Texts())
	}
	if !tt.HasText("运行 · prod") {
		t.Fatalf("the run panel is not in the cluster section: %v", tt.Texts())
	}
	// The matrix is in the left column, not in the pane.
	matrix := mustFind(t, tt, "监控矩阵 · prod")
	if matrix.X+matrix.W > float32(1200)-serversDetailW+1 {
		t.Errorf("the matrix (ends x=%.0f) runs into the detail pane (starts %.0f)",
			matrix.X+matrix.W, float32(1200)-serversDetailW)
	}
	// A cluster member can be selected; the pane shows that host.
	a.selectServerHost("web-1")
	tt.Frame()
	if a.serversSel != "web-1" {
		t.Fatalf("serversSel = %q, want web-1", a.serversSel)
	}
	serversPaneRightOf(t, tt, 1200, "连接 web-1")
	serversPaneRightOf(t, tt, 1200, "编辑 web-1")
	serversPaneRightOf(t, tt, 1200, "地址")
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "连接 web-2") {
		t.Fatalf("the other member's actions are drawn: %v", tt.Texts())
	}
}
