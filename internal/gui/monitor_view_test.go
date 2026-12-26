package gui

import (
	"encoding/csv"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestMonitorEmptyText(t *testing.T) {
	if got := monitorEmptyText(nil); got != "这台主机还没有采样记录；连接后开始记录" {
		t.Fatalf("empty text = %q", got)
	}
	// With a snapshot the base line stays and the daemon's reason is appended,
	// so the panel says why there is nothing (no session, monitoring off).
	snap := health.NoSessionSnapshot("prod", "", time.Now(), health.DefaultThresholds())
	got := monitorEmptyText(&snap)
	if !strings.HasPrefix(got, "这台主机还没有采样记录；连接后开始记录") {
		t.Fatalf("empty text with a reason = %q", got)
	}
	if !strings.Contains(got, "no active session") {
		t.Fatalf("the reason must be shown: %q", got)
	}
	if got := monitorEmptyText(&proto.HealthSnapshot{}); got != "这台主机还没有采样记录；连接后开始记录" {
		t.Fatalf("a snapshot without a reason = %q", got)
	}
	if got := monitorNotRunningText(); got != "尚未开启记录" {
		t.Fatalf("not-running text = %q", got)
	}
}

func TestCardsShowDashNotZeroForUnknownMetrics(t *testing.T) {
	// A first sample has no network rate, a host without ss has no TCP counts
	// and a host without deep sampling has no file handles: all three must
	// read "—", never 0. A sample that answered only the original blocks lists
	// the missing ones in Unsupported, the way Parse marks them.
	fresh := health.Sample{OS: "linux", CPUPct: 10, Unsupported: []string{"tcp", "procs", "failedunits", "vmstat"}}
	if v, _ := netCardValue(fresh); v != "—" {
		t.Fatalf("a rate without a previous sample must be a dash: %q", v)
	}
	if v, _ := tcpCardValue(fresh); v != "—" {
		t.Fatalf("a missing TCP block must be a dash: %q", v)
	}
	if v := fdCardValue(fresh); v != "—" {
		t.Fatalf("deep sampling off must be a dash: %q", v)
	}
	if v := procsCardValue(fresh); v != "—" {
		t.Fatalf("procs=0 (absent) must be a dash: %q", v)
	}
	if v := failedCardValue(fresh); v != "—" {
		t.Fatalf("failed units without support must be a dash: %q", v)
	}
	if v := oomCardValue(fresh); v != "—" {
		t.Fatalf("oom without support must be a dash: %q", v)
	}
	// A supported zero is a real value: zero failed units is not a dash.
	supported := health.Sample{OS: "linux", FailedUnits: 0, OOMKill: 0, Procs: 50}
	if v := failedCardValue(supported); v != "0" {
		t.Fatalf("a supported zero must read 0: %q", v)
	}
	if v := oomCardValue(supported); v != "0" {
		t.Fatalf("a supported oom_kill=0 must read 0: %q", v)
	}

	// With a previous sample the rate is a real number.
	base := time.Unix(1700000000, 0)
	a := health.Sample{Time: base, Net: []health.NetIface{{Name: "eth0", RxBytes: 0, TxBytes: 0}}}
	b := health.Sample{Time: base.Add(10 * time.Second), Net: []health.NetIface{{Name: "eth0", RxBytes: 2048, TxBytes: 1024}}}
	b.RateFrom(&a)
	if v, _ := netCardValue(b); !strings.Contains(v, "↓") || strings.Contains(v, "—") {
		t.Fatalf("a real rate must be shown: %q", v)
	}
	withTCP := health.Sample{TCP: &health.TCPCounts{Established: 3, TimeWait: 1, Listen: 2}}
	if v, _ := tcpCardValue(withTCP); v != "3 / 1 / 2" {
		t.Fatalf("tcp value = %q", v)
	}
	withDeep := health.Sample{Deep: &health.Deep{OpenFiles: 42}}
	if v := fdCardValue(withDeep); v != "42" {
		t.Fatalf("fd value = %q", v)
	}
}

func TestSparkSegmentsBreakOnGap(t *testing.T) {
	base := time.Unix(1700000000, 0)
	s := monitor.Series{
		Field: "cpu",
		Points: []monitor.Point{
			{At: base, Vals: map[string]float64{"cpu": 10}, N: 1},
			{At: base.Add(time.Minute), Vals: map[string]float64{"cpu": 20}, N: 1},
			// 10:02 is missing (gap), the next point is 10:03.
			{At: base.Add(3 * time.Minute), Vals: map[string]float64{"cpu": 30}, N: 1},
			{At: base.Add(4 * time.Minute), Vals: map[string]float64{"cpu": 40}, N: 1},
		},
		Gaps: []monitor.Gap{{From: base.Add(2 * time.Minute), To: base.Add(3 * time.Minute)}},
	}
	segs := sparkSegments(s, 100, 1)
	if len(segs) != 2 {
		t.Fatalf("a gap must break the line into 2 segments: %+v", segs)
	}
	if len(segs[0]) != 2 || len(segs[1]) != 2 {
		t.Fatalf("segments = %+v", segs)
	}
	// The hole shows on the time axis: the first point of the second segment
	// sits at 3/4 of the span, not right after the previous segment's end.
	if got := segs[1][0].X; got < 70 || got > 80 {
		t.Fatalf("x after the gap = %v, want about 75", got)
	}
	// Without gaps the same points are one line.
	s.Gaps = nil
	if segs := sparkSegments(s, 100, 1); len(segs) != 1 || len(segs[0]) != 4 {
		t.Fatalf("no gap must be one segment: %+v", segs)
	}
	if got := sparkSegments(monitor.Series{Field: "cpu"}, 100, 1); got != nil {
		t.Fatalf("no points = %+v", got)
	}
}

func TestSeriesForNewFields(t *testing.T) {
	samples := []health.Sample{
		{Load5: 0.5, Load15: 0.2, Procs: 100, TCP: &health.TCPCounts{Established: 3, TimeWait: 1, Listen: 2}},
		{Load5: 1.5, Load15: 1.2, Procs: 120, TCP: &health.TCPCounts{Established: 4, TimeWait: 2, Listen: 2}},
	}
	if got := seriesFor(samples, "load5"); len(got) != 2 || got[1] != 1.5 {
		t.Fatalf("load5 series = %v", got)
	}
	if got := seriesFor(samples, "load15"); len(got) != 2 || got[0] != 0.2 {
		t.Fatalf("load15 series = %v", got)
	}
	if got := seriesFor(samples, "tcp_est"); len(got) != 2 || got[1] != 4 {
		t.Fatalf("tcp_est series = %v", got)
	}
	if got := seriesFor(samples, "procs"); len(got) != 2 || got[0] != 100 {
		t.Fatalf("procs series = %v", got)
	}
	// A sample without a TCP block contributes no point rather than a zero.
	if got := seriesFor([]health.Sample{{CPUPct: 1}}, "tcp_est"); len(got) != 0 {
		t.Fatalf("missing tcp must not produce points: %v", got)
	}
}

func TestMonitorRangeDefaultAndSwitch(t *testing.T) {
	a := readyApp(demoHosts...)
	if got := a.monitorRangeName(); got != monRangeRealtime {
		t.Fatalf("default range = %q, want realtime", got)
	}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	// A historical range with no shell must not panic (nothing to ask).
	a.setMonitorRange(tb, monRange24h)
	if a.monRange != monRange24h || a.monitorRangeName() != monRange24h {
		t.Fatalf("monRange = %q", a.monRange)
	}
	a.setMonitorRange(tb, monRangeRealtime)
	if a.monitorRangeName() != monRangeRealtime {
		t.Fatalf("range after switching back = %q", a.monitorRangeName())
	}
	for _, name := range monitorRanges {
		if monitorRangeLabel(name) == "" {
			t.Fatalf("range %q has no label", name)
		}
	}
}

func TestMonitorCoverageTextAndState(t *testing.T) {
	base := time.Unix(1700000000, 0)
	cov := monitor.Coverage{First: base, Last: base.Add(time.Hour), Points: 12, State: monitor.StateOK}
	text := coverageText(cov)
	if !strings.Contains(text, "12") || !strings.Contains(text, "→") {
		t.Fatalf("coverage text = %q", text)
	}
	if got := coverageText(monitor.Coverage{}); !strings.Contains(got, "无记录") {
		t.Fatalf("empty coverage = %q", got)
	}
	theme := ui.LightTheme()
	for state, want := range map[string]string{
		monitor.StateOK:         "记录正常",
		monitor.StateError:      "采集失败",
		monitor.StateNotRunning: "客户端未运行",
	} {
		if got := coverageStateText(state); got != want {
			t.Fatalf("state %q = %q, want %q", state, got, want)
		}
		if got := coverageStateColor(state, theme); got == (ui.Color{}) {
			t.Fatalf("state %q has no colour", state)
		}
	}
}

func TestMonitorExportFollowsTheRange(t *testing.T) {
	a := healthShotApp()
	tb := a.tabs[0]

	// realtime: the session's samples (2 samples → 3 CSV rows).
	data, err := a.monitorExportBytes(tb, healthExportCSV)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("realtime rows = %d, want 3", len(rows))
	}
	prefix := []string{"ts", "os", "cpu_pct", "cores", "load1", "load5", "load15", "mem_pct", "mem_used_kb", "mem_total_kb", "swap_pct", "disk_pct", "inode_pct", "uptime_s", "users"}
	for i, want := range prefix {
		if rows[0][i] != want {
			t.Fatalf("column %d = %q, want %q", i, rows[0][i], want)
		}
	}

	// 1h: the aggregated history points, folded back into rows.
	a.monRange = monRange1h
	base := time.Unix(1700000000, 0)
	samples := []health.Sample{
		{Time: base, OS: "linux", CPUPct: 10, MemPct: 40, DiskPct: 50, Procs: 100},
		{Time: base.Add(30 * time.Second), OS: "linux", CPUPct: 30, MemPct: 60, DiskPct: 50, Procs: 120},
		{Time: base.Add(2 * time.Minute), OS: "linux", CPUPct: 90, MemPct: 80, DiskPct: 50, Procs: 140},
	}
	tb.monitorPane.history = &proto.MonitorHistory{
		Host: "prod", Range: "1h", From: base, To: base.Add(3 * time.Minute), StepS: 60,
		Series:   monitor.Aggregate(samples, base, base.Add(3*time.Minute), time.Minute),
		Coverage: monitor.Coverage{First: base, Last: base.Add(2 * time.Minute), Points: 3, State: monitor.StateOK},
		Points:   3,
	}
	data, err = a.monitorExportBytes(tb, healthExportCSV)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// Two buckets with points (minute 0 and minute 2); minute 1 is empty and
	// must not become a row.
	if len(rows) != 3 {
		t.Fatalf("aggregated rows = %d, want 3 (header + 2 buckets): %v", len(rows), rows)
	}
	for i, want := range prefix {
		if rows[0][i] != want {
			t.Fatalf("aggregated column %d = %q, want %q", i, rows[0][i], want)
		}
	}
	col := map[string]string{}
	for i, name := range rows[0] {
		col[name] = rows[1][i]
	}
	if col["cpu_pct"] != "20.0" || col["mem_pct"] != "50.0" {
		t.Fatalf("first bucket = %v", col)
	}

	// JSON for a history range is the history itself.
	data, err = a.monitorExportBytes(tb, healthExportJSON)
	if err != nil {
		t.Fatal(err)
	}
	var back monitor.History
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Range != "1h" || len(back.Series) == 0 {
		t.Fatalf("history JSON = %+v", back)
	}
}

