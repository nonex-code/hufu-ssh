package gui

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// --- helpers ---------------------------------------------------------------

// serversBox returns the box of the element or text named name in the last
// frame. Access first (a button's box, a field's box, a text's box with its
// tooltip in Description), Find as the fallback for bare text.
func serversBox(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	if ai, ok := tt.Access(name); ok {
		return ai.Bounds
	}
	if r, ok := tt.Find(name); ok {
		return r
	}
	t.Fatalf("%q is not in the tree: %v", name, tt.Texts())
	return ui.Rect{}
}

// serversInside checks the element is painted with a real box inside the
// window, and (rightPad > 0) that its right edge keeps the page padding.
func serversInside(t *testing.T, tt *ui.Tester, name string, w, h int, rightPad float32) ui.Rect {
	t.Helper()
	r := serversBox(t, tt, name)
	if r.W < 4 || r.H < 4 {
		t.Errorf("%q has no visible box: %.0fx%.0f", name, r.W, r.H)
		return r
	}
	if r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
		t.Errorf("%q runs out of the %dx%d window: at (%.0f,%.0f) %.0fx%.0f", name, w, h, r.X, r.Y, r.W, r.H)
	}
	if rightPad > 0 && r.X+r.W > float32(w)-rightPad+1 {
		t.Errorf("%q overflows the page padding: right edge %.0f in a %d wide window", name, r.X+r.W, w)
	}
	return r
}

// serversLeftOf checks the two boxes do not overlap along the row (the second
// starts at or after the first ends).
func serversLeftOf(t *testing.T, aName string, a ui.Rect, bName string, b ui.Rect) {
	t.Helper()
	if a.X+a.W > b.X+0.5 {
		t.Errorf("%q (%.0f..%.0f) overlaps %q (starts %.0f)", aName, a.X, a.X+a.W, bName, b.X)
	}
}

// serversRowApp is the manager's fixture with everything a row can show: a
// favourite, auth, tags, notes, a connected session and a last connection.
func serversRowApp() *App {
	a := readyApp(
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key", Favorite: true,
			Tags: []string{"env=prod", "role=web"}, Notes: "gateway"},
		proto.HostInfo{Alias: "staging", User: "ci", Addr: "10.0.0.9:22", Auth: "key"},
	)
	a.recent = []recentConn{{Alias: "prod", At: time.Now().Add(-5 * time.Minute)}}
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	return a
}

// --- layout ----------------------------------------------------------------

