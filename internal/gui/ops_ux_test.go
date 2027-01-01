package gui

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
)

// opsUxApp builds one 脚本 pane on prod with canned answers, the way the other
// ops tests do.
func opsUxApp(t *testing.T, build func(a *App, tb *terminalTab)) (*App, *terminalTab) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	if build != nil {
		build(a, tb)
	}
	return a, tb
}

// opsInk fails for every label that is in the tree but paints nothing.
func opsInk(t *testing.T, tt *ui.Tester, where string, labels []string) {
	t.Helper()
	tt.Frame()
	for _, label := range labels {
		r, ok := tt.Find(label)
		if !ok {
			t.Errorf("%s: %q is not in the tree", where, label)
			continue
		}
		if inkIn(tt.Image(), r) == 0 {
			t.Errorf("%s: %q takes %.0fx%.0f at (%.0f,%.0f) but draws no pixel — a blank control (#30)",
				where, label, r.W, r.H, r.X, r.Y)
		}
	}
}

// chromatic reports whether a region paints any colour that is not grey: a
// tint (a role colour washed over the background) does, a plain card does not.
func chromatic(img *image.RGBA, r ui.Rect) bool {
	b := img.Bounds()
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			c := img.RGBAAt(x, y)
			hi, lo := c.R, c.R
			if c.G > hi {
				hi = c.G
			}
			if c.B > hi {
				hi = c.B
			}
			if c.G < lo {
				lo = c.G
			}
			if c.B < lo {
				lo = c.B
			}
			if int(hi)-int(lo) >= 8 {
				return true
			}
		}
	}
	return false
}

// TestOpsControlsAreDrawn is the #30 regression: ButtonBase paints only its
// children and .Label() is just the accessible name, so every button, chip and
// tab used to be an invisible box that still took clicks. Both entries are
// checked: the 脚本库 window and the session's 脚本 pane.
func TestOpsControlsAreDrawn(t *testing.T) {
	t.Run("library", func(t *testing.T) {
		opsHome(t)
		a := opsApp(opsTab())
		stubScript(opsTab(), opsAnswerFacts)
		a.openOps()
		tt := ui.NewTester(a.opsWindowView, 1200, 5200)
		opsInk(t, tt, "library", []string{
			"全部", "合规", "搜索脚本", "新建自定义流程", "新建自定义策略包", "导入 JSON",
			"OpenSSH 与基础主机基线", "还没有选中脚本",
		})
		a.opsSceneToggle("ssh-baseline")
		tt.Frame()
		opsInk(t, tt, "library detail", []string{"导出 JSON", "复制为自定义", "原始 JSON"})
	})

	t.Run("assessment", func(t *testing.T) {
		a, tb := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
			a.scriptCheckup(tb)
		})
		tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
		opsInk(t, tt, "assessment", []string{
			"运行脚本", "用上次采集离线复算", "折叠通过的", "只看失败",
			"FAIL", "查看详情：禁止 root 直接登录", "一键整改：禁止 root 直接登录 → OpenSSH 加固（单机）",
			"导出报告…", "查看事实", "体检趋势",
		})
		if opsExactLabel(tt, "PASS") {
			t.Fatalf("the passing checks are not folded by default: %v", tt.Texts())
		}
		if err := tt.Click("折叠通过的"); err != nil {
			t.Fatalf("click 折叠通过的: %v", err)
		}
		opsInk(t, tt, "assessment unfolded", []string{"PASS"})
		if !opsExactLabel(tt, "PASS") {
			t.Fatalf("the passing checks are still folded after the switch: %v", tt.Texts())
		}
		_ = tb
	})

	t.Run("safe", func(t *testing.T) {
		a, tb := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.scriptChoose(tb, "safe", "ssh_safe_write")
			opsSetField(tb.scriptPane.state(), "path", "/etc/motd")
			opsSetField(tb.scriptPane.state(), "content", "welcome")
			a.scriptSafePlan(tb)
			a.scriptSafeAskReal(tb)
		})
		tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
		opsInk(t, tt, "safe", []string{
			"安全写文件", "ssh_safe_write", "计划（Plan）", "只读预检（guard）",
			"技术细节", "原始输出", "确认执行", "取消",
		})
		if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
			t.Fatalf("the confirm strip does not name the host and the action: %v", tt.Texts())
		}
	})

	t.Run("runbook", func(t *testing.T) {
		a, tb := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.scriptChoose(tb, opsSceneKindRunbook, "ssh-hardening")
		})
		tt := ui.NewTester(scriptViewer(a, tb), 1200, 1400)
		opsInk(t, tt, "runbook", []string{
			"OpenSSH 加固（单机）", "试运行（dry-run）", "真实运行", "查看完整定义",
			"内置·只读", "还没有处置流程运行记录",
		})
	})
}