func TestMonitorViewShowsRangeBarGroupsAndDeepOff(t *testing.T) {
	a := healthShotApp()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{
		"实时", "1h", "24h", "7d", "全部",
		"资源", "存储", "网络", "系统",
		"深度采样", "未启用深度采样",
		"TCP", "进程", "失败单元", "OOM", "打开文件",
		"挂载点",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the monitor panel: %v", want, tt.Texts())
		}
	}
	// No fabricated zero for a metric the sample does not have.
	if !tt.HasText("—") {
		t.Fatalf("unknown metrics must render a dash: %v", tt.Texts())
	}
}

func TestMonitorGroupFoldIsRemembered(t *testing.T) {
	a := readyApp(demoHosts...)
	if a.monitorGroupCollapsed("system") {
		t.Fatal("groups start unfolded")
	}
	a.toggleMonitorGroup("system")
	if !a.monitorGroupCollapsed("system") {
		t.Fatal("toggle must fold the group")
	}
	a.toggleMonitorGroup("system")
	if a.monitorGroupCollapsed("system") {
		t.Fatal("toggle must unfold it again")
	}

	// The choice is persisted next to the window geometry.
	path := filepath.Join(t.TempDir(), "gui.json")
	st := windowState{Width: 1200, Height: 760, MonitorRange: monRange24h, MonitorCollapsed: map[string]bool{"system": true}}
	if err := saveWindowState(path, st); err != nil {
		t.Fatal(err)
	}
	back := loadWindowState(path)
	if back.MonitorRange != monRange24h || !back.MonitorCollapsed["system"] {
		t.Fatalf("monitor state lost: %+v", back)
	}
}