// The manager fits the window at both sizes (#41 review: 1200x900 and 900x600)
// and at its own default and minimum size (760x620, 560x420): nothing leaves
// the window, nothing overlaps on a row, and every control keeps the page
// padding on the right. A wide window (1200) draws two columns — the list and
// the selected host's pane (servers_split_test.go); the one-list layout this
// test walks is the narrow one (900 and below), so the loop covers those.
func TestServersViewFitsTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"900x600", 900, 600}, {"760x620", 760, 620}, {"560x420", 560, 420}} {
		t.Run(sz.name, func(t *testing.T) {
			a := serversRowApp()
			tt := ui.NewTester(a.serversView, sz.w, sz.h)
			tt.Frame()

			// Header row: title, then 新建分组, then 添加服务器 at the right edge.
			title := serversInside(t, tt, "服务器 · 2", sz.w, sz.h, 0)
			newGroup := serversInside(t, tt, "新建分组", sz.w, sz.h, 0)
			add := serversInside(t, tt, "添加服务器", sz.w, sz.h, gapWide)
			serversLeftOf(t, "服务器 · 2", title, "新建分组", newGroup)
			serversLeftOf(t, "新建分组", newGroup, "添加服务器", add)

			// Filter row: search takes the free width, then the two filters.
			search := serversInside(t, tt, "搜索服务器", sz.w, sz.h, 0)
			tag := serversInside(t, tt, "标签过滤 env=prod", sz.w, sz.h, 0)
			group := serversInside(t, tt, "分组过滤", sz.w, sz.h, gapWide)
			serversLeftOf(t, "搜索服务器", search, "标签过滤 env=prod", tag)
			serversLeftOf(t, "标签过滤 env=prod", tag, "分组过滤", group)

			// Selection row: the six actions and the counter on one line.
			prevName := "全选标签"
			prev := serversInside(t, tt, prevName, sz.w, sz.h, 0)
			for _, name := range []string{"全选分组", "全选筛选结果", "清空选择", "已选 0", "批量执行"} {
				cur := serversInside(t, tt, name, sz.w, sz.h, 0)
				serversLeftOf(t, prevName, prev, name, cur)
				prevName, prev = name, cur
			}
			transfer := serversInside(t, tt, "批量传输", sz.w, sz.h, gapWide)
			serversLeftOf(t, prevName, prev, "批量传输", transfer)

			// Group header: the fold control and the name only. The group's
			// three actions live in the panel the header opens (#533).
			fold := serversInside(t, tt, "折叠或展开分组 未分组", sz.w, sz.h, 0)
			label := serversInside(t, tt, "未分组", sz.w, sz.h, 0)
			serversLeftOf(t, "折叠或展开分组 未分组", fold, "未分组", label)
			if tt.HasText("重命名分组") || tt.HasText("解散分组") {
				t.Fatalf("a group header shows its actions inline: %v", tt.Texts())
			}

			// Row: identity on the left, a chevron at the end — no buttons.
			alias := serversInside(t, tt, "prod", sz.w, sz.h, 0)
			auth := serversInside(t, tt, "key", sz.w, sz.h, 0)
			connected := serversInside(t, tt, "已连接", sz.w, sz.h, 0)
			serversLeftOf(t, "prod", alias, "key", auth)
			serversLeftOf(t, "key", auth, "已连接", connected)
			addr := serversInside(t, tt, "deploy@10.0.0.5:22", sz.w, sz.h, 0)
			if tt.HasText("连接 prod") || tt.HasText("删除 prod") {
				t.Fatalf("a folded row still shows its actions: %v", tt.Texts())
			}

			// A click opens its actions under it, inside the window.
			if err := tt.Click("prod"); err != nil {
				t.Fatalf("open the prod row: %v", err)
			}
			tt.Frame()
			prevName, prev = "连接 prod", serversInside(t, tt, "连接 prod", sz.w, sz.h, 0)
			if prev.Y <= addr.Y {
				t.Errorf("连接 prod (y=%.0f) is not under its row (y=%.0f)", prev.Y, addr.Y)
			}
			for _, name := range []string{"编辑 prod", "把 prod 移到分组"} {
				cur := serversInside(t, tt, name, sz.w, sz.h, 0)
				serversLeftOf(t, prevName, prev, name, cur)
				prevName, prev = name, cur
			}
			del := serversInside(t, tt, "删除 prod", sz.w, sz.h, gapWide)
			serversLeftOf(t, prevName, prev, "删除 prod", del)

			// The second row lines up with the first and stays below it;
			// only one row is open at a time.
			second := serversInside(t, tt, "ci@10.0.0.9:22", sz.w, sz.h, 0)
			if second.Y <= addr.Y {
				t.Errorf("staging row (y=%.0f) is not below prod row (y=%.0f)", second.Y, addr.Y)
			}
			if tt.HasText("连接 staging") {
				t.Fatalf("the second row opened with the first: %v", tt.Texts())
			}
			openRowInTable(t, tt, "staging")
			if !tt.HasText("连接 staging") || tt.HasText("连接 prod") {
				t.Fatalf("one row at a time: %v", tt.Texts())
			}
		})
	}
}

