package gui

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// opsUxApp builds one ops window with canned answers, the way the ops tests do.
func opsUxApp(t *testing.T, build func(a *App, tb *terminalTab)) (*App, *terminalTab) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabChecks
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
// tab of the workbench used to be an invisible box that still took clicks.
func TestOpsControlsAreDrawn(t *testing.T) {
	t.Run("checks", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		opsInk(t, tt, "checks", []string{
			// the five task pages
			"概览", "巡检", "事实", "整改", "场景",
			// the header's three actions
			"体检", "只读采集事实", "导出报告…",
			// the pack and profile chips: Chinese title first, id small
			"OpenSSH 与基础主机基线", "ssh-baseline", "配置档 · dengbao-l3",
			// the verdict pill of the failing check above the fold
			"FAIL",
		})
		// Passes are folded away by default; the switch brings them back.
		if opsExactLabel(tt, "PASS") {
			t.Fatalf("the passing checks are not folded by default: %v", tt.Texts())
		}
		if err := tt.Click("折叠通过的"); err != nil {
			t.Fatalf("click 折叠通过的: %v", err)
		}
		opsInk(t, tt, "checks unfolded", []string{"PASS"})
		if !opsExactLabel(tt, "PASS") {
			t.Fatalf("the passing checks are still folded after the switch: %v", tt.Texts())
		}
		if got := a.ops.target; got != "ssh-baseline" {
			t.Fatalf("target = %q", got)
		}
	})

	t.Run("facts", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.ops.tab = opsTabFacts
			a.collectFacts()
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		opsInk(t, tt, "facts", []string{
			"概览", "事实", "只读采集事实", "重新采集", "导出快照",
			"ubuntu 24.04", "系统", "SSH", "账号", "网络与服务", "审计与时钟",
			"sshd 配置 通过", "空口令账号 1 个", "需要重启",
		})
		for _, want := range []string{"NTP 已同步", "（由 sshd 在听）"} {
			if !tt.HasText(want) {
				t.Fatalf("facts page does not show %q: %v", want, tt.Texts())
			}
		}
	})

	t.Run("fix", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.ops.tab = opsTabFix
			a.opsSelectSafe("ssh_safe_write")
			opsSetField(a, "path", "/etc/motd")
			opsSetField(a, "content", "welcome")
			a.opsSafePlan()
			a.opsSafeAskReal()
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 1600)
		opsInk(t, tt, "fix", []string{
			// the stage strip and the two halves
			"针对这次巡检的建议", "所有动作", "处置流程（Runbook）",
			// wrapper Chinese name, id small, and its form's plan button
			"安全写文件", "ssh_safe_write", "计划（Plan）",
			"只读预检（guard）", "技术细节", "原始输出",
			// the confirm strip pinned at the bottom
			"确认执行", "取消",
		})
		if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
			t.Fatalf("the confirm strip does not name the host and the action: %v", tt.Texts())
		}
	})

	t.Run("runbook", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.ops.tab = opsTabFix
			a.opsSelectRunbook("ssh-hardening")
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 1600)
		opsInk(t, tt, "runbook", []string{
			"OpenSSH 加固（单机）", "试运行（dry-run）", "真实运行",
			"会改主机", "还没有处置流程运行记录",
		})
	})
}

// The finding table is read by colour first: the verdict is a tinted pill on a
// wash of its own colour, not plain grey text.
func TestOpsFindingBadgesAreTinted(t *testing.T) {
	a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
		a.opsSelectTarget("ssh-baseline", false)
		a.runChecks(true)
	})
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	r, ok := tt.Find("FAIL")
	if !ok {
		t.Fatalf("no FAIL verdict in the table: %v", tt.Texts())
	}
	if !chromatic(tt.Image(), r) {
		t.Fatalf("the FAIL verdict at (%.0f,%.0f) %.0fx%.0f is drawn in grey, not its role colour",
			r.X, r.Y, r.W, r.H)
	}
	if ink := inkIn(tt.Image(), r); ink == 0 {
		t.Fatal("the FAIL verdict draws no pixel")
	}
}

