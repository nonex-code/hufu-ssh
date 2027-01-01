package gui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The two columns of the 脚本库 window: the list on the left (300 DIP wide at
// the page's 20 DIP padding, so x 20..320) and the selected script's definition
// on the right (from x 332 on). opsLibListW + the 12 DIP gap + the padding.
const (
	opsLibLeftEnd  float32 = 20 + 300 // the left column's right edge
	opsLibRightBeg float32 = 332      // the right column's left edge
	opsLibNarrowW  int     = 720      // the narrowest window the library opens at
)

// opsLibraryTextIn asserts that a label is drawn inside the right column and
// returns its rect: the definition and its editors belong there, never under
// the list.
func opsLibraryRightColumn(t *testing.T, tt *ui.Tester, size string, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s: %q is not in the tree: %v", size, label, tt.Texts())
	}
	if r.X < opsLibRightBeg-0.5 {
		t.Errorf("%s: %q sits at x=%.0f, inside the left list (the right column starts at %.0f)",
			size, label, r.X, opsLibRightBeg)
	}
	return r
}

// opsLibraryLeftColumn asserts that a label is drawn inside the left list and
// returns its rect.
func opsLibraryLeftColumn(t *testing.T, tt *ui.Tester, size string, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s: %q is not in the tree: %v", size, label, tt.Texts())
	}
	if r.X < -0.5 || r.X+r.W > opsLibLeftEnd+0.5 {
		t.Errorf("%s: %q spans x=%.0f..%.0f, outside the left list (up to %.0f)",
			size, label, r.X, r.X+r.W, opsLibLeftEnd)
	}
	return r
}

// opsLibraryRightText asserts that some text containing sub is drawn in the
// right column: the definition's check lines are long sentences, not labels.
func opsLibraryRightText(t *testing.T, tt *ui.Tester, where, sub string) {
	t.Helper()
	for _, txt := range tt.Texts() {
		if !strings.Contains(txt, sub) {
			continue
		}
		r, ok := tt.Find(txt)
		if !ok {
			continue
		}
		if r.X < opsLibRightBeg-0.5 {
			t.Errorf("%s: %q sits at x=%.0f, inside the left list (the right column starts at %.0f)",
				where, txt, r.X, opsLibRightBeg)
		}
		return
	}
	t.Fatalf("%s: no text containing %q is in the tree: %v", where, sub, tt.Texts())
}

// A wide window shows the list and the definition side by side: the rows in
// the left column, the selected script's definition in the right one, both on
// screen at once — the definition no longer hides under a long grid of cards.
func TestScriptLibraryTwoColumnsAtWideWidths(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		where := "wide"
		a, op := libraryApp(t)
		sc, ok := op.sceneByID("ssh-baseline")
		if !ok {
			t.Fatalf("%dx%d: ssh-baseline is not in the catalogue", size.w, size.h)
		}
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()

		// Nothing selected: the list is there, the right column says how to
		// use it.
		opsLibraryLeftColumn(t, tt, where, sc.titleText())
		opsLibraryRightColumn(t, tt, where, tr("还没有选中脚本"))
		if tt.HasText("检查项") {
			t.Fatalf("%dx%d: a definition is shown before anything is selected", size.w, size.h)
		}

		// A click on the row selects the script; the definition is in the
		// right column, in view without scrolling the list away.
		if err := tt.Click(sc.titleText()); err != nil {
			t.Fatalf("%dx%d: click the row %q: %v", size.w, size.h, sc.titleText(), err)
		}
		tt.Frame()
		if a.ops.sceneSel != "ssh-baseline" {
			t.Fatalf("%dx%d: sceneSel = %q after clicking the row, want ssh-baseline", size.w, size.h, a.ops.sceneSel)
		}
		opsLibraryLeftColumn(t, tt, where, sc.titleText())
		title := opsLibraryRightColumn(t, tt, where, tr("检查项"))
		opsLibraryRightColumn(t, tt, where, "原始 JSON")
		opsLibraryRightColumn(t, tt, where, tr("导出 JSON"))
		opsLibraryRightColumn(t, tt, where, tr("复制为自定义"))
		opsLibraryRightColumn(t, tt, where, tr("内置·只读"))
		if title.X < opsLibRightBeg-0.5 || title.X+title.W > float32(size.w) {
			t.Errorf("%dx%d: the definition is at x=%.0f..%.0f, not inside the window's right column",
				size.w, size.h, title.X, title.X+title.W)
		}
		// The two columns do not overlap: the list ends before the right
		// column begins, also for the selected row.
		row := opsLibraryLeftColumn(t, tt, where, sc.titleText())
		if row.X+row.W > title.X {
			t.Errorf("%dx%d: the row (ends x=%.0f) runs into the right column (starts x=%.0f)",
				size.w, size.h, row.X+row.W, title.X)
		}
	}
}

