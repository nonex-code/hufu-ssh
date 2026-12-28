package gui

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// ── layout helpers ──────────────────────────────────────────────────────────

// systemPaneLayoutProblems renders nothing itself: it reads the last frame and
// reports every way the 系统 pane breaks the layout contract at this window
// size — a label that sticks out of the window, a visible label drawn over
// another one. Only the pane is looked at (the session toolbar and tab strip
// above it belong to other files); the pane starts at its header title.
func systemPaneLayoutProblems(tt *ui.Tester, host string, w, h int) []string {
	title, ok := tt.Find(tr("系统 · ") + host)
	if !ok {
		return []string{"the pane header title (系统 · " + host + ") is missing"}
	}
	top := title.Y - 8
	type box struct {
		text string
		r    ui.Rect
	}
	seen := map[string]bool{}
	var vis []box
	var out []string
	for _, txt := range tt.Texts() {
		if seen[txt] {
			continue
		}
		seen[txt] = true
		r, ok := tt.Find(txt)
		if !ok || r.Y < top {
			continue
		}
		if r.W <= 1 || r.H <= 1 {
			continue // clipped by the page scroll: not drawn
		}
		vis = append(vis, box{txt, r})
		if r.X < -0.5 || r.X+r.W > float32(w)+0.5 || r.Y+r.H > float32(h)+0.5 {
			out = append(out, fmt.Sprintf("%q at %.0f..%.0f x %.0f..%.0f is outside the %dx%d window",
				txt, r.X, r.X+r.W, r.Y, r.Y+r.H, w, h))
		}
	}
	for i := 0; i < len(vis); i++ {
		for j := i + 1; j < len(vis); j++ {
			a, b := vis[i].r, vis[j].r
			ox := minF(a.X+a.W, b.X+b.W) - maxF(a.X, b.X)
			oy := minF(a.Y+a.H, b.Y+b.H) - maxF(a.Y, b.Y)
			if ox > 1 && oy > 1 {
				out = append(out, fmt.Sprintf("%q at %.0f,%.0f overlaps %q at %.0f,%.0f by %.0fx%.0f",
					vis[i].text, a.X, a.Y, vis[j].text, b.X, b.Y, ox, oy))
			}
		}
	}
	return out
}