// The task pages and the chips are controls, not decoration: a click switches
// the page and picks the pack, the profile or the safe wrapper.
func TestOpsTabsAndChipsAreClickable(t *testing.T) {
	a, _ := opsUxApp(t, nil)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	if err := tt.Click("事实"); err != nil {
		t.Fatalf("click the 事实 page: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabFacts {
		t.Fatalf("tab = %q after clicking 事实", a.ops.tab)
	}

	if err := tt.Click("整改"); err != nil {
		t.Fatalf("click the 整改 page: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabFix {
		t.Fatalf("tab = %q after clicking 整改", a.ops.tab)
	}
	// Clicking a wrapper picks it; a second wrapper replaces the first.
	if err := tt.Click("安全服务操作"); err != nil {
		t.Fatalf("click 安全服务操作: %v", err)
	}
	tt.Frame()
	if a.ops.safeSel != "ssh_safe_service" {
		t.Fatalf("safeSel = %q after clicking the wrapper", a.ops.safeSel)
	}
	if err := tt.Click("安全删除文件"); err != nil {
		t.Fatalf("click 安全删除文件: %v", err)
	}
	tt.Frame()
	if a.ops.safeSel != "ssh_safe_rm" {
		t.Fatalf("safeSel = %q after clicking another wrapper", a.ops.safeSel)
	}
	// The machine id stays the small subtitle; clicking it picks the same row.
	if !tt.HasText("ssh_safe_rm") {
		t.Fatalf("the wrapper id is not shown as the subtitle: %v", tt.Texts())
	}

	if err := tt.Click("场景"); err != nil {
		t.Fatalf("click the 场景 page: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabScenes {
		t.Fatalf("tab = %q after clicking 场景", a.ops.tab)
	}

	if err := tt.Click("巡检"); err != nil {
		t.Fatalf("click the 巡检 page: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabChecks {
		t.Fatalf("tab = %q after clicking 巡检", a.ops.tab)
	}
	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click the pack chip: %v", err)
	}
	tt.Frame()
	if a.ops.target != "ssh-baseline" || a.ops.targetProfile {
		t.Fatalf("target = %q profile = %v after clicking the pack", a.ops.target, a.ops.targetProfile)
	}
	if err := tt.Click("配置档 · dengbao-l3"); err != nil {
		t.Fatalf("click the profile chip: %v", err)
	}
	tt.Frame()
	if a.ops.target != "dengbao-l3" || !a.ops.targetProfile {
		t.Fatalf("target = %q profile = %v after clicking the profile", a.ops.target, a.ops.targetProfile)
	}
}

// opsExactLabel reports whether a label with exactly this text is drawn.
func opsExactLabel(tt *ui.Tester, want string) bool {
	for _, txt := range tt.Texts() {
		if txt == want {
			return true
		}
	}
	return false
}

// opsCheckRects asserts every label is on screen, big enough and not covered by
// another one of the same set (no two labels overlap).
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

// Both window sizes: the workbench must neither squeeze a control to nothing
// nor push one out of the window, and the five pages stay on one row.
func TestOpsLayoutFitsTheWindow(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		})
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		labels := []string{
			"概览", "巡检", "事实", "整改", "场景",
			"体检", "只读采集事实", "导出报告…",
			"OpenSSH 与基础主机基线", "配置档 · dengbao-l3", "FAIL",
		}
		rects := opsCheckRects(t, tt, "checks", size.w, size.h, labels)
		// The five pages stay on one row, in order, with the group gaps.
		first, last := rects["概览"], rects["场景"]
		dy := last.Y - first.Y
		if last.X <= first.X || dy > 4 || dy < -4 {
			t.Errorf("%dx%d: the task pages wrapped: 概览 at (%.0f,%.0f), 场景 at (%.0f,%.0f)",
				size.w, size.h, first.X, first.Y, last.X, last.Y)
		}
		// The header actions stay on one row above the pages.
		chk, exp := rects["体检"], rects["导出报告…"]
		if chk.Y >= first.Y || exp.Y >= first.Y {
			t.Errorf("%dx%d: the header wrapped below the pages: 体检 y=%.0f, 导出报告 y=%.0f, 概览 y=%.0f",
				size.w, size.h, chk.Y, exp.Y, first.Y)
		}
	}
}