// The finding list is read by colour first: the verdict is a tinted pill on a
// wash of its own colour, not plain grey text.
func TestOpsFindingBadgesAreTinted(t *testing.T) {
	a, tb := opsUxApp(t, func(a *App, tb *terminalTab) {
		a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
		a.scriptCheckup(tb)
	})
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1600)
	tt.Frame()
	r, ok := tt.Find("FAIL")
	if !ok {
		t.Fatalf("no FAIL verdict in the list: %v", tt.Texts())
	}
	if !chromatic(tt.Image(), r) {
		t.Fatalf("the FAIL verdict at (%.0f,%.0f) %.0fx%.0f is drawn in grey, not its role colour",
			r.X, r.Y, r.W, r.H)
	}
	if ink := inkIn(tt.Image(), r); ink == 0 {
		t.Fatal("the FAIL verdict draws no pixel")
	}
}

// The script picker and 直接做 are controls, not decoration: a click picks the
// script or the wrapper, and the fields are laid out so every label can be
// read.
func TestScriptPickerAndDirectAreClickable(t *testing.T) {
	a, tb, st, _ := scriptTestApp(t, opsAnswerFacts)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	tt.Frame()

	if err := tt.Click("脚本：选择脚本"); err != nil {
		t.Fatalf("open the picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("政策包不存在"); err == nil {
		t.Fatal("clicking a label that does not exist worked")
	}
	if err := tt.Click("端口与防火墙放行巡检"); err != nil {
		t.Fatalf("pick a script: %v", err)
	}
	tt.Frame()
	if st.kind != opsSceneKindPack || st.target != "net-firewall" {
		t.Fatalf("kind=%q target=%q after picking", st.kind, st.target)
	}

	// 直接做: pick a safe wrapper; a second wrapper replaces the first.
	if err := tt.Click("直接做"); err != nil {
		t.Fatalf("open 直接做: %v", err)
	}
	tt.Frame()
	if err := tt.Click("安全服务操作"); err != nil {
		t.Fatalf("click 安全服务操作: %v", err)
	}
	tt.Frame()
	if st.safeSel != "ssh_safe_service" || st.kind != "safe" {
		t.Fatalf("safeSel = %q kind = %q after clicking the wrapper", st.safeSel, st.kind)
	}
	if err := tt.Click("直接做"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("安全删除文件"); err != nil {
		t.Fatalf("click 安全删除文件: %v", err)
	}
	tt.Frame()
	if st.safeSel != "ssh_safe_rm" {
		t.Fatalf("safeSel = %q after clicking another wrapper", st.safeSel)
	}
	if !tt.HasText("ssh_safe_rm") {
		t.Fatalf("the wrapper id is not shown as the subtitle: %v", tt.Texts())
	}
	_ = tb
}

// opsEnsureVisible scrolls the page until label is fully inside the window,
// so a control below the fold can be measured where it is really drawn.
func opsEnsureVisible(t *testing.T, tt *ui.Tester, label string, w, h int) ui.Rect {
	t.Helper()
	for i := 0; i < 60; i++ {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%dx%d: %q is not in the tree: %v", w, h, label, tt.Texts())
		}
		if r.H >= 8 && r.W >= 10 && r.Y >= 0 && r.Y+r.H <= float32(h)+0.5 {
			return r
		}
		delta := r.Y - float32(h)/3
		if delta == 0 {
			delta = 120
		}
		tt.Scroll(float32(w)/2, float32(h)/2, 0, delta)
		tt.Frame()
	}
	r, _ := tt.Find(label)
	t.Fatalf("%dx%d: %q never came fully into view: (%.0f,%.0f) %.0fx%.0f",
		w, h, label, r.X, r.Y, r.W, r.H)
	return r
}

// opsCheckRects asserts every label is on screen, big enough and not squeezed
// away.
func opsCheckRects(t *testing.T, tt *ui.Tester, where string, w, h int, labels []string) map[string]ui.Rect {
	t.Helper()
	tt.Frame()
	rects := map[string]ui.Rect{}
	for _, label := range labels {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%s %dx%d: %q is not in the tree", where, w, h, label)
		}
		if r.W < 10 || r.H < 8 {
			t.Errorf("%s %dx%d: %q is squeezed to %.0fx%.0f", where, w, h, label, r.W, r.H)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
			t.Errorf("%s %dx%d: %q leaves the window: (%.0f,%.0f) %.0fx%.0f",
				where, w, h, label, r.X, r.Y, r.W, r.H)
		}
		rects[label] = r
	}
	return rects
}

