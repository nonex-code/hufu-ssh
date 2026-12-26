package gui

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// healthTestSnapshot is a live session with a hot disk and a down SSH daemon,
// so the alert path is visible in the rendered panel.
func healthTestSnapshot() proto.HealthSnapshot {
	base := time.Now().Add(-30 * time.Second)
	samples := []health.Sample{
		{
			Time: base, OS: "linux", CPUPct: 10, Cores: 4, Load1: 0.4, Load5: 0.3, Load15: 0.2,
			MemTotalKB: 16 * 1024 * 1024, MemUsedKB: 8 * 1024 * 1024, MemPct: 50,
			DiskPct: 90, InodePct: 12, UptimeS: 3600, Users: 2,
			Disks: []health.Disk{
				{Mount: "/", TotalKB: 100, UsedKB: 90, Pct: 90, Inodes: 100, InodesUsed: 12, InodePct: 12},
				{Mount: "/data", TotalKB: 200, UsedKB: 100, Pct: 50, Inodes: 100, InodesUsed: 90, InodePct: 90},
			},
			Services: []health.Service{{Name: "sshd", State: "inactive"}, {Name: "ssh", State: "unknown"}},
		},
		{
			Time: base.Add(15 * time.Second), OS: "linux", CPUPct: 20, Cores: 4, Load1: 1.4, Load5: 1.0, Load15: 0.8,
			MemTotalKB: 16 * 1024 * 1024, MemUsedKB: 10 * 1024 * 1024, MemPct: 62,
			DiskPct: 95, InodePct: 15, UptimeS: 3615, Users: 2,
			Disks: []health.Disk{
				{Mount: "/", TotalKB: 100, UsedKB: 95, Pct: 95, Inodes: 100, InodesUsed: 15, InodePct: 15},
				{Mount: "/data", TotalKB: 200, UsedKB: 100, Pct: 50, Inodes: 100, InodesUsed: 92, InodePct: 92},
			},
			// sshd is the daemon this host really has and it is down; ssh is a
			// name the host does not know (unknown), which is not an alert by
			// itself (issue #21).
			Services: []health.Service{{Name: "sshd", State: "inactive"}, {Name: "ssh", State: "unknown"}},
		},
	}
	snap := health.BuildSnapshot("prod", "prod#1", samples, health.DefaultThresholds(),
		health.StateConnected, health.StatusOK, "", "daemon session sampler", 15*time.Second)
	alerter := health.NewAlerter(time.Minute, health.DefaultServices)
	snap.Alerts = alerter.Evaluate(samples[len(samples)-1], health.StateConnected, "daemon session sampler")
	return snap
}