// #533 P2-6 第2条: the server manager lists entries only. A row is the alias
// with a chevron; its four actions open in the panel under it, the group's
// three in the panel the header opens — one row at a time.
func TestServerManagerRowPanelsOpenOneAtATime(t *testing.T) {
	a := readyApp(
		proto.HostInfo{Alias: "web1", User: "u", Addr: "10.0.0.1:22", Auth: "key", Group: "生产"},
		proto.HostInfo{Alias: "web2", User: "u", Addr: "10.0.0.2:22", Auth: "key", Group: "生产"},
	)
	tt := ui.NewTester(a.serversView, 900, 700)
	tt.Frame()

	// Nothing in the list offers an action while every row is folded.
	for _, gone := range []string{"连接 web1", "编辑 web1", "把 web1 移到分组", "删除 web1",
		"重命名分组 生产", "解散分组 生产"} {
		if tt.HasText(gone) {
			t.Fatalf("a folded row shows %q: %v", gone, tt.Texts())
		}
	}
	// Every host row shows the folded marker (▸). The one ▾ on screen is the
	// group header's own fold control: 生产's rows are listed, so it points
	// down (a folded group's control points right — see the fold test below).
	if countRowLabels(tt, "▸") == 0 || countRowLabels(tt, "▾") != 1 {
		t.Fatalf("every row must show a folded chevron and only the group's own fold control a ▾: %v", tt.Texts())
	}

	// The group header opens its three actions under itself. The two ▾ are
	// the fold control (rows listed) and the header row's own open panel.
	if err := tt.Click("生产"); err != nil {
		t.Fatalf("open the group panel: %v", err)
	}
	tt.Frame()
	if countRowLabels(tt, "▾") != 2 {
		t.Fatalf("the open group panel must show its own ▾ beside the fold control's: %v", tt.Texts())
	}
	header := mustFind(t, tt, "折叠或展开分组 生产")
	for _, want := range []string{"在 生产 中添加服务器", "重命名分组 生产", "解散分组 生产"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("the group panel misses %q: %v", want, tt.Texts())
		}
		if r.Y <= header.Y {
			t.Errorf("%q (y=%.0f) is not under the group header (y=%.0f)", want, r.Y, header.Y)
		}
	}

	// A row's panel replaces the group's: one row open at a time.
	openRowInTable(t, tt, "web1")
	if tt.HasText("解散分组 生产") {
		t.Fatalf("the group panel stayed open under a row: %v", tt.Texts())
	}
	if countRowLabels(tt, "▾") != 2 {
		t.Fatalf("two panels are open at once: %v", tt.Texts())
	}
	row := mustFind(t, tt, "web1")
	for _, want := range []string{"连接 web1", "编辑 web1", "把 web1 移到分组", "删除 web1"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("the row panel misses %q: %v", want, tt.Texts())
		}
		if r.Y <= row.Y {
			t.Errorf("%q (y=%.0f) is not under its row (y=%.0f)", want, r.Y, row.Y)
		}
	}
	if tt.HasText("连接 web2") {
		t.Fatalf("the second row opened with the first: %v", tt.Texts())
	}

	// A second click folds the row again and arms nothing.
	openRowInTable(t, tt, "web1")
	if tt.HasText("连接 web1") {
		t.Fatalf("a second click left the panel open: %v", tt.Texts())
	}
	if countRowLabels(tt, "▾") != 1 {
		t.Fatalf("a folded list still shows a row panel open: %v", tt.Texts())
	}
	if a.editAlias != "" {
		t.Fatalf("opening a row opened the editor: %q", a.editAlias)
	}
}