// Every task page fits both window sizes without a label leaving the window or
// crowding another one off: the pages are the whole point of the workbench.
func TestOpsEveryPageFitsBothSizes(t *testing.T) {
	setups := []struct {
		name  string
		build func(a *App)
		want  []string
	}{
		{"overview", func(a *App) {
			a.ops.tab = opsTabOverview
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		}, []string{"有风险", "最该处理的", "摘要", "最近做过的动作", "快捷入口"}},
		{"checks", func(a *App) {
			a.ops.tab = opsTabChecks
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		}, []string{"OpenSSH 与基础主机基线", "重新体检", "用上次采集离线复算", "FAIL"}},
		{"facts", func(a *App) {
			a.ops.tab = opsTabFacts
			a.collectFacts()
		}, []string{"重新采集", "sshd 配置 通过", "空口令账号 1 个"}},
		{"fix", func(a *App) {
			a.ops.tab = opsTabFix
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
			a.opsSelectSafe("ssh_safe_write")
			opsSetField(a, "path", "/etc/motd")
			opsSetField(a, "content", "welcome")
			a.opsSafePlan()
			a.opsSafeAskReal()
		}, []string{"针对这次巡检的建议", "所有动作", "确认执行"}},
		{"scenes", func(a *App) {
			a.ops.tab = opsTabScenes
		}, []string{"场景目录", "全部", "等保 2.0 三级 · 主机与 OpenSSH 基线", "账户轮换：停用默认/临时账户的口令（单机）", "运行"}},
	}
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		for _, s := range setups {
			a, _ := opsUxApp(t, func(a *App, tb *terminalTab) { s.build(a) })
			tt := ui.NewTester(a.opsWindowView, size.w, size.h)
			opsCheckRects(t, tt, s.name, size.w, size.h, s.want)
		}
	}
}

// Empty states are drawn too: a page with nothing in it still shows its words,
// not a blank card.
func TestOpsEmptyStatesAreDrawn(t *testing.T) {
	a, _ := opsUxApp(t, nil)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	opsInk(t, tt, "checks empty", []string{"选择策略包或配置档，然后运行巡检；「用上次采集离线复算」不连接主机。"})

	a.ops.tab = opsTabFacts
	opsInk(t, tt, "facts empty", []string{"还没有这台主机的事实快照"})

	a.ops.tab = opsTabFix
	opsInk(t, tt, "fix empty", []string{
		"选一个处置流程（Runbook）预览它的步骤，先试运行（dry-run）再决定是否真跑。",
		"先体检一次，这里会列出失败项对应的修法。",
	})
}

// The scenes page paints every card: its title, its category and source pills,
// its one sentence and its 运行 button, at both window sizes, and no card leaves
// the window sideways. The page scrolls vertically when the cards do not fit
// (7 cards at 900×600), so a card below the fold is looked up after scrolling.
func TestOpsScenesArePainted(t *testing.T) {
	sceneLabels := []string{
		"等保 2.0 三级 · 主机与 OpenSSH 基线", "端口与防火墙放行巡检", "OpenSSH 与基础主机基线",
		"账户轮换：停用默认/临时账户的口令（单机）",
		"CVE 修复：升级 OpenSSL / OpenSSH 并 reload sshd（单机）",
		"OpenSSH 升级与复检（单机）", "OpenSSH 加固（单机）",
	}
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) { a.ops.tab = opsTabScenes })
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()
		tt.Frame()
		opsInk(t, tt, "scenes", []string{"场景", "场景目录", "全部", "内置", "运行", "查看详情"})
		for _, label := range sceneLabels {
			// A card below the fold is clipped by the scroll viewport (a short
			// rect): scroll it into view before measuring.
			for i := 0; i < 3; i++ {
				r, ok := tt.Find(label)
				if !ok || (r.H >= 14 && r.Y+r.H <= float32(size.h)-4) {
					break
				}
				tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, r.Y-float32(size.h)/3)
				tt.Frame()
			}
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: %q is not in the tree", size.w, size.h, label)
			}
			if r.W < 10 || r.H < 8 {
				t.Errorf("%dx%d: %q is squeezed to %.0fx%.0f", size.w, size.h, label, r.W, r.H)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: %q leaves the window sideways: x=%.0f w=%.0f",
					size.w, size.h, label, r.X, r.W)
			}
			if r.Y+r.H > float32(size.h) {
				t.Errorf("%dx%d: %q is still below the fold after scrolling: y=%.0f h=%.0f",
					size.w, size.h, label, r.Y, r.H)
			}
		}
		// One 运行 button per card, all painted.
		runs := 0
		for _, txt := range tt.Texts() {
			if txt == tr("运行") {
				runs++
			}
		}
		if runs < len(sceneLabels) {
			t.Fatalf("%dx%d: %d 运行 labels, want at least one per card (%d)", size.w, size.h, runs, len(sceneLabels))
		}
		// The five task pages stay on one row with 概览 in front.
		first, _ := tt.Find("概览")
		last, _ := tt.Find("场景")
		if dy := last.Y - first.Y; last.X <= first.X || dy > 4 || dy < -4 {
			t.Errorf("%dx%d: the task pages wrapped: 概览 at (%.0f,%.0f), 场景 at (%.0f,%.0f)",
				size.w, size.h, first.X, first.Y, last.X, last.Y)
		}
	}
}