// Clicking a row selects it and shows its definition beside the list; the
// selected row is marked and a second click does not fold it away (in this
// shape the definition is beside the list, so there is no 收起 to click).
// Clicking another row swaps the definition in the right column.
func TestScriptLibraryRowClickSelectsAndShowsItsDefinition(t *testing.T) {
	a, op := libraryApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click the ssh-baseline row: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "ssh-baseline" {
		t.Fatalf("sceneSel = %q, want ssh-baseline", a.ops.sceneSel)
	}
	for _, want := range []string{"ssh.no-root-login", "ssh.config-valid", "内置·只读"} {
		opsLibraryRightText(t, tt, "ssh-baseline", want)
	}
	if tt.HasText("net.ssh-port-allowed") {
		t.Fatalf("another script's check is shown for ssh-baseline: %v", tt.Texts())
	}

	// A second click on the same row keeps the selection: no collapse.
	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click the ssh-baseline row again: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "ssh-baseline" {
		t.Fatalf("sceneSel = %q after a second click, want it still selected", a.ops.sceneSel)
	}
	if !tt.HasText("ssh.config-valid") {
		t.Fatalf("the definition disappeared on the second click: %v", tt.Texts())
	}

	// Another row: its own definition replaces the first.
	if err := tt.Click("端口与防火墙放行巡检"); err != nil {
		t.Fatalf("click the net-firewall row: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "net-firewall" {
		t.Fatalf("sceneSel = %q after clicking net-firewall, want net-firewall", a.ops.sceneSel)
	}
	opsLibraryRightText(t, tt, "net-firewall", "net.ssh-port-allowed")
	opsLibraryRightText(t, tt, "net-firewall", "net.listening-unfirewalled")
	if tt.HasText("ssh.config-valid") {
		t.Fatalf("the previous script's definition is still shown: %v", tt.Texts())
	}
	_ = op
}

// The editors open in the right column, beside the list rather than under it:
// 编辑 of a custom pack and of a custom runbook, and the 导入 JSON editor.
// Closing one brings the definition (or the empty state) back.
func TestScriptLibraryEditorsOpenInRightColumn(t *testing.T) {
	home := opsHome(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "mine-pack.json"),
		`{"schema":1,"id":"mine-pack","title":"我的检查包","category":"自定义","checks":[{"id":"mine.os","path":"os.id","op":"eq","value":"ubuntu"}]}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "runbooks", "mine-flow.json"),
		`{"schema":1,"id":"mine-flow","title":"我的流程","steps":[{"name":"collect","facts":["os"]}]}`)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, nil)
	a.openOps()
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	// A custom pack: 编辑 puts the pack editor in the right column, and the
	// list stays on the left.
	if err := tt.Click("我的检查包"); err != nil {
		t.Fatalf("click the mine-pack row: %v", err)
	}
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit == nil || a.ops.packEdit.mode != "edit" {
		t.Fatalf("the pack editor did not open: %+v", a.ops.packEdit)
	}
	opsLibraryRightColumn(t, tt, "pack editor", tr("校验并保存"))
	opsLibraryRightColumn(t, tt, "pack editor", tr("关闭编辑器"))
	opsLibraryLeftColumn(t, tt, "pack editor", "我的检查包")
	if err := tt.Click("关闭编辑器"); err != nil {
		t.Fatalf("click 关闭编辑器: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit != nil {
		t.Fatalf("关闭编辑器 left the editor open: %+v", a.ops.packEdit)
	}
	opsLibraryRightColumn(t, tt, "after pack editor", tr("导出 JSON"))

	// A custom runbook: 编辑 puts the runbook editor in the right column.
	if err := tt.Click("我的流程"); err != nil {
		t.Fatalf("click the mine-flow row: %v", err)
	}
	tt.Frame()
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑 on a runbook: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit == nil || a.ops.rbEdit.mode != "edit" {
		t.Fatalf("the runbook editor did not open: %+v", a.ops.rbEdit)
	}
	opsLibraryRightColumn(t, tt, "runbook editor", tr("校验并保存"))
	opsLibraryRightColumn(t, tt, "runbook editor", tr("关闭编辑器"))
	opsLibraryLeftColumn(t, tt, "runbook editor", "我的流程")
	if err := tt.Click("关闭编辑器"); err != nil {
		t.Fatalf("click 关闭编辑器 on a runbook: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit != nil {
		t.Fatalf("关闭编辑器 left the runbook editor open: %+v", a.ops.rbEdit)
	}

	// 导入 JSON: the import editor takes the right column, the list stays.
	if err := tt.Click("导入 JSON"); err != nil {
		t.Fatalf("click 导入 JSON: %v", err)
	}
	tt.Frame()
	if !a.ops.importOpen {
		t.Fatal("导入 JSON did not open the import editor")
	}
	opsLibraryRightColumn(t, tt, "import editor", tr("校验并导入"))
	opsLibraryRightColumn(t, tt, "import editor", tr("关闭"))
	opsLibraryLeftColumn(t, tt, "import editor", "我的检查包")
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("click 关闭: %v", err)
	}
	tt.Frame()
	if a.ops.importOpen {
		t.Fatal("关闭 left the import editor open")
	}
	// Closing it brings the selected script's definition back.
	opsLibraryRightColumn(t, tt, "after import", tr("导出 JSON"))
}

// With nothing selected and nothing open the right column says how to use the
// window instead of drawing an empty box.
func TestScriptLibraryRightColumnEmptyState(t *testing.T) {
	a, _ := libraryApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	for _, want := range []string{tr("还没有选中脚本"), tr("点列表里的一个脚本，这里显示它的完整定义、操作和编辑器。")} {
		opsLibraryRightColumn(t, tt, "empty state", want)
	}
	for _, gone := range []string{"导出 JSON", "复制为自定义", "原始 JSON", "编辑", "删除"} {
		if opsExactLabel(tt, gone) {
			t.Fatalf("the empty right column offers %q: %v", gone, tt.Texts())
		}
	}
	// The list is still there beside it.
	opsLibraryLeftColumn(t, tt, "empty state", "OpenSSH 与基础主机基线")

	// Selecting a script replaces the hint; clearing the selection brings it
	// back.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	if tt.HasText(tr("还没有选中脚本")) {
		t.Fatalf("the hint is still shown with a script selected: %v", tt.Texts())
	}
	a.opsSceneToggle("")
	tt.Frame()
	if !tt.HasText(tr("还没有选中脚本")) {
		t.Fatalf("the hint is gone after clearing the selection: %v", tt.Texts())
	}
}

// A narrow window — the 720 DIP the library opens at is the narrowest — is one
// column: the list on top, the selected script's definition under it, in the
// same scroll, and nothing leaves the window sideways.
func TestScriptLibraryNarrowWindowIsOneColumn(t *testing.T) {
	for _, h := range []int{480, 900} {
		a, op := libraryApp(t)
		sc, ok := op.sceneByID("ssh-baseline")
		if !ok {
			t.Fatal("ssh-baseline is not in the catalogue")
		}
		tt := ui.NewTester(a.opsWindowView, opsLibNarrowW, h)
		tt.Frame()

		// The row takes the page's width: no 300 DIP list, no second column.
		row, ok := tt.Find(sc.titleText())
		if !ok {
			t.Fatalf("720x%d: the row %q is not in the tree: %v", h, sc.titleText(), tt.Texts())
		}
		if row.X+row.W <= 500 {
			t.Errorf("720x%d: the row is only %.0f wide at x=%.0f — still the narrow list column",
				h, row.W, row.X)
		}

		// A click selects it; the definition is under the list, in the same
		// column, not beside it.
		if err := tt.Click(sc.titleText()); err != nil {
			t.Fatalf("720x%d: click the row %q: %v", h, sc.titleText(), err)
		}
		tt.Frame()
		if a.ops.sceneSel != "ssh-baseline" {
			t.Fatalf("720x%d: sceneSel = %q after clicking the row", h, a.ops.sceneSel)
		}
		acts, ok := tt.Find(tr("导出 JSON"))
		if !ok {
			t.Fatalf("720x%d: the definition is missing: %v", h, tt.Texts())
		}
		if acts.X >= opsLibRightBeg {
			t.Errorf("720x%d: 导出 JSON sits at x=%.0f — the window is still two columns", h, acts.X)
		}
		above, ok := tt.Find(sc.titleText())
		if !ok {
			t.Fatalf("720x%d: the row is gone after selecting: %v", h, tt.Texts())
		}
		if acts.Y <= above.Y {
			t.Errorf("720x%d: the definition (y=%.0f) is not under the selected row (y=%.0f)", h, acts.Y, above.Y)
		}
		// It sits right under the row it belongs to, not at the bottom of the
		// list: one gap, the card's padding and its title above the actions.
		if gap := acts.Y - (above.Y + above.H); gap > 200 {
			t.Errorf("720x%d: the definition starts %.0f DIP under the row (at y=%.0f), not right under it",
				h, gap, acts.Y)
		}

		// Nothing leaves the window sideways, at any scroll offset, and the
		// definition is reachable by scrolling the one page.
		reached := false
		for step := 0; step < 60; step++ {
			for _, txt := range tt.Texts() {
				r, ok := tt.Find(txt)
				if !ok || r.H <= 0 {
					continue
				}
				if r.X < -0.5 || r.X+r.W > float32(opsLibNarrowW)+0.5 {
					t.Fatalf("720x%d: %q overflows sideways: (%.0f,%.0f) %.0fx%.0f",
						h, txt, r.X, r.Y, r.W, r.H)
				}
			}
			if r, ok := tt.Find("原始 JSON"); ok && r.Y >= 0 && r.Y+r.H <= float32(h) {
				reached = true
				break
			}
			before := ""
			for _, txt := range tt.Texts() {
				if r, ok := tt.Find(txt); ok && r.H > 0 {
					before += txt
				}
			}
			tt.Scroll(float32(opsLibNarrowW)/2, float32(h)/2, 0, 200)
			tt.Frame()
			after := ""
			for _, txt := range tt.Texts() {
				if r, ok := tt.Find(txt); ok && r.H > 0 {
					after += txt
				}
			}
			if after == before {
				break // scrolled to the bottom
			}
		}
		if !reached {
			t.Errorf("720x%d: 原始 JSON never came into view by scrolling the page", h)
		}
	}
}

// Esc belongs to the main window: the 脚本库 window does not claim it, so Esc
// only goes back to the session area and leaves the library open (a
// window-level shortcut is not deduplicated, so claiming it here would close
// the window as well).
func TestScriptLibraryDoesNotClaimEscape(t *testing.T) {
	a, _ := libraryApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !a.ops.open {
		t.Fatal("Esc closed the 脚本库 window: the main window owns Esc")
	}
	// Selecting a script and pressing Esc keeps both the window and the
	// selection: nothing in the library binds Esc.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !a.ops.open || a.ops.sceneSel != "ssh-baseline" {
		t.Fatalf("Esc changed the library: open=%v sel=%q", a.ops.open, a.ops.sceneSel)
	}
}

// The category chips and the search box filter the list in the two-column
// shape too, and the selected script keeps its definition in the right column
// even when the filter hides its row.
func TestScriptLibraryFiltersStillApplyToList(t *testing.T) {
	a, op := libraryApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	if err := tt.Click("加固"); err != nil {
		t.Fatalf("click the 加固 chip: %v", err)
	}
	tt.Frame()
	if !tt.HasText("OpenSSH 加固（单机）") {
		t.Fatalf("the 加固 filter lost its runbook: %v", tt.Texts())
	}
	if tt.HasText("漏洞基线：已装包版本对照漏洞清单") {
		t.Fatalf("the 加固 filter kept a 漏洞 pack: %v", tt.Texts())
	}
	if len(op.visibleScenes(op.sceneCat, op.sceneQuery)) != 1 {
		t.Fatalf("the 加固 filter leaves %d rows, want 1", len(op.visibleScenes(op.sceneCat, op.sceneQuery)))
	}

	// Select it, then search for something else: the row goes, the definition
	// stays in the right column.
	if err := tt.Click("OpenSSH 加固（单机）"); err != nil {
		t.Fatalf("click the row: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "ssh-hardening" {
		t.Fatalf("sceneSel = %q, want ssh-hardening", a.ops.sceneSel)
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatalf("click the 全部 chip: %v", err)
	}
	tt.Frame()
	op.sceneQuery = "防火墙"
	tt.Frame()
	if !tt.HasText("端口与防火墙放行巡检") {
		t.Fatalf("searching 防火墙 did not keep its pack in the list: %v", tt.Texts())
	}
	if tt.HasText("OpenSSH 与基础主机基线") {
		t.Fatalf("searching 防火墙 kept an unrelated row: %v", tt.Texts())
	}
	if !tt.HasText("参数（args）") {
		t.Fatalf("the selected runbook lost its definition when its row was filtered out: %v", tt.Texts())
	}
	// No match at all: the list says so in its own column.
	op.sceneQuery = "no-such-script-xyz"
	tt.Frame()
	opsLibraryLeftColumn(t, tt, "no match", tr("这个筛选下没有脚本"))
	opsLibraryLeftColumn(t, tt, "no match", tr("换一个分类，或清空搜索再试。"))
}