// Long aliases, group names, tags and notes elide inside their column instead
// of pushing the row actions out; the full text stays as the tooltip.
func TestServersLongTextElidesAndKeepsTooltip(t *testing.T) {
	long := strings.Repeat("prod-eu-central-1-", 5)
	group := strings.Repeat("生产环境核心", 8)
	tags := []string{"env=prod", "role=web", "region=eu-central-1", "team=platform"}
	notes := strings.Repeat("the main gateway ", 8)
	for _, sz := range []struct {
		name string
		w, h int
	}{{"900x600", 900, 600}, {"560x420", 560, 420}} {
		t.Run(sz.name, func(t *testing.T) {
			a := readyApp(proto.HostInfo{
				Alias: long, User: "deploy", Addr: "10.20.30.40:2222", Auth: "key",
				Group: group, Tags: tags, Notes: notes,
			})
			tt := ui.NewTester(a.serversView, sz.w, sz.h)
			tt.Frame()

			alias := serversInside(t, tt, long, sz.w, sz.h, 0)
			if alias.W > float32(sz.w)-60 {
				t.Errorf("the long alias fills the whole row instead of eliding: %.0fpx of %d", alias.W, sz.w)
			}
			if alias.H > 20 {
				t.Errorf("the long alias wrapped onto %.0fpx instead of eliding", alias.H)
			}
			if tt.HasText("连接 " + long) {
				t.Fatalf("a folded row shows its actions: %v", tt.Texts())
			}

			// The address line stays on one line and elides with the row.
			for _, name := range []string{"deploy@10.20.30.40:2222", strings.Join(tags, " "), notes} {
				r := serversInside(t, tt, name, sz.w, sz.h, 0)
				if r.H > 20 {
					t.Errorf("%q wrapped onto %.0fpx instead of eliding", name, r.H)
				}
			}

			// The whole text is still the accessible name and the tooltip.
			ai, ok := tt.Access(long)
			if !ok || ai.Description != long {
				t.Errorf("alias tooltip = %q (found=%v), want the whole alias", ai.Description, ok)
			}

			// Opening the row puts its four actions under it, in the window,
			// one row of buttons that wraps instead of running off the edge.
			if err := tt.Click(long); err != nil {
				t.Fatalf("open the long row: %v", err)
			}
			tt.Frame()
			if ai, ok := tt.Access("连接 " + long); !ok || !strings.Contains(ai.Description, long) {
				t.Errorf("connect tooltip = %q, want the alias in it", ai.Description)
			}
			for _, name := range []string{"连接 " + long, "编辑 " + long, "把 " + long + " 移到分组", "删除 " + long} {
				serversInside(t, tt, name, sz.w, sz.h, 0)
			}

			// The group name elides in its header; the group's actions open
			// in the panel under it.
			grp := serversInside(t, tt, group, sz.w, sz.h, 0)
			if grp.H > 20 {
				t.Errorf("the long group name wrapped onto %.0fpx instead of eliding", grp.H)
			}
			if err := tt.Click(group); err != nil {
				t.Fatalf("open the long group's panel: %v", err)
			}
			tt.Frame()
			grpAdd := serversInside(t, tt, "在 "+group+" 中添加服务器", sz.w, sz.h, 0)
			serversInside(t, tt, "重命名分组 "+group, sz.w, sz.h, 0)
			serversInside(t, tt, "解散分组 "+group, sz.w, sz.h, 0)
			if grpAdd.Y <= grp.Y {
				t.Errorf("the group's actions (y=%.0f) are not under its header (y=%.0f)", grpAdd.Y, grp.Y)
			}
		})
	}
}

// The error banner stays inside the window with a long message and does not
// push the filter row under it.
func TestServersErrorBannerFitsTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			msg := "删除失败：" + strings.Repeat("连接 prod 已经不存在，agent 未就绪，请检查守护进程是否正在运行。", 3)
			a := readyApp(demoHosts...)
			a.serversErr = msg
			tt := ui.NewTester(a.serversView, sz.w, sz.h)
			tt.Frame()

			banner := serversInside(t, tt, msg, sz.w, sz.h, 0)
			dismiss := serversInside(t, tt, "关闭提示", sz.w, sz.h, gapWide)
			serversLeftOf(t, "error text", banner, "关闭提示", dismiss)
			filter := serversInside(t, tt, "搜索服务器", sz.w, sz.h, 0)
			if filter.Y < banner.Y+banner.H {
				t.Errorf("the filter row (y=%.0f) overlaps the error banner (ends %.0f)", filter.Y, banner.Y+banner.H)
			}
		})
	}
}