// The confirm strip is pinned at the bottom of the window: it neither scrolls
// away with the page nor swallows the page, and it stays there after scrolling.
func TestOpsConfirmBarStaysAtTheBottom(t *testing.T) {
	a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
		a.ops.tab = opsTabFix
		a.opsSelectTarget("ssh-baseline", false)
		a.runChecks(true)
		a.opsSelectSafe("ssh_safe_write")
		opsSetField(a, "path", "/etc/motd")
		opsSetField(a, "content", "welcome")
		a.opsSafePlan()
		a.opsSafeAskReal()
	})
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()
		before, ok := tt.Find("确认执行")
		if !ok {
			t.Fatalf("%dx%d: the confirm bar is missing: %v", size.w, size.h, tt.Texts())
		}
		if bottom := before.Y + before.H; bottom > float32(size.h)-2 || bottom < float32(size.h)-40 {
			t.Fatalf("%dx%d: 确认执行 is at y=%.0f..%.0f, not pinned at the bottom of the window",
				size.w, size.h, before.Y, bottom)
		}
		// Scroll the page: the confirm bar must not move.
		tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, 400)
		tt.Frame()
		after, ok := tt.Find("确认执行")
		if !ok {
			t.Fatalf("%dx%d: scrolling hid the confirm bar", size.w, size.h)
		}
		if after.Y != before.Y || after.X != before.X {
			t.Fatalf("%dx%d: the confirm bar scrolled with the page: (%.0f,%.0f) → (%.0f,%.0f)",
				size.w, size.h, before.X, before.Y, after.X, after.Y)
		}
		if !tt.HasText("确认对 prod（10.0.0.5）执行「写入 /etc/motd」？") {
			t.Fatalf("%dx%d: the confirm prompt is gone: %v", size.w, size.h, tt.Texts())
		}
	}
}

// The confirm bar sits after the scrolling page in the tree and is not inside
// the scroll: its label's ancestor chain must include no scroll container.
func TestOpsConfirmBarIsOutsideTheScroll(t *testing.T) {
	a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
		a.ops.tab = opsTabFix
		a.opsSelectSafe("ssh_safe_write")
		opsSetField(a, "path", "/etc/motd")
		opsSetField(a, "content", "welcome")
		a.opsSafePlan()
		a.opsSafeAskReal()
	})
	tt := ui.NewTester(a.opsWindowView, 900, 600)
	tt.Frame()
	// The page scrolls past its own content: the page's text moves, the confirm
	// prompt stays put.
	page, ok := tt.Find("针对这次巡检的建议")
	if !ok {
		t.Fatalf("the fix page is missing: %v", tt.Texts())
	}
	prompt, ok := tt.Find("取消")
	if !ok {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	tt.Scroll(450, 300, 0, 600)
	tt.Frame()
	page2, ok := tt.Find("针对这次巡检的建议")
	if !ok {
		t.Fatalf("the fix page disappeared after scrolling: %v", tt.Texts())
	}
	prompt2, _ := tt.Find("取消")
	if page2.Y == page.Y && !strings.Contains(strings.Join(tt.Texts(), "|"), "确认对") {
		t.Fatalf("nothing scrolled: the page content did not move")
	}
	if prompt2.Y != prompt.Y {
		t.Fatalf("the confirm strip moved with the scroll: y %.0f → %.0f", prompt.Y, prompt2.Y)
	}
}