func healthShotApp() *App {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	snap := healthTestSnapshot()
	tb.health = &snap
	tb.monitorPane.open = true
	tb.monitorPane.snap = &snap
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

func TestSparkPoints(t *testing.T) {
	if pts := sparkPoints(nil, 100, 20); pts != nil {
		t.Fatalf("no data must draw nothing: %+v", pts)
	}
	pts := sparkPoints([]float64{0, 50, 100}, 100, 20)
	if len(pts) != 3 {
		t.Fatalf("points = %+v", pts)
	}
	if pts[0].X != 0 || pts[2].X != 100 {
		t.Fatalf("x span = %v..%v", pts[0].X, pts[2].X)
	}
	if pts[0].Y != 20 || pts[2].Y != 0 {
		t.Fatalf("y = %v..%v", pts[0].Y, pts[2].Y)
	}
	one := sparkPoints([]float64{7}, 100, 20)
	if len(one) != 1 || one[0].X != 0 {
		t.Fatalf("single point = %+v", one)
	}
	// Values above the scale are clamped, not drawn outside the box.
	high := sparkPoints([]float64{10, 20}, 100, 20)
	if high[1].Y < 0 {
		t.Fatalf("clamped point = %+v", high[1])
	}
}

func TestSeriesFor(t *testing.T) {
	snap := healthTestSnapshot()
	if got := seriesFor(snap.Samples, "cpu"); len(got) != 2 || got[1] != 20 {
		t.Fatalf("cpu series = %v", got)
	}
	if got := seriesFor(snap.Samples, "inode"); len(got) != 2 || got[0] != 12 {
		t.Fatalf("inode series = %v", got)
	}
	if got := seriesFor(snap.Samples, "nope"); len(got) != 0 {
		t.Fatalf("unknown field = %v", got)
	}
}

func TestDeltaSubShowsPrevAndSession(t *testing.T) {
	snap := healthTestSnapshot()
	sub := deltaSub(snap, "cpu")
	if !strings.Contains(sub, "上次") || !strings.Contains(sub, "会话") {
		t.Fatalf("delta line = %q", sub)
	}
	if !strings.Contains(sub, "+10.0%") {
		t.Fatalf("cpu change missing: %q", sub)
	}
	if got := deltaSub(snap, "nothing"); got != "" {
		t.Fatalf("unknown field = %q", got)
	}
	if got := formatDelta("load1", "", 0.25); got != "+0.25" {
		t.Fatalf("load delta = %q", got)
	}
	if got := formatDelta("uptime", "s", -90); !strings.Contains(got, "1m") {
		t.Fatalf("duration delta = %q", got)
	}
}

func TestLevelColorFollowsThresholds(t *testing.T) {
	theme := ui.LightTheme()
	th := health.DefaultThresholds()
	if got := levelColor(50, th, theme); got != theme.Text {
		t.Fatalf("50%% = %v", got)
	}
	if got := levelColor(85, th, theme); got != theme.Warning {
		t.Fatalf("85%% = %v", got)
	}
	if got := levelColor(95, th, theme); got != theme.Danger {
		t.Fatalf("95%% = %v", got)
	}
}

func TestHealthExportBytes(t *testing.T) {
	snap := healthTestSnapshot()

	body, err := healthExportBytes(snap, healthExportJSON)
	if err != nil {
		t.Fatal(err)
	}
	var back health.Snapshot
	if err := json.Unmarshal(body, &back); err != nil {
		t.Fatalf("json export: %v", err)
	}
	if back.Host != "prod" || len(back.Samples) != 2 {
		t.Fatalf("json export = %+v", back)
	}

	body, err = healthExportBytes(snap, healthExportCSV)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	if err != nil {
		t.Fatalf("csv export: %v", err)
	}
	if len(rows) != 3 || rows[0][0] != "ts" || rows[2][2] != "20.0" {
		t.Fatalf("csv export = %v", rows)
	}

	if _, err := healthExportBytes(snap, "xml"); err == nil {
		t.Fatal("an unknown format must be refused")
	}
}

func TestExportHealthWithoutSamples(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a.exportHealth(tb, healthExportJSON)
	if !strings.Contains(a.flash, "还没有可导出的采样") {
		t.Fatalf("flash = %q", a.flash)
	}
}

func TestMonitorShowsHealthChanges(t *testing.T) {
	a := healthShotApp()
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	for _, want := range []string{"主机概览", "已连接", "采集正常", "CPU", "负载", "内存", "Swap", "磁盘", "Inode", "上次", "文件系统", "数据来源", "会话采集器"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the health panel: %v", want, tt.Texts())
		}
	}
	if !tt.HasText("关键服务 sshd 未运行") {
		t.Fatalf("alert banner missing: %v", tt.Texts())
	}
	if !tt.HasText("采样") || !tt.HasText("数据来源 会话采集器") {
		t.Fatalf("alert provenance missing: %v", tt.Texts())
	}
	for _, label := range []string{"导出 JSON", "导出 CSV", "立即刷新"} {
		if !tt.HasText(label) {
			t.Fatalf("missing action %q", label)
		}
	}
}

// snapshotForServices builds a quiet host (every metric under threshold)
// whose only interesting data is the service list, so a test can tell an
// absent unit from a down one.
func snapshotForServices(services []health.Service) proto.HealthSnapshot {
	now := time.Now().Add(-5 * time.Second)
	sample := health.Sample{
		Time: now, OS: "linux", CPUPct: 5, Cores: 4, Load1: 0.1, Load5: 0.1, Load15: 0.1,
		MemTotalKB: 16 * 1024 * 1024, MemUsedKB: 2 * 1024 * 1024, MemPct: 12.5,
		DiskPct: 20, InodePct: 5, UptimeS: 3600, Users: 1,
		Disks:    []health.Disk{{Mount: "/", TotalKB: 100, UsedKB: 20, Pct: 20, Inodes: 100, InodesUsed: 5, InodePct: 5}},
		Services: services,
	}
	snap := health.BuildSnapshot("prod", "prod#2", []health.Sample{sample}, health.DefaultThresholds(),
		health.StateConnected, health.StatusOK, "", "daemon session sampler", 15*time.Second)
	alerter := health.NewAlerter(time.Minute, health.DefaultServices)
	snap.Alerts = alerter.Evaluate(sample, health.StateConnected, "daemon session sampler")
	return snap
}