// --- interaction -----------------------------------------------------------

// Every row action keeps its entry point: 连接 opens a session and 编辑 opens
// the form on that alias. The host-scoped 运维… action is gone: running a
// script is the session's 脚本 pane, not a server row action.
func TestServersRowActions(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()

	// No host-scoped 运维… action any more: running a script is the session's
	// 脚本 pane, not a server row action.
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "运维") {
			t.Fatalf("the server row still offers a host-scoped ops action: %q (%v)", s, tt.Texts())
		}
	}

	// A row is a list entry: 编辑 and 连接 live in the panel under it, so the
	// row is clicked first.
	openRowInTable(t, tt, "prod")
	if err := tt.Click("编辑 prod"); err != nil {
		t.Fatalf("click 编辑 prod: %v", err)
	}
	if a.editAlias != "prod" {
		t.Fatalf("edit alias = %q, want prod", a.editAlias)
	}

	openRowInTable(t, tt, "staging")
	if err := tt.Click("连接 staging"); err != nil {
		t.Fatalf("click 连接 staging: %v", err)
	}
	if len(a.tabs) != 1 || a.tabs[0].host != "staging" {
		t.Fatalf("连接 did not open a session on staging: %+v", a.tabs)
	}
}

// 连接 from the manager puts the session it opened in front: the page steps
// aside the way a click on the session's own tab does (views.go: sessionTab),
// so the connecting tab — and, when the dial fails, the failure pane that says
// why — is never hidden behind the page. The page's tab stays on the strip and
// its filters stay as they were. Both shapes of the manager do the same thing:
// the wide window's detail pane and the narrow window's row panel.
func TestServersConnectShowsTheNewSession(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"narrow", 900, 600}, {"wide", 1200, 900}} {
		t.Run(sz.name, func(t *testing.T) {
			a := hostAssetsApp()
			a.openServers()
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()
			if a.activePage != pageServers {
				t.Fatalf("the manager is not in front: activePage=%q", a.activePage)
			}
			// One click on the row: the wide window selects the host for its
			// pane, the narrow one opens the row's own panel.
			openRowInTable(t, tt, "web1")
			if err := tt.Click("连接 web1"); err != nil {
				t.Fatalf("click 连接 web1: %v", err)
			}
			tt.Frame()
			if len(a.tabs) != 1 || a.tabs[0].host != "web1" {
				t.Fatalf("连接 did not open a session on web1: %+v", a.tabs)
			}
			if a.activePage != "" {
				t.Errorf("连接 left the manager covering the new session: activePage=%q", a.activePage)
			}
			if !a.pageOpen(pageServers) {
				t.Errorf("连接 closed the manager's tab, it must only step out of it: pages=%v", a.pages)
			}
		})
	}
}

// The connected pill follows the open tabs: a host with a session on it says
// 已连接, the other row does not.
func TestServersRowShowsConnectedState(t *testing.T) {
	a := serversRowApp()
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	n := 0
	for _, s := range tt.Texts() {
		if s == "已连接" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("已连接 appears %d times, want exactly the one row with a session: %v", n, tt.Texts())
	}
	a.tabs = nil
	tt.Frame()
	if tt.HasText("已连接") {
		t.Fatalf("已连接 shown with no open session: %v", tt.Texts())
	}
}

// The last connection recorded for a host is shown on its row.
func TestServersRowShowsLastConnection(t *testing.T) {
	a := serversRowApp()
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	if !tt.HasText("上次连接 5 分钟前") {
		t.Fatalf("last connection missing from the row: %v", tt.Texts())
	}
}