func TestMonitorHistorySectionEmptyAndWithData(t *testing.T) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	tb.monitorPane.open = true
	snap := healthTestSnapshot()
	tb.health = &snap
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	a.monRange = monRange1h
	base := time.Unix(1700000000, 0)
	tb.monitorPane.history = &proto.MonitorHistory{
		Host: "prod", Range: "1h",
		Coverage: monitor.Coverage{First: base, Last: base.Add(time.Hour), Points: 4, Bytes: 2048, State: monitor.StateOK},
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{"记录状态", "记录正常", "覆盖区间", "2.0 KB", "清理"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}

	// Never recorded: the panel says so instead of showing an error.
	tb.monitorPane.history = &proto.MonitorHistory{
		Host: "prod", Range: "1h",
		Coverage: monitor.Coverage{State: monitor.StateNotRunning},
	}
	tt.Frame()
	for _, want := range []string{"客户端未运行", "没有已保存的历史"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q for an empty history: %v", want, tt.Texts())
		}
	}
}

func TestMonitorLangEntries(t *testing.T) {
	for _, zh := range []string{
		"资源", "存储", "网络", "系统", "实时", "全部", "TCP", "进程", "进程总数",
		"失败单元", "OOM", "oom_kill 累计", "打开文件", "file-nr 已分配",
		"等待下一个采样", "%d 个网卡", "该主机不支持", "已建立 / 等待关闭 / 监听",
		"%d 核 · 用户 %.1f · 系统 %.1f · 等待 %.1f · 窃取 %.1f",
		" · 缓存 %.1f · 缓冲 %.1f · Slab %.1f GiB",
		"挂载点", "占用", "展开其余 %d 个", "折叠",
		"深度采样", "未启用深度采样", "打开文件句柄 %d", "进程（按内存）", "磁盘 IO",
		"深度采样不支持：", "这台主机还没有采样记录；连接后开始记录", "尚未开启记录",
		"这台主机没有已保存的历史；在配置里设 monitor.save 或设置 HUFU_MONITOR_SAVE=1 后开始记录",
		"覆盖区间：无记录", "覆盖区间 %s → %s · %d 点", "记录状态",
		"记录正常", "客户端未运行", "读取历史中…", "历史读取失败：", "已用 %.1f KB", "清理",
	} {
		if enCatalog[zh] == "" {
			t.Fatalf("missing English text for %q", zh)
		}
	}
}