func monitorAppFor(snap proto.HealthSnapshot) *App {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	tb.health = &snap
	tb.monitorPane.open = true
	tb.monitorPane.snap = &snap
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

// #21: a unit the host does not have is "unknown", never "not running", and
// it never raises a service alert. These are the shapes issue #21 recorded:
// openEuler (sshd), Debian (ssh), a container without systemd, and a
// socket-activated ssh.
func TestMonitorServicesUnknownIsNotDown(t *testing.T) {
	cases := []struct {
		name     string
		services []health.Service
		want     []string
		notWant  []string
	}{
		{
			name:     "openEuler: sshd active, no ssh unit",
			services: []health.Service{{Name: "sshd", State: "active"}, {Name: "ssh", State: "unknown"}},
			want:     []string{"sshd 运行中", "ssh 未知"},
			notWant:  []string{"未运行", "关键服务"},
		},
		{
			name:     "Debian: ssh active, no sshd unit",
			services: []health.Service{{Name: "sshd", State: "unknown"}, {Name: "ssh", State: "active"}},
			want:     []string{"sshd 未知", "ssh 运行中"},
			notWant:  []string{"未运行", "关键服务"},
		},
		{
			name:     "container without systemd",
			services: []health.Service{{Name: "sshd", State: "unknown"}, {Name: "ssh", State: "unknown"}},
			want:     []string{"sshd 未知", "ssh 未知"},
			notWant:  []string{"未运行", "关键服务"},
		},
		{
			name: "socket-activated ssh",
			services: []health.Service{
				{Name: "sshd", State: "unknown"}, {Name: "ssh", State: "inactive"}, {Name: "ssh.socket", State: "active"},
			},
			want:    []string{"ssh.socket 运行中"},
			notWant: []string{"关键服务"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := snapshotForServices(tc.services)
			for _, al := range snap.Alerts {
				if al.Kind == health.AlertService {
					t.Fatalf("a service with no evidence raised an alert: %+v", al)
				}
			}
			tt := ui.NewTester(monitorAppFor(snap).view, 1200, 800)
			tt.Frame()
			for _, want := range tc.want {
				if !tt.HasText(want) {
					t.Fatalf("missing %q: %v", want, tt.Texts())
				}
			}
			for _, bad := range tc.notWant {
				if tt.HasText(bad) {
					t.Fatalf("the panel says %q about a healthy host: %v", bad, tt.Texts())
				}
			}
		})
	}
}

// #21 counter-example: a unit that exists and really is down still alerts,
// and the panel names the unit that is down instead of the absent alias.
func TestMonitorServicesRealOutageStillAlerts(t *testing.T) {
	snap := snapshotForServices([]health.Service{
		{Name: "sshd", State: "inactive"}, {Name: "ssh", State: "unknown"},
	})
	tt := ui.NewTester(monitorAppFor(snap).view, 1200, 800)
	tt.Frame()
	if !tt.HasText("关键服务 sshd 未运行") {
		t.Fatalf("the real outage lost its alert: %v", tt.Texts())
	}
	if !tt.HasText("sshd 未运行") {
		t.Fatalf("the services line does not show sshd down: %v", tt.Texts())
	}
	if !tt.HasText("ssh 未知") {
		t.Fatalf("the services line hides that ssh is unknown: %v", tt.Texts())
	}
}

func TestMonitorShowsNoSessionState(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	snap := health.NoSessionSnapshot("prod", "", time.Now(), health.DefaultThresholds())
	tb.health = &snap
	tb.monitorPane.open = true
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	tt := ui.NewTester(a.view, 1100, 700)
	tt.Frame()
	for _, want := range []string{"无活跃会话", "没有活跃会话"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}
}

func TestHealthBannerOnlyInMonitorView(t *testing.T) {
	a := readyApp(demoHosts...)
	ttb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane(), healthSeen: map[string]bool{}}
	snap := healthTestSnapshot()
	ttb.health = &snap
	a.tabs = []*terminalTab{ttb}
	a.activeTab = 0

	// The terminal view must not show the alert banner.
	tt := ui.NewTester(a.view, 1100, 700)
	tt.Frame()
	if tt.HasText("关键服务 sshd 未运行") {
		t.Fatalf("the terminal view must not show the alert banner: %v", tt.Texts())
	}

	// The monitor pane still shows it.
	a.showMonitor(ttb)
	tt.Frame()
	if !tt.HasText("关键服务 sshd 未运行") {
		t.Fatalf("the monitor pane lost the alert banner: %v", tt.Texts())
	}
}