// Search: Enter connects the only match and does nothing while several hosts
// match. Connecting puts the new session in front — the manager steps aside
// and keeps its tab and its filter for the way back — and Esc clears an active
// filter first, and only then steps out of the page (the page's tab stays
// open; its ✕ closes it).
func TestServersSearchKeyboard(t *testing.T) {
	a := hostAssetsApp()
	a.openServers()
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()

	if err := tt.Click("搜索服务器"); err != nil {
		t.Fatalf("click the search box: %v", err)
	}
	tt.Type("web")
	tt.Frame()
	if !tt.HasText("web1") || tt.HasText("db1") {
		t.Fatalf("typing did not filter the list: %v", tt.Texts())
	}
	if !tt.HasText("筛选中") {
		t.Fatalf("an active search must say 筛选中: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	if len(a.tabs) != 0 {
		t.Fatalf("Enter with two matches opened a session: %+v", a.tabs)
	}

	// One match left: Enter opens it, and the session it opened is what shows:
	// the manager steps aside, its tab and the search stay for the way back.
	tt.Type("1")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	if len(a.tabs) != 1 || a.tabs[0].host != "web1" {
		t.Fatalf("Enter on a single match did not connect web1: %+v", a.tabs)
	}
	if a.activePage != "" {
		t.Fatalf("connecting left the manager covering the new session: activePage=%q", a.activePage)
	}
	if !a.pageOpen(pageServers) {
		t.Fatalf("connecting closed the page tab, it must only step out of it: pages=%v", a.pages)
	}
	if a.serverQuery == "" {
		t.Fatalf("connecting threw the search away: %q", a.serverQuery)
	}

	// Back on the manager: the search is still there and Esc clears it first;
	// the catalogue is back and the page stays in front.
	a.openServers()
	tt.Frame()
	if !tt.HasText("筛选中") {
		t.Fatalf("the search was not kept for the way back: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.serverQuery != "" {
		t.Fatalf("Esc did not clear the search: %q", a.serverQuery)
	}
	if a.activePage != pageServers {
		t.Fatalf("Esc cleared the search and also left the page: activePage=%q", a.activePage)
	}
	if !tt.HasText("db1") {
		t.Fatalf("the list did not come back after Esc: %v", tt.Texts())
	}

	// A second Esc, with nothing left to clear, steps out of the page back to
	// the session side — the page's tab stays on the strip.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.activePage != "" {
		t.Fatalf("Esc did not leave the page: activePage=%q", a.activePage)
	}
	if !a.pageOpen(pageServers) {
		t.Fatalf("Esc closed the page tab, it must only step out of it: pages=%v", a.pages)
	}
}

// The filter row clears all three filters, from the header button and from the
// no-match empty state.
func TestServersClearFilters(t *testing.T) {
	a := hostAssetsApp()
	a.serverQuery = "nothing-matches"
	a.hostsUI.tagFilter = "env=prod"
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()

	if !tt.HasText("筛选中") {
		t.Fatalf("filter state is not shown: %v", tt.Texts())
	}
	if !tt.HasText("没有匹配的服务器。") {
		t.Fatalf("no-match state missing: %v", tt.Texts())
	}
	if err := tt.Click("清空筛选"); err != nil {
		t.Fatalf("click 清空筛选: %v", err)
	}
	tt.Frame()
	if a.serverQuery != "" || a.hostsUI.tagFilter != "" || a.hostsUI.groupFilter != "" {
		t.Fatalf("filters not cleared: %q %q %q", a.serverQuery, a.hostsUI.tagFilter, a.hostsUI.groupFilter)
	}
	if tt.HasText("筛选中") || !tt.HasText("web1") {
		t.Fatalf("the full list did not come back: %v", tt.Texts())
	}
}

// The empty catalogue offers both ways to start and goes through the existing
// entry points (openEditor with no alias, openGroupCreate with none).
func TestServersEmptyState(t *testing.T) {
	a := readyApp()
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	for _, want := range []string{"还没有服务器。", "添加第一台服务器", "新建分组"} {
		if !tt.HasText(want) {
			t.Fatalf("empty state is missing %q: %v", want, tt.Texts())
		}
	}
	add := serversBox(t, tt, "添加第一台服务器")
	hint := serversBox(t, tt, "还没有服务器。")
	if add.Y < hint.Y {
		t.Errorf("the empty state's action (y=%.0f) is above its text (y=%.0f)", add.Y, hint.Y)
	}
	if err := tt.Click("添加第一台服务器"); err != nil {
		t.Fatalf("click 添加第一台服务器: %v", err)
	}
	if a.editAlias != "" || a.draft.auth != "key" {
		t.Fatalf("添加第一台服务器 did not open the empty form: alias=%q draft=%+v", a.editAlias, a.draft)
	}
}

// The error banner keeps the error on screen until it is dismissed.
func TestServersErrorStaysUntilDismissed(t *testing.T) {
	a := readyApp()
	a.setServersErr("删除失败：boom")
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("删除失败：boom") {
		t.Fatalf("the error is not on screen: %v", tt.Texts())
	}
	if err := tt.Click("关闭提示"); err != nil {
		t.Fatalf("click 关闭提示: %v", err)
	}
	tt.Frame()
	if a.snapshot().serversErr != "" || tt.HasText("删除失败：boom") {
		t.Fatalf("关闭提示 did not clear the error: %q %v", a.snapshot().serversErr, tt.Texts())
	}
}

// Folding a group hides its rows and says so; unfolding brings them back.
func TestServersGroupFoldState(t *testing.T) {
	a := groupedServersApp()
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	if !tt.HasText("web1") {
		t.Fatalf("web1 missing before folding: %v", tt.Texts())
	}
	if err := tt.Click("折叠或展开分组 生产"); err != nil {
		t.Fatalf("click fold: %v", err)
	}
	tt.Frame()
	if tt.HasText("web1") || tt.HasText("web2") {
		t.Fatalf("folded group still shows its rows: %v", tt.Texts())
	}
	if !tt.HasText("已折叠") {
		t.Fatalf("a folded group must say 已折叠: %v", tt.Texts())
	}
	if err := tt.Click("折叠或展开分组 生产"); err != nil {
		t.Fatalf("click unfold: %v", err)
	}
	tt.Frame()
	if tt.HasText("已折叠") || !tt.HasText("web1") {
		t.Fatalf("unfolding did not restore the group: %v", tt.Texts())
	}
}

// The bulk actions are disabled until something is selected, and clicking them
// while disabled opens nothing.
func TestServersBulkActionsNeedASelection(t *testing.T) {
	a := hostAssetsApp()
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	ai, ok := tt.Access("批量执行")
	if !ok || !ai.Disabled {
		t.Fatalf("批量执行 must be disabled with nothing selected (found=%v disabled=%v)", ok, ai.Disabled)
	}
	if err := tt.Click("批量执行"); err != nil {
		t.Fatalf("批量执行 is not hittable: %v", err)
	}
	if a.hostsUI.batch.mode != "" {
		t.Fatalf("批量执行 ran with no selection: %q", a.hostsUI.batch.mode)
	}

	if err := tt.Click("选择 web1"); err != nil {
		t.Fatalf("click 选择 web1: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已选 1") || a.selectedCount() != 1 {
		t.Fatalf("selection did not update: %d %v", a.selectedCount(), tt.Texts())
	}
	if ai, ok := tt.Access("批量执行"); !ok || ai.Disabled {
		t.Fatalf("批量执行 stayed disabled with one host selected: %+v", ai)
	}
	if err := tt.Click("批量执行"); err != nil {
		t.Fatalf("click 批量执行: %v", err)
	}
	if a.hostsUI.batch.mode != "exec" {
		t.Fatalf("批量执行 did not open the batch dialog: %q", a.hostsUI.batch.mode)
	}
}

// A second click on a row action does not double the window it opens: the
// editor is reused (openEditor focuses the one window), and the ops window is
// a singleton.
func TestServersAddButtonOpensOneForm(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	for i := 0; i < 2; i++ {
		if err := tt.Click("添加服务器"); err != nil {
			t.Fatalf("click 添加服务器 (%d): %v", i, err)
		}
	}
	if a.editAlias != "" || a.draft.auth != "key" {
		t.Fatalf("添加服务器 did not prepare the empty form: alias=%q draft=%+v", a.editAlias, a.draft)
	}
	if a.editor != nil {
		t.Fatalf("headless: no window must be created, got %v", a.editor)
	}
}

// --- language --------------------------------------------------------------

// Every tr("…") literal of the server manager has an English entry, and the
// file's own language entries never repeat a key another lang file already has.
func TestServersLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	for _, file := range []string{"servers.go", "servers_ui.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		keys := re.FindAllStringSubmatch(string(src), -1)
		if len(keys) == 0 {
			t.Fatalf("no tr() literal found in %s; the scan is broken", file)
		}
		for _, m := range keys {
			// A few shared keys are composed with tr() and may be empty by
			// design (the 在 … 中添加服务器 pattern); the local catalog's own
			// entries are checked non-empty below.
			if _, ok := enCatalog[m[1]]; !ok {
				t.Errorf("%s: missing English text for tr(%q)", file, m[1])
			}
		}
	}

	langSrc, err := os.ReadFile("lang_servers_ui.go")
	if err != nil {
		t.Fatalf("read lang_servers_ui.go: %v", err)
	}
	entry := regexp.MustCompile(`"([^"]+)":\s+"([^"]*)"`)
	entries := entry.FindAllStringSubmatch(string(langSrc), -1)
	if len(entries) < 10 {
		t.Fatalf("only %d entries found in lang_servers_ui.go; the scan is broken", len(entries))
	}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	own := map[string]string{}
	for _, m := range entries {
		own[m[1]] = m[2]
		if enCatalog[m[1]] == "" {
			t.Errorf("lang_servers_ui.go has no English for %q", m[1])
		}
	}
	for _, f := range files {
		name := f.Name()
		if name == "lang_servers_ui.go" || !strings.HasPrefix(name, "lang_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for zh, en := range own {
			// Another lang file may already translate the key (运维… is in
			// lang_ops_bench.go too): the catalog's init keeps the existing
			// entry, so a repeated key is only a problem when the wording
			// disagrees.
			if !strings.Contains(string(src), `"`+zh+`":`) {
				continue
			}
			same := regexp.MustCompile(`"` + regexp.QuoteMeta(zh) + `":\s+"` + regexp.QuoteMeta(en) + `"`)
			if !same.Match(src) {
				t.Errorf("lang_servers_ui.go repeats %q with different English than %s", zh, name)
			}
		}
	}
}

// The English manager shows no Chinese of its own, in every state it can be
// in: empty catalogue, no match, a full row with badges and notes, and an
// error banner.
func TestServersEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })

	// Build the fixtures first: readyApp resets the language to zh.
	empty := readyApp()

	nomatch := readyApp(demoHosts...)
	nomatch.serverQuery = "zzz"

	full := readyApp(
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key",
			Group: "Production", Favorite: true, Tags: []string{"env=prod"}, Notes: "gateway"},
		proto.HostInfo{Alias: "staging", User: "ci", Addr: "10.0.0.9:22", Auth: "key"},
	)
	full.recent = []recentConn{{Alias: "prod", At: time.Now().Add(-5 * time.Minute)}}
	full.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	full.collapsedGroups = map[string]bool{"Production": true}

	broken := readyApp(demoHosts...)
	broken.serversErr = "boom"

	setLanguage("en")
	render := func(a *App) *ui.Tester {
		tt := ui.NewTester(a.serversView, 900, 600)
		tt.Frame()
		return tt
	}
	check := func(name string, tt *ui.Tester) {
		t.Helper()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("%s leaked Chinese: %q", name, text)
			}
		}
	}
	check("empty", render(empty))
	check("no-match", render(nomatch))
	check("full", render(full))
	check("error", render(broken))
}