func minF(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func maxF(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// systemVisible reports whether the text is on screen and big enough to be a
// real control, not a sliver clipped by the page scroll.
func systemVisible(tt *ui.Tester, text string) bool {
	r, ok := tt.Find(text)
	return ok && r.W > 1 && r.H > 1
}

// systemScrollPage wheels the page down until the text is visible or the wheel
// stops moving anything.
func systemScrollPage(t *testing.T, tt *ui.Tester, text string) bool {
	t.Helper()
	for i := 0; i < 12; i++ {
		if systemVisible(tt, text) {
			return true
		}
		before, ok := tt.Find(text)
		tt.Wheel(450, 400, 0, 240)
		tt.Advance(2e9)
		tt.Frame()
		after, ok2 := tt.Find(text)
		if ok && ok2 && before.Y == after.Y {
			break
		}
	}
	return systemVisible(tt, text)
}

// ── fixtures ────────────────────────────────────────────────────────────────

func systemScheduleApp(t *testing.T) (*App, *terminalTab) {
	t.Helper()
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, _ := schedRig(t, h)
	a.showSystem(tb)
	return a, tb
}

func systemFirewallApp(t *testing.T) (*App, *terminalTab, *fwTestRec) {
	t.Helper()
	tb := fwTestTab()
	rec := fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	a := fwTestOpen(tb)
	return a, tb, rec
}

func systemServicesApp(t *testing.T) (*App, *terminalTab) {
	t.Helper()
	tb, a, _ := svcApp(t, svcFakeRun(t))
	return a, tb
}

// ── layout at the narrow window ─────────────────────────────────────────────

// At 900×600 — the narrow window this repository supports — every sub view of
// the 系统 pane stays inside the window with nothing drawn over anything else.
// The pane header, the switch and the controls of the first card are what a
// short window can show; the rest is below the fold and reached by scrolling.
func TestSystemPaneFitsNarrowWindow(t *testing.T) {
	t.Run("schedule", func(t *testing.T) {
		a, _ := systemScheduleApp(t)
		for _, size := range [][2]int{{1200, 900}, {900, 600}} {
			tt := ui.NewTester(a.view, size[0], size[1])
			tt.Frame()
			for _, problem := range systemPaneLayoutProblems(tt, "prod", size[0], size[1]) {
				t.Errorf("%dx%d: %s", size[0], size[1], problem)
			}
			for _, key := range []string{tr("刷新"), tr("定时任务"), tr("防火墙"), tr("服务"), tr("用户 crontab"), tr("生成写入计划")} {
				if !systemVisible(tt, key) {
					t.Errorf("%dx%d: the key control %q is not visible: %v", size[0], size[1], key, tt.Texts())
				}
			}
		}
	})

	t.Run("firewall", func(t *testing.T) {
		a, _, _ := systemFirewallApp(t)
		for _, size := range [][2]int{{1200, 900}, {900, 600}} {
			tt := ui.NewTester(a.view, size[0], size[1])
			tt.Frame()
			for _, problem := range systemPaneLayoutProblems(tt, "prod", size[0], size[1]) {
				t.Errorf("%dx%d: %s", size[0], size[1], problem)
			}
			for _, key := range []string{tr("刷新"), tr("防火墙"), tr("防火墙工具"), "firewalld · 在跑"} {
				if !systemVisible(tt, key) {
					t.Errorf("%dx%d: the key control %q is not visible: %v", size[0], size[1], key, tt.Texts())
				}
			}
		}
	})

	t.Run("services", func(t *testing.T) {
		a, _ := systemServicesApp(t)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if err := tt.Click("nginx.service"); err != nil {
			t.Fatalf("click nginx.service: %v", err)
		}
		tt.Frame()
		for _, size := range [][2]int{{1200, 900}, {900, 600}} {
			tt := ui.NewTester(a.view, size[0], size[1])
			tt.Frame()
			for _, problem := range systemPaneLayoutProblems(tt, "prod", size[0], size[1]) {
				t.Errorf("%dx%d: %s", size[0], size[1], problem)
			}
			for _, key := range []string{tr("刷新"), tr("服务"), tr("筛选服务"), "nginx.service", "ssh.service"} {
				if !systemVisible(tt, key) {
					t.Errorf("%dx%d: the key control %q is not visible: %v", size[0], size[1], key, tt.Texts())
				}
			}
		}
	})
}

// A page longer than the window is reached by scrolling it, not by squeezing
// its cards: at 900×600 the timers table of 定时任务 and the journal of 服务 sit
// below the fold and come into view.
func TestSystemPaneScrolledPageReachesBelowTheFold(t *testing.T) {
	t.Run("schedule", func(t *testing.T) {
		a, _ := systemScheduleApp(t)
		tt := ui.NewTester(a.view, 900, 600)
		tt.Frame()
		if !systemScrollPage(t, tt, "logrotate.timer") {
			t.Fatalf("the timers table never came into view by scrolling: %v", tt.Texts())
		}
		// The armed state's strip is pinned, so it is in view whatever the
		// page is scrolled to.
		if err := tt.Click("logrotate.timer"); err != nil {
			t.Fatalf("click the scrolled-up timer: %v", err)
		}
		tt.Frame()
		if !systemScrollPage(t, tt, tr("启动")) {
			t.Fatalf("the timer's action card never came into view: %v", tt.Texts())
		}
		if err := tt.Click(tr("启动")); err != nil {
			t.Fatalf("click 启动: %v", err)
		}
		tt.Frame()
		for _, key := range []string{tr("确认"), tr("取消")} {
			if !systemVisible(tt, key) {
				t.Fatalf("the pinned confirmation strip lost %q while the page is scrolled: %v", key, tt.Texts())
			}
		}
	})

	t.Run("services", func(t *testing.T) {
		a, _ := systemServicesApp(t)
		tt := ui.NewTester(a.view, 900, 600)
		tt.Frame()
		if err := tt.Click("nginx.service"); err != nil {
			t.Fatalf("click nginx.service: %v", err)
		}
		tt.Frame()
		// The journal is behind the panel's 日志 button now; both sit below
		// the fold at 900x600 and come into view by scrolling the page.
		if !systemScrollPage(t, tt, tr("日志")) {
			t.Fatalf("the panel's 日志 button never came into view by scrolling: %v", tt.Texts())
		}
		if err := tt.Click(tr("日志")); err != nil {
			t.Fatalf("click 日志: %v", err)
		}
		tt.Frame()
		if !systemScrollPage(t, tt, tr("日志 · ")+"nginx.service") {
			t.Fatalf("the journal block never came into view by scrolling: %v", tt.Texts())
		}
		if !systemScrollPage(t, tt, "May 02 09:00:01 prod nginx[1234]: bind() to 0.0.0.0:80 failed") {
			t.Fatalf("the journal lines never came into view: %v", tt.Texts())
		}
	})
}

// ── information hierarchy ───────────────────────────────────────────────────

// Each sub view states the same thing in the same place: the pane header
// carries one line of summary, and the sub view's first card no longer repeats
// it (the firewall's "当前生效的" moved up from its probe card).
func TestSystemPaneHeaderSummary(t *testing.T) {
	t.Run("schedule", func(t *testing.T) {
		a, _ := systemScheduleApp(t)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if want := fmt.Sprintf("crontab %d 条 · timers %d 个", 3, 2); !tt.HasText(want) {
			t.Fatalf("the 定时任务 header summary is missing (%q): %v", want, tt.Texts())
		}
	})

	t.Run("firewall", func(t *testing.T) {
		a, _, _ := systemFirewallApp(t)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if !tt.HasText("当前生效的：firewalld") {
			t.Fatalf("the 防火墙 header summary is missing: %v", tt.Texts())
		}
		// Said once, in the header: the probe card below does not repeat it.
		if n := countLabel(tt, "当前生效的：firewalld"); n != 1 {
			t.Fatalf("当前生效的：firewalld appears %d times, want once: %v", n, tt.Texts())
		}
	})

	t.Run("services", func(t *testing.T) {
		a, _ := systemServicesApp(t)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if !tt.HasText("共 3 个服务 · 失败 1 个") {
			t.Fatalf("the 服务 header summary is missing: %v", tt.Texts())
		}
		// The summary follows the list: filtering the table does not lie
		// about how many units the host has.
		st := a.tabs[0].systemPane.serviceState()
		st.filter = "nope"
		tt.Frame()
		if !tt.HasText("共 3 个服务 · 失败 1 个") {
			t.Fatalf("the summary followed the filter: %v", tt.Texts())
		}
	})

	// The header marker is the only 读取中…: the sub view's cards no longer
	// repeat it beside their own titles.
	t.Run("one-busy-marker", func(t *testing.T) {
		a, tb := systemScheduleApp(t)
		st := tb.systemPane.scheduleState()
		st.crontabBusy = true
		tb.systemPane.busy = true
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if n := countLabel(tt, tr("读取中…")); n != 1 {
			t.Fatalf("读取中… appears %d times, want once in the pane header: %v", n, tt.Texts())
		}
		st.crontabBusy = false
	})
}

// ── the shared confirmation strip ───────────────────────────────────────────

// The strip belongs to the pane: whichever sub view is on screen, the exact
// command, 确认 and 取消 sit at the bottom of the page in the same place, and
// switching the tab shows only that tab's own armed change.
func TestSystemPaneConfirmStripIsPinnedAndShared(t *testing.T) {
	a, tb := systemScheduleApp(t)
	st := tb.systemPane.scheduleState()
	st.minute, st.hour, st.dom, st.month, st.dow, st.command = "30", "2", "15", "6", "1", "echo hi"
	a.scheduleAskAdd(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	strip, ok := tt.Find("写入整份 crontab · 新增条目")
	if !ok {
		t.Fatalf("the write confirmation is not on the page: %v", tt.Texts())
	}
	// It is at the bottom: under the crontab card and under the write plan.
	plan, ok := tt.Find(tr("将写入的 crontab"))
	if !ok || strip.Y <= plan.Y {
		t.Fatalf("the confirmation strip (y %.0f) is not below the plan (y %.0f)", strip.Y, plan.Y)
	}
	for _, key := range []string{tr("将执行：") + st.pendingCmd, tr("确认"), tr("取消")} {
		if !tt.HasText(key) {
			t.Fatalf("the strip is missing %q: %v", key, tt.Texts())
		}
	}
	// The plan card no longer draws a second strip of its own: one title, one
	// 确认 button (a button reports its label twice: name and drawn text).
	if n := countLabel(tt, "写入整份 crontab · 新增条目"); n != 1 {
		t.Fatalf("the write strip's title appears %d times, want one strip: %v", n, tt.Texts())
	}
	if n := countLabel(tt, tr("确认")); n != 2 {
		t.Fatalf("确认 appears %d times, want exactly one button: %v", n, tt.Texts())
	}

	// Switching to 服务 hides the 定时任务 strip (it would confirm the wrong
	// thing) and keeps it armed for when the operator comes back.
	if err := tt.Click(tr("服务")); err != nil {
		t.Fatalf("click 服务: %v", err)
	}
	tt.Frame()
	if tt.HasText(tr("将执行：") + st.pendingCmd) {
		t.Fatalf("the 定时任务 strip is drawn over the 服务 sub view: %v", tt.Texts())
	}
	if st.pendingCmd == "" {
		t.Fatal("switching tabs dropped the armed write")
	}
	if err := tt.Click(tr("定时任务")); err != nil {
		t.Fatalf("click 定时任务: %v", err)
	}
	tt.Frame()
	if !tt.HasText(tr("将执行：") + st.pendingCmd) {
		t.Fatalf("coming back to 定时任务 lost its strip: %v", tt.Texts())
	}

	// Esc drops it, the way 取消 does.
	if err := tt.Click(tr("删除")); err == nil {
		tt.Frame() // focus is now inside the pane
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.pendingCmd != "" || tt.HasText(tr("将执行：")+st.pendingCmd) {
		t.Fatalf("Esc left the write armed: cmd %q texts %v", st.pendingCmd, tt.Texts())
	}
}

// Esc only means 取消 while something is armed: with nothing on the strip, a
// key pressed in the pane cancels nothing.
func TestSystemPaneEscWithNothingArmedIsInert(t *testing.T) {
	a, tb := systemScheduleApp(t)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("定时任务的命令"); err != nil {
		t.Fatalf("focus the command field: %v", err)
	}
	tt.Frame()
	tt.Type("echo hi")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	st := tb.systemPane.scheduleState()
	if st.command != "echo hi" {
		t.Fatalf("Esc cleared the form: command = %q", st.command)
	}
}

// Enter in the command field is the same as clicking 生成写入计划: it validates
// the form and arms the plan, and sends nothing.
func TestSystemPaneEnterBuildsThePlan(t *testing.T) {
	a, tb := systemScheduleApp(t)
	st := tb.systemPane.scheduleState()
	st.minute, st.hour, st.dom, st.month, st.dow = "30", "2", "15", "6", "1"

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click(tr("定时任务的命令")); err != nil {
		t.Fatalf("focus the command field: %v", err)
	}
	tt.Frame()
	tt.Type("echo hi")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if st.formErr != "" || st.pendingCmd == "" {
		t.Fatalf("Enter did not build the plan: err %q pending %q", st.formErr, st.pendingCmd)
	}
	// The plan is only a plan: the confirmation is still on the strip.
	if !tt.HasText(tr("将执行：") + st.pendingCmd) {
		t.Fatalf("the strip is missing after Enter: %v", tt.Texts())
	}
	if !strings.Contains(st.pendingText, "30 2 15 6 1 echo hi") {
		t.Fatalf("pending text = %q", st.pendingText)
	}
}

// While a write is on its way the strip says so and offers no second 确认: the
// command cannot be sent twice by a double click.
func TestSystemPaneConfirmInFlightIsNotClickable(t *testing.T) {
	a, tb := systemScheduleApp(t)
	st := tb.systemPane.scheduleState()
	st.minute, st.hour, st.dom, st.month, st.dow, st.command = "30", "2", "15", "6", "1", "echo hi"
	a.scheduleAskAdd(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !systemVisible(tt, tr("确认")) {
		t.Fatalf("the armed strip offers no 确认: %v", tt.Texts())
	}
	// The write is in flight (the state the async path shows before the
	// answer lands).
	st.writeBusy = true
	tb.systemPane.scheduleBusy(st)
	tt.Frame()
	if n := countLabel(tt, tr("确认")); n != 0 {
		t.Fatalf("a write in flight still shows %d 确认 buttons: %v", n, tt.Texts())
	}
	if !systemVisible(tt, tr("执行中…")) {
		t.Fatalf("the strip does not say 执行中…: %v", tt.Texts())
	}
	if !systemVisible(tt, tr("取消")) {
		t.Fatalf("取消 vanished while the write is in flight: %v", tt.Texts())
	}
	// Clicking the in-flight label sends nothing and changes nothing.
	if err := tt.Click(tr("执行中…")); err != nil {
		t.Fatalf("click 执行中…: %v", err)
	}
	tt.Frame()
	if st.pendingCmd == "" {
		t.Fatal("the in-flight click dropped the armed write")
	}
	if len(st.pendingCmd) == 0 || st.writeErr != "" {
		t.Fatalf("the in-flight click touched the write: err %q", st.writeErr)
	}
}

// ── action grading ──────────────────────────────────────────────────────────

// Destructive actions are graded apart from ordinary ones: the pure decision
// says which is which, and the strip draws the destructive 确认 in the danger
// colour instead of the accent.
func TestSystemPaneConfirmGradesDestructiveActions(t *testing.T) {
	// The decision.
	for _, action := range []string{"start", "enable"} {
		if scheduleTimerDanger(action) {
			t.Errorf("timer %s is not destructive", action)
		}
	}
	for _, action := range []string{"stop", "disable"} {
		if !scheduleTimerDanger(action) {
			t.Errorf("timer %s must be graded destructive", action)
		}
	}
	for _, verb := range systemd.Verbs {
		want := verb == systemd.Stop || verb == systemd.Disable
		if got := serviceVerbDanger(verb); got != want {
			t.Errorf("serviceVerbDanger(%s) = %v, want %v", verb, got, want)
		}
	}

	// The rendering: the same button in the same card, one ordinary action and
	// one destructive, must not be painted the same.
	a, tb := systemScheduleApp(t)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click logrotate.timer: %v", err)
	}
	tt.Frame()

	paint := func(button string) string {
		tt.Frame()
		r, ok := tt.Find(button)
		if !ok {
			t.Fatalf("%q is missing: %v", button, tt.Texts())
		}
		img := tt.Image()
		// A pixel inside the button's fill, left of its label.
		x, y := int(r.X+5), int(r.Y+r.H/2)
		c := img.RGBAAt(x, y)
		return fmt.Sprintf("%d,%d,%d", c.R, c.G, c.B)
	}

	if err := tt.Click(tr("启动")); err != nil {
		t.Fatalf("click 启动: %v", err)
	}
	tt.Frame()
	ordinary := paint(tr("确认"))
	st := tb.systemPane.scheduleState()
	a.scheduleCancelTimer(tb)
	tt.Frame()

	if err := tt.Click(tr("停止")); err != nil {
		t.Fatalf("click 停止: %v", err)
	}
	tt.Frame()
	destructive := paint(tr("确认"))
	if st.timerAction != "stop" {
		t.Fatalf("timerAction = %q, want stop", st.timerAction)
	}
	if ordinary == destructive {
		t.Fatalf("the destructive 确认 is painted like the ordinary one (%s vs %s)", destructive, ordinary)
	}
}

// The firewall change is always destructive: it rewrites the host's rules.
func TestSystemFirewallConfirmIsGradedDestructive(t *testing.T) {
	a, tb, rec := systemFirewallApp(t)
	fw := tb.systemPane.firewallState()
	fw.port = "8080"
	a.systemFirewallPlan(tb)
	fw.confirm = true
	bars := a.systemConfirms(tb)
	if len(bars) != 1 || !bars[0].danger {
		t.Fatalf("firewall confirms = %+v, want one destructive bar", bars)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText(tr("将执行：") + fw.plan.Script()) {
		t.Fatalf("the firewall strip is missing its command: %v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("arming wrote to the host: %v", rec.wrote)
	}
}

// ── long names ──────────────────────────────────────────────────────────────

// A long host name, unit name or command ends in an ellipsis instead of
// pushing the controls off the card.
func TestSystemPaneLongNamesStayInsideTheCard(t *testing.T) {
	tb := fwTestTab()
	tb.host = "a-very-long-host-name-that-goes-on-and-on.example.internal.company.net"
	fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	a := fwTestOpen(tb)
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()
	for _, problem := range systemPaneLayoutProblems(tt, tb.host, 900, 600) {
		t.Errorf("long host at 900x600: %s", problem)
	}
	ref, ok := tt.Find(tr("刷新"))
	if !ok || ref.X+ref.W > 900 {
		t.Fatalf("刷新 was pushed out by the long host name: %+v ok=%v", ref, ok)
	}
	if !tt.HasText(tr("当前生效的：") + "firewalld") {
		t.Fatalf("the summary was dropped by the long host name: %v", tt.Texts())
	}
	if err := tt.Click(tr("刷新")); err != nil {
		t.Fatalf("click 刷新 beside the long host name: %v", err)
	}

	// A timer unit name longer than its column stays in its column.
	long := "a-really-really-long-timer-unit-name-that-overflows.timer"
	h := &schedHost{
		installed: schedCrontabSample,
		timers: "Mon 2024-06-03 06:00:00 UTC 5h 12min Mon 2024-06-03 00:00:00 UTC 42min ago " +
			long + " " + strings.TrimSuffix(long, ".timer") + ".service\n",
	}
	a2, tb2, _ := schedRig(t, h)
	a2.showSystem(tb2)
	tt2 := ui.NewTester(a2.view, 900, 600)
	tt2.Frame()
	if !systemScrollPage(t, tt2, long) {
		t.Fatalf("the long unit row never came into view: %v", tt2.Texts())
	}
	cell, ok := tt2.Find(long)
	if !ok || cell.W > schedUnitW+0.5 {
		t.Fatalf("the long unit cell = %+v, want at most %d wide", cell, schedUnitW)
	}
	if cell.X+cell.W > 863 {
		t.Fatalf("the long unit cell ends at %.0f, past the card's right edge", cell.X+cell.W)
	}
	for _, problem := range systemPaneLayoutProblems(tt2, "prod", 900, 600) {
		t.Errorf("long unit at 900x600: %s", problem)
	}
	// It still picks the timer.
	if err := tt2.Click(long); err != nil {
		t.Fatalf("click the long unit: %v", err)
	}
	tt2.Frame()
	if tb2.systemPane.scheduleState().timerSel != long {
		t.Fatalf("timerSel = %q", tb2.systemPane.scheduleState().timerSel)
	}
}

// ── services feedback ───────────────────────────────────────────────────────

// A service action that ran says what ran, in the detail card, after the list
// and the unit have been read back.
func TestSystemServicesShowsWhatRan(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	var wrote []string
	tb.containerPane.hooks.write = func(_ context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "approved", "done", nil
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "systemctl restart 'nginx.service'" {
		t.Fatalf("wrote = %v", wrote)
	}
	if want := tr("已执行：") + wrote[0]; !tt.HasText(want) {
		t.Fatalf("the detail card does not say what ran (%q): %v", want, tt.Texts())
	}
	// Picking another unit drops the line: it described the unit before.
	if err := tt.Click("ssh.service"); err != nil {
		t.Fatalf("click ssh.service: %v", err)
	}
	tt.Frame()
	if tt.HasText(tr("已执行：")) {
		t.Fatalf("the result line of nginx.service stayed on ssh.service: %v", tt.Texts())
	}
}

// ── language ────────────────────────────────────────────────────────────────

// Every tr("…") literal in system.go has an English entry.
func TestSystemPaneLangCoversEveryTrInSource(t *testing.T) {
	src, err := os.ReadFile("system.go")
	if err != nil {
		t.Fatalf("read system.go: %v", err)
	}
	keys := regexp.MustCompile(`tr\("([^"]+)"\)`).FindAllStringSubmatch(string(src), -1)
	if len(keys) == 0 {
		t.Fatal("no tr() literal found in system.go; the scan is broken")
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("missing English text for tr(%q)", m[1])
		}
	}
	// The keys the pane reaches through variables or format strings.
	for _, zh := range []string{
		"系统 · ", "刷新当前页", "读取中…", "未发现", "当前生效的：",
		"共 %d 个服务 · 失败 %d 个", "crontab %d 条", "timers %d 个",
		"crontab 读取失败", "timers 读取失败", "将执行：%s", "执行中…", "确认", "取消",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}
}

// The English 系统 pane leaks no Chinese of its own: the header summary of each
// sub view and the shared confirmation strip included.
func TestSystemPaneEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })

	scan := func(step string, tt *ui.Tester) {
		t.Helper()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("%s leaked Chinese: %q", step, text)
			}
		}
	}

	t.Run("schedule", func(t *testing.T) {
		setLanguage("zh")
		a, tb := systemScheduleApp(t)
		setLanguage("en")
		st := tb.systemPane.scheduleState()
		st.minute, st.hour, st.dom, st.month, st.dow, st.command = "30", "2", "15", "6", "1", "echo hi"
		a.scheduleAskAdd(tb)
		a.scheduleSelectTimer(tb, "logrotate.timer")
		a.scheduleAskTimer(tb, "stop", "logrotate.timer", tr("停止"))
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		scan("schedule", tt)
		for _, want := range []string{"3 crontab entries · 2 timers", "Write the whole crontab · Add entry", "Will run:"} {
			if !tt.HasText(want) {
				t.Fatalf("the English schedule pane is missing %q: %v", want, tt.Texts())
			}
		}
	})

	t.Run("firewall", func(t *testing.T) {
		setLanguage("zh")
		a, tb, _ := systemFirewallApp(t)
		setLanguage("en")
		fw := tb.systemPane.firewallState()
		fw.port = "8080"
		a.systemFirewallPlan(tb)
		fw.confirm = true
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		scan("firewall", tt)
		for _, want := range []string{"In force: firewalld", "Firewall tools", "Change firewall rules · firewalld"} {
			if !tt.HasText(want) {
				t.Fatalf("the English firewall pane is missing %q: %v", want, tt.Texts())
			}
		}
		// A change in flight is English too.
		fw.busy = true
		tt.Frame()
		scan("firewall in flight", tt)
		if !tt.HasText("Running…") {
			t.Fatalf("the English strip has no Running…: %v", tt.Texts())
		}
	})

	t.Run("services", func(t *testing.T) {
		setLanguage("zh")
		tb, a, _ := svcApp(t, svcFakeRun(t))
		svcNoWrite(t, tb)
		setLanguage("en")
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if err := tt.Click("nginx.service"); err != nil {
			t.Fatalf("click nginx.service: %v", err)
		}
		tt.Frame()
		if err := tt.Click("Stop"); err != nil {
			t.Fatalf("click Stop: %v", err)
		}
		tt.Frame()
		scan("services", tt)
		for _, want := range []string{"3 services · 1 failed", "Service action · Stop nginx.service", "Will run: systemctl stop 'nginx.service'"} {
			if !tt.HasText(want) {
				t.Fatalf("the English services pane is missing %q: %v", want, tt.Texts())
			}
		}
	})
}