func TestHealthAlertNotifiesOnceAndAgainAfterRecovery(t *testing.T) {
	var notified int32
	systemNotify = func(mygo.NotificationOptions) error {
		atomic.AddInt32(&notified, 1)
		return nil
	}
	t.Cleanup(func() { systemNotify = defaultSystemNotify })

	a := readyApp(demoHosts...)
	a.win = &mygo.Window{} // pretend the window is up so the desktop path runs
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	snap := healthTestSnapshot()
	snap.Notify = true

	want := int32(0)
	for _, al := range snap.Alerts {
		if al.Fresh && !al.Cleared {
			want++
		}
	}
	a.presentHealthAlerts(tb, snap)
	first := atomic.LoadInt32(&notified)
	if first != want || want == 0 {
		t.Fatalf("notifications = %d, want %d", first, want)
	}

	// The same snapshot polled again must not notify again.
	a.presentHealthAlerts(tb, snap)
	if got := atomic.LoadInt32(&notified); got != first {
		t.Fatalf("a repeated poll notified: %d", got)
	}

	// Recovery clears every incident; a later one notifies again.
	cleared := snap
	cleared.Alerts = nil
	for _, al := range snap.Alerts {
		al.Cleared, al.Fresh = true, true
		cleared.Alerts = append(cleared.Alerts, al)
	}
	a.presentHealthAlerts(tb, cleared)
	if len(tb.healthSeen) != 0 {
		t.Fatalf("recovery must forget the alert keys: %v", tb.healthSeen)
	}
	a.presentHealthAlerts(tb, snap)
	if got := atomic.LoadInt32(&notified); got != first+want {
		t.Fatalf("a new incident after recovery notified %d times, want %d", got, first+want)
	}
}

func TestHealthNotifyFallsBackWhenDesktopFails(t *testing.T) {
	systemNotify = func(mygo.NotificationOptions) error {
		return errNotificationsUnsupported
	}
	t.Cleanup(func() { systemNotify = defaultSystemNotify })

	a := readyApp(demoHosts...)
	a.win = &mygo.Window{}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a.notifyAlert(tb, health.Alert{
		Kind: health.AlertDisk, Target: "/", Value: 95, Fresh: true,
		ConnectionState: health.StateConnected, Source: "daemon session sampler",
	}, true)
	if !strings.Contains(a.flash, "健康提醒") || !strings.Contains(a.flash, "磁盘 / 使用率 95%") {
		t.Fatalf("flash = %q", a.flash)
	}
	if !strings.Contains(a.flash, "系统通知失败") {
		t.Fatalf("the failed notification was silent: %q", a.flash)
	}
	if a.flashStyle != flashWarning {
		t.Fatalf("flash style = %v", a.flashStyle)
	}
}

func TestNotifyAlertRespectsOptIn(t *testing.T) {
	var called int32
	systemNotify = func(mygo.NotificationOptions) error {
		atomic.AddInt32(&called, 1)
		return nil
	}
	t.Cleanup(func() { systemNotify = defaultSystemNotify })

	a := readyApp(demoHosts...)
	a.win = &mygo.Window{}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a.notifyAlert(tb, health.Alert{Kind: health.AlertMemory, Value: 95}, false)
	if called != 0 {
		t.Fatalf("desktop notification sent without opt-in: %d", called)
	}
	if !strings.Contains(a.flash, "内存使用率 95%") {
		t.Fatalf("the in-app banner must still show: %q", a.flash)
	}
	a.notifyAlert(tb, health.Alert{Kind: health.AlertMemory, Value: 95}, true)
	if called != 1 {
		t.Fatalf("desktop notifications = %d, want 1", called)
	}
}

func TestStopHealthWatchReleasesState(t *testing.T) {
	a := readyApp(demoHosts...)
	cancelled := false
	tb := &terminalTab{id: 1, host: "prod"}
	tb.healthStop = func() { cancelled = true }
	snap := healthTestSnapshot()
	tb.health = &snap
	tb.monitorPane.snap = &snap
	tb.healthSeen = map[string]bool{"disk/": true}

	a.stopHealthWatch(tb)
	if !cancelled {
		t.Fatal("the watcher was not cancelled")
	}
	if tb.health != nil || tb.healthSeen != nil || tb.monitorPane.snap != nil || tb.healthStop != nil {
		t.Fatalf("state survived the session: %+v", tb)
	}
}

func TestHealthLangEntries(t *testing.T) {
	for _, zh := range []string{
		"主机概览 · ", "更新于 %s", "每 %d 秒采样", "采样中…", "立即刷新",
		"已连接", "连接中断", "无活跃会话", "采集正常", "部分指标缺失",
		"该主机系统不支持完整采集", "采集失败", "负载", "内存", "磁盘", "Inode",
		"上次 %s · 会话 %s", "文件系统", "数据来源：%s", "会话采集器", "按需采样",
		"健康提醒：", "磁盘 %s 使用率 %.0f%%", "内存使用率 %.0f%%",
		"关键服务 %s 未运行", "连接已中断", "（已恢复）", "导出 JSON", "导出 CSV",
		"还没有可导出的采样", "导出失败：", "已导出到 ", "另有 %d 条提醒",
	} {
		if enCatalog[zh] == "" {
			t.Fatalf("missing English text for %q", zh)
		}
	}
}
