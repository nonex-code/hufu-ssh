package gui

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

// opsUxApp builds one ops tab with canned answers, the way the ops tests do.
func opsUxApp(t *testing.T, build func(a *App, tb *terminalTab)) (*App, *terminalTab) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	// The window opens on 场景 (issue #37); these tests are about the four
	// kernel tabs beneath it.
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
// sub tab of the ops pane used to be an invisible box that still took clicks.
func TestOpsControlsAreDrawn(t *testing.T) {
	t.Run("checks", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		opsInk(t, tt, "checks", []string{
			// the sub tab strip
			"巡检", "事实", "安全动作", "Runbook",
			// the header action and the two run buttons
			"采集事实", "采集并巡检", "用缓存事实评估",
			// the pack and profile chips
			"ssh-baseline", "配置档 dengbao-l3",
			// a verdict pill and a fact of the summary
			"FAIL", "PASS",
		})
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
		opsInk(t, tt, "facts", []string{"巡检", "采集事实", "ubuntu 24.04", "系统"})
	})

	t.Run("safe", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.ops.tab = opsTabSafe
			a.opsSelectSafe("ssh_safe_write")
			opsSetField(a, "path", "/etc/motd")
			opsSetField(a, "content", "welcome")
			a.opsSafePlan()
			a.opsSafeAskReal()
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		opsInk(t, tt, "safe", []string{
			// the sixteen wrappers as chips, one picked
			"ssh_safe_write", "ssh_safe_rm", "ssh_safe_service",
			// the plan button and the two ways out of the confirm strip
			"Plan（只读 guard）", "确认", "取消",
		})
	})

	t.Run("runbook", func(t *testing.T) {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.ops.tab = opsTabRunbook
			a.opsSelectRunbook("ssh-hardening")
		})
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		opsInk(t, tt, "runbook", []string{
			"ssh-hardening · OpenSSH 加固（单机）", "dry-run", "真实运行",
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

// The sub tabs and the chips are controls, not decoration: a click switches the
// tab and picks the pack or the safe wrapper.
func TestOpsTabsAndChipsAreClickable(t *testing.T) {
	a, _ := opsUxApp(t, nil)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()

	if err := tt.Click("事实"); err != nil {
		t.Fatalf("click the 事实 sub tab: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabFacts {
		t.Fatalf("tab = %q after clicking 事实", a.ops.tab)
	}

	if err := tt.Click("安全动作"); err != nil {
		t.Fatalf("click the 安全动作 sub tab: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabSafe {
		t.Fatalf("tab = %q after clicking 安全动作", a.ops.tab)
	}
	// Clicking a wrapper chip selects it; a second wrapper replaces the first.
	if err := tt.Click("ssh_safe_service"); err != nil {
		t.Fatalf("click ssh_safe_service: %v", err)
	}
	tt.Frame()
	if a.ops.safeSel != "ssh_safe_service" {
		t.Fatalf("safeSel = %q after clicking the chip", a.ops.safeSel)
	}
	if err := tt.Click("ssh_safe_rm"); err != nil {
		t.Fatalf("click ssh_safe_rm: %v", err)
	}
	tt.Frame()
	if a.ops.safeSel != "ssh_safe_rm" {
		t.Fatalf("safeSel = %q after clicking another chip", a.ops.safeSel)
	}

	if err := tt.Click("Runbook"); err != nil {
		t.Fatalf("click the Runbook sub tab: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabRunbook {
		t.Fatalf("tab = %q after clicking Runbook", a.ops.tab)
	}

	if err := tt.Click("巡检"); err != nil {
		t.Fatalf("click the 巡检 sub tab: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabChecks {
		t.Fatalf("tab = %q after clicking 巡检", a.ops.tab)
	}
	if err := tt.Click("ssh-baseline"); err != nil {
		t.Fatalf("click the ssh-baseline chip: %v", err)
	}
	tt.Frame()
	if a.ops.target != "ssh-baseline" || a.ops.targetProfile {
		t.Fatalf("target = %q profile = %v after clicking the pack", a.ops.target, a.ops.targetProfile)
	}
	if err := tt.Click("配置档 dengbao-l3"); err != nil {
		t.Fatalf("click the profile chip: %v", err)
	}
	tt.Frame()
	if a.ops.target != "dengbao-l3" || !a.ops.targetProfile {
		t.Fatalf("target = %q profile = %v after clicking the profile", a.ops.target, a.ops.targetProfile)
	}
}

// Both window sizes: the pane must neither squeeze a control to nothing nor
// push one out of the window (issue #30: 1200×900 and 900×600).
func TestOpsLayoutFitsTheWindow(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) {
			a.opsSelectTarget("ssh-baseline", false)
			a.runChecks(true)
		})
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()
		labels := []string{
			"巡检", "事实", "安全动作", "Runbook",
			"采集事实", "采集并巡检", "用缓存事实评估",
			"ssh-baseline", "配置档 dengbao-l3", "FAIL",
		}
		for _, label := range labels {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: %q is not in the tree", size.w, size.h, label)
			}
			if r.W < 10 || r.H < 8 {
				t.Errorf("%dx%d: %q is squeezed to %.0fx%.0f", size.w, size.h, label, r.W, r.H)
			}
			if r.X < 0 || r.Y < 0 || r.X+r.W > float32(size.w) || r.Y+r.H > float32(size.h) {
				t.Errorf("%dx%d: %q leaves the window: (%.0f,%.0f) %.0fx%.0f",
					size.w, size.h, label, r.X, r.Y, r.W, r.H)
			}
		}
		// The four tabs stay on one row even in the narrow window: their
		// labels are drawn side by side, not stacked or clipped.
		first, _ := tt.Find("巡检")
		last, _ := tt.Find("Runbook")
		dy := last.Y - first.Y
		if last.X <= first.X || dy > 4 || dy < -4 {
			t.Errorf("%dx%d: the sub tabs wrapped: 巡检 at (%.0f,%.0f), Runbook at (%.0f,%.0f)",
				size.w, size.h, first.X, first.Y, last.X, last.Y)
		}
	}
}

// Empty states are drawn too: a tab with nothing in it still shows its words,
// not a blank card.
func TestOpsEmptyStatesAreDrawn(t *testing.T) {
	a, _ := opsUxApp(t, nil)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	opsInk(t, tt, "checks empty", []string{"选择策略包或配置档，然后运行巡检；用缓存事实评估不连接主机。"})

	a.ops.tab = opsTabFacts
	opsInk(t, tt, "facts empty", []string{"还没有这台主机的事实快照"})

	a.ops.tab = opsTabRunbook
	opsInk(t, tt, "runbook empty", []string{"选一个 runbook 预览它的步骤，先跑 dry-run（只跑只读 guard）再决定是否真跑。"})
}

// The scenes tab of the #37 window paints every card: its name, its 「内置」
// badge, its one sentence and its button, at both window sizes, and no card
// leaves the window.
func TestOpsScenesArePainted(t *testing.T) {
	sceneLabels := []string{
		"等保 2.0 三级巡检", "SSH 安全基线巡检", "SSH 安全加固",
		"OpenSSH 升级", "CVE 整改", "账号口令轮换",
		"开始巡检", "打开 Runbook",
	}
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _ := opsUxApp(t, func(a *App, tb *terminalTab) { a.ops.tab = opsTabScenes })
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		opsInk(t, tt, "scenes", append([]string{"场景", "内置场景", "内置"}, sceneLabels...))
		for _, label := range sceneLabels {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: %q is not in the tree", size.w, size.h, label)
			}
			if r.W < 10 || r.H < 8 {
				t.Errorf("%dx%d: %q is squeezed to %.0fx%.0f", size.w, size.h, label, r.W, r.H)
			}
			if r.X < 0 || r.Y < 0 || r.X+r.W > float32(size.w) || r.Y+r.H > float32(size.h) {
				t.Errorf("%dx%d: %q leaves the window: (%.0f,%.0f) %.0fx%.0f",
					size.w, size.h, label, r.X, r.Y, r.W, r.H)
			}
		}
		// The five sub tabs stay on one row with 场景 in front.
		first, _ := tt.Find("场景")
		last, _ := tt.Find("Runbook")
		if dy := last.Y - first.Y; last.X <= first.X || dy > 4 || dy < -4 {
			t.Errorf("%dx%d: the sub tabs wrapped: 场景 at (%.0f,%.0f), Runbook at (%.0f,%.0f)",
				size.w, size.h, first.X, first.Y, last.X, last.Y)
		}
	}
}