// Both window sizes: the library header (title, hint, the three add buttons)
// stays on one row above the chips and the search box, and no control is
// squeezed to nothing.
func TestOpsLibraryLayoutFitsTheWindow(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		opsHome(t)
		a := opsApp(opsTab())
		stubScript(opsTab(), opsAnswerFacts)
		a.openOps()
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		rects := opsCheckRects(t, tt, "library", size.w, size.h, []string{
			"脚本库", "新建自定义流程", "新建自定义策略包", "导入 JSON",
			"全部", "合规", "搜索脚本", "OpenSSH 与基础主机基线",
		})
		// The header buttons stay on one row above the chips.
		title := rects["脚本库"]
		for _, b := range []string{"新建自定义流程", "新建自定义策略包", "导入 JSON"} {
			if d := rects[b].Y - title.Y; d > 12 || d < -12 {
				t.Errorf("%dx%d: %s wrapped off the header row: y=%.0f vs %.0f", size.w, size.h, b, rects[b].Y, title.Y)
			}
			if rects[b].X <= title.X {
				t.Errorf("%dx%d: %s is not right of the title", size.w, size.h, b)
			}
		}
		chips := rects["全部"]
		if chips.Y <= title.Y {
			t.Errorf("%dx%d: the filter chips are not below the header: y=%.0f", size.w, size.h, chips.Y)
		}
	}
}

// Empty states are drawn too: a page with nothing in it still shows its words,
// not a blank card.
func TestOpsEmptyStatesAreDrawn(t *testing.T) {
	a, tb := opsUxApp(t, nil)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 900)
	opsInk(t, tt, "pane empty", []string{
		"选一个脚本，或按「直接做」挑一个",
		"上面选一个脚本执行；「直接做」可以直接挑任意检查包 / 配置档，或一个安全动作。",
	})
	// The library with a search that matches nothing says so.
	tb.scriptPane.state().kind = ""
	a.opsSceneToggle("")
	a.openOps()
	a.ops.sceneQuery = "no-such-script-xyz"
	lt := ui.NewTester(a.opsWindowView, 1200, 900)
	opsInk(t, lt, "library empty", []string{"这个筛选下没有脚本", "换一个分类，或清空搜索再试。"})
}

// The 脚本 pane's badges and empty results stay readable at 900×600: the
// finding list, the trend card and the facts block are all reachable by
// scrolling and never push the confirm strip away.
func TestOpsPaneScrolledPageReachesBelowTheFold(t *testing.T) {
	a, tb := opsUxApp(t, func(a *App, tb *terminalTab) {
		a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
		a.scriptCheckup(tb)
	})
	st := tb.scriptPane.state()
	tt := ui.NewTester(scriptViewer(a, tb), 900, 600)
	tt.Frame()
	before, ok := tt.Find("体检趋势")
	if !ok {
		t.Fatalf("the trend card is missing: %v", tt.Texts())
	}
	tt.Scroll(450, 300, 0, 600)
	tt.Frame()
	after, ok := tt.Find("体检趋势")
	if !ok {
		t.Fatalf("the trend card disappeared after scrolling: %v", tt.Texts())
	}
	if after.Y == before.Y {
		t.Fatalf("the page did not scroll: trend y stayed %.0f", before.Y)
	}
	// The facts block, once opened, is reachable too.
	st.showFacts = true
	tt.Frame()
	tt.Scroll(450, 300, 0, 2000)
	tt.Frame()
	if !tt.HasText("空口令账号 1 个") {
		t.Fatalf("the facts block is not reachable by scrolling: %v", tt.Texts())
	}
	_ = checks.Pass
}
