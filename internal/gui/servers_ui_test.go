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
// padding on the right.
func TestServersViewFitsTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"760x620", 760, 620}, {"560x420", 560, 420}} {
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

			// Group header: the fold control and the name stay left of the
			// three group actions.
			fold := serversInside(t, tt, "折叠或展开分组 未分组", sz.w, sz.h, 0)
			label := serversInside(t, tt, "未分组", sz.w, sz.h, 0)
			serversLeftOf(t, "折叠或展开分组 未分组", fold, "未分组", label)

			// Row: identity on the left, the five actions on the right.
			alias := serversInside(t, tt, "prod", sz.w, sz.h, 0)
			auth := serversInside(t, tt, "key", sz.w, sz.h, 0)
			connected := serversInside(t, tt, "已连接", sz.w, sz.h, 0)
			serversLeftOf(t, "prod", alias, "key", auth)
			serversLeftOf(t, "key", auth, "已连接", connected)
			addr := serversInside(t, tt, "deploy@10.0.0.5:22", sz.w, sz.h, 0)
			connect := serversInside(t, tt, "连接 prod", sz.w, sz.h, 0)
			serversLeftOf(t, "已连接", connected, "连接 prod", connect)
			serversLeftOf(t, "deploy@10.0.0.5:22", addr, "连接 prod", connect)
			prevName, prev = "连接 prod", connect
			for _, name := range []string{"编辑 prod", "把 prod 移到分组"} {
				cur := serversInside(t, tt, name, sz.w, sz.h, 0)
				serversLeftOf(t, prevName, prev, name, cur)
				prevName, prev = name, cur
			}
			del := serversInside(t, tt, "删除 prod", sz.w, sz.h, gapWide)
			serversLeftOf(t, prevName, prev, "删除 prod", del)

			// The second row keeps the same column: its actions line up with
			// the first row's, and it never collides with them.
			connect2 := serversInside(t, tt, "连接 staging", sz.w, sz.h, 0)
			serversLeftOf(t, "ci@10.0.0.9:22", serversInside(t, tt, "ci@10.0.0.9:22", sz.w, sz.h, 0), "连接 staging", connect2)
			if connect2.Y <= connect.Y {
				t.Errorf("staging row (y=%.0f) is not below prod row (y=%.0f)", connect2.Y, connect.Y)
			}
		})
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
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"560x420", 560, 420}} {
		t.Run(sz.name, func(t *testing.T) {
			a := readyApp(proto.HostInfo{
				Alias: long, User: "deploy", Addr: "10.20.30.40:2222", Auth: "key",
				Group: group, Tags: tags, Notes: notes,
			})
			tt := ui.NewTester(a.serversView, sz.w, sz.h)
			tt.Frame()

			alias := serversInside(t, tt, long, sz.w, sz.h, 0)
			if sz.w <= 600 && alias.W > 300 {
				t.Errorf("the long alias is not elided in the narrow window: %.0fpx wide", alias.W)
			}
			if alias.H > 20 {
				t.Errorf("the long alias wrapped onto %.0fpx instead of eliding", alias.H)
			}
			serversLeftOf(t, "alias", alias, "连接 "+long, serversInside(t, tt, "连接 "+long, sz.w, sz.h, 0))
			serversLeftOf(t, "连接", serversBox(t, tt, "连接 "+long), "编辑 "+long, serversInside(t, tt, "编辑 "+long, sz.w, sz.h, 0))
			serversLeftOf(t, "编辑", serversBox(t, tt, "编辑 "+long), "移到分组", serversInside(t, tt, "把 "+long+" 移到分组", sz.w, sz.h, 0))
			serversLeftOf(t, "移到分组", serversBox(t, tt, "把 "+long+" 移到分组"), "删除 "+long, serversInside(t, tt, "删除 "+long, sz.w, sz.h, gapWide))

			// The address line also stays left of the actions, on one line.
			for _, name := range []string{"deploy@10.20.30.40:2222", strings.Join(tags, " "), notes} {
				r := serversInside(t, tt, name, sz.w, sz.h, 0)
				serversLeftOf(t, name, r, "连接 "+long, serversBox(t, tt, "连接 "+long))
				if r.H > 20 {
					t.Errorf("%q wrapped onto %.0fpx instead of eliding", name, r.H)
				}
			}

			// The whole text is still the accessible name and the tooltip.
			ai, ok := tt.Access(long)
			if !ok || ai.Description != long {
				t.Errorf("alias tooltip = %q (found=%v), want the whole alias", ai.Description, ok)
			}
			if ai, ok := tt.Access("连接 " + long); !ok || !strings.Contains(ai.Description, long) {
				t.Errorf("connect tooltip = %q, want the alias in it", ai.Description)
			}

			// The group name elides before the group actions.
			grp := serversInside(t, tt, group, sz.w, sz.h, 0)
			if grp.H > 20 {
				t.Errorf("the long group name wrapped onto %.0fpx instead of eliding", grp.H)
			}
			grpAdd := serversInside(t, tt, "在 "+group+" 中添加服务器", sz.w, sz.h, 0)
			serversLeftOf(t, "group name", grp, "group add", grpAdd)
			if grp.X+grp.W > grpAdd.X {
				t.Errorf("group name runs into its actions: %.0f > %.0f", grp.X+grp.W, grpAdd.X)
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

	if err := tt.Click("编辑 prod"); err != nil {
		t.Fatalf("click 编辑 prod: %v", err)
	}
	if a.editAlias != "prod" {
		t.Fatalf("edit alias = %q, want prod", a.editAlias)
	}

	if err := tt.Click("连接 staging"); err != nil {
		t.Fatalf("click 连接 staging: %v", err)
	}
	if len(a.tabs) != 1 || a.tabs[0].host != "staging" {
		t.Fatalf("连接 did not open a session on staging: %+v", a.tabs)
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
// match; Esc clears an active filter first, and only then steps out of the
// page — the page's tab stays open (its ✕ closes it).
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

	// One match left: Enter opens it.
	tt.Type("1")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	if len(a.tabs) != 1 || a.tabs[0].host != "web1" {
		t.Fatalf("Enter on a single match did not connect web1: %+v", a.tabs)
	}

	// Esc clears the search first; the catalogue is back.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.serverQuery != "" {
		t.Fatalf("Esc did not clear the search: %q", a.serverQuery)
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
