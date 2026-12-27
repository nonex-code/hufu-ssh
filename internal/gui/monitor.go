package gui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The ranges the panel can show. "realtime" is the live ring of this session;
// the others read the saved history through the daemon (monitor_history).
const (
	monRangeRealtime = "realtime"
	monRange1h       = "1h"
	monRange24h      = "24h"
	monRange7d       = "7d"
	monRangeAll      = "all"
)

// monitorRanges is the range bar, in display order.
var monitorRanges = []string{monRangeRealtime, monRange1h, monRange24h, monRange7d, monRangeAll}

// monitorPane is the 详情 pane. Sampling itself lives in the daemon, behind the
// session: the pane renders the snapshot the session's sampler keeps, so it
// keeps showing data while the connection is alive and stops when it closes.
// For a non-realtime range it shows the history the daemon read back from disk.
type monitorPane struct {
	open bool
	busy bool
	at   time.Time
	snap *proto.HealthSnapshot

	// history is the last answer for the chosen non-realtime range.
	history        *proto.MonitorHistory
	historyLoading bool
	historyErr     string

	// diskSort orders the filesystem table (pct | inode | mount) and
	// disksOpen shows every mount instead of the first monitorDiskLimit.
	diskSort  string
	disksOpen bool
}

// monitorDiskLimit is how many filesystems the table shows before folding.
const monitorDiskLimit = 8

// monitorGroup is one collapsible card group.
type monitorGroup struct {
	key   string
	label string
}

// monitorGroups are the four card groups, in display order.
var monitorGroups = []monitorGroup{
	{"resource", "资源"},
	{"storage", "存储"},
	{"network", "网络"},
	{"system", "系统"},
}

func (a *App) showMonitor(tb *terminalTab) {
	mp := &tb.monitorPane
	tb.filesPane.open = false
	tb.forwardPane.open = false
	tb.containerPane.open = false
	tb.closeSystem()
	tb.closeScript()
	tb.closeOps()
	mp.open = true
	a.refreshHealth(tb)
	if a.monitorRangeName() != monRangeRealtime {
		a.requestMonitorHistory(tb)
	}
	a.invalidate()
}

func (a *App) stopMonitor(tb *terminalTab) {
	tb.monitorPane.open = false
}

// refreshMonitor is the F5 shortcut's entry point: samples now, then lets the
// watcher pick the snapshot up.
func (a *App) refreshMonitor(_ context.Context, tb *terminalTab) {
	a.requestHealthSample(tb)
	if a.monitorRangeName() != monRangeRealtime {
		a.requestMonitorHistory(tb)
	}
}

// ── range and collapse state (kept in gui.json with the window state) ──────

// monitorRangeName is the range the panel shows; empty means realtime.
func (a *App) monitorRangeName() string {
	switch a.monRange {
	case monRange1h, monRange24h, monRange7d, monRangeAll:
		return a.monRange
	}
	return monRangeRealtime
}

// setMonitorRange switches the range and, for a historical one, asks the
// daemon for the saved data. The choice is remembered (gui.json).
func (a *App) setMonitorRange(tb *terminalTab, name string) {
	switch name {
	case monRange1h, monRange24h, monRange7d, monRangeAll:
		a.monRange = name
	default:
		a.monRange = monRangeRealtime
	}
	if tb != nil {
		if a.monitorRangeName() == monRangeRealtime {
			tb.monitorPane.history = nil
			tb.monitorPane.historyErr = ""
		} else {
			a.requestMonitorHistory(tb)
		}
	}
	a.invalidate()
}

// monitorGroupCollapsed reports whether a card group is folded.
func (a *App) monitorGroupCollapsed(key string) bool {
	return a.monCollapsed[key]
}

// toggleMonitorGroup folds or unfolds a card group and remembers it.
func (a *App) toggleMonitorGroup(key string) {
	if a.monCollapsed == nil {
		a.monCollapsed = map[string]bool{}
	}
	a.monCollapsed[key] = !a.monCollapsed[key]
	a.invalidate()
}

// ── rendering ───────────────────────────────────────────────────────────────

func (a *App) monitorView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		a.monitorHeader(c, t, tb)
		a.healthBanner(c, t, tb)
		snap := tb.health
		if snap == nil || snap.Current == nil || a.monitorShowsRaw(snap) {
			a.monitorEmpty(c, t, tb, snap)
			return
		}
		ui.Scroll(c).Grow(1).Gap(gapMid).Children(func() {
			if a.monitorRangeName() != monRangeRealtime {
				a.monitorHistorySection(c, t, tb)
			}
			a.healthTopChanges(c, t, *snap)
			a.healthCards(c, t, tb, *snap)
			a.healthDisks(c, t, tb, *snap)
			a.healthDeep(c, t, *snap)
			a.healthFooter(c, t, tb, *snap)
		})
	})
}

// monitorShowsRaw reports whether the panel falls back to the raw collection
// output: a host whose platform is not supported (or answered only partially)
// keeps its output on the sample, and that is what the user needs to see.
func (a *App) monitorShowsRaw(snap *proto.HealthSnapshot) bool {
	return snap != nil && snap.Current != nil && snap.Current.Raw != "" && snap.Status != health.StatusOK
}

// monitorEmpty is what the pane shows with no structured sample: the raw
// output of a host whose collection could not be parsed, or the one-line
// empty state.
func (a *App) monitorEmpty(c *ui.Context, t *ui.Theme, tb *terminalTab, snap *proto.HealthSnapshot) {
	if snap != nil && snap.Current != nil && snap.Current.Raw != "" {
		ui.Scroll(c).Grow(1).Gap(gapMid).Children(func() {
			for _, line := range strings.Split(strings.TrimRight(snap.Current.Raw, "\n"), "\n") {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).TextColor(monitorColor(line, t))
			}
		})
		return
	}
	ui.Text(c, monitorEmptyText(snap)).FontSize(fontSmall).TextColor(t.TextMuted)
	if a.monitorRangeName() != monRangeRealtime && tb.monitorPane.history != nil &&
		tb.monitorPane.history.Coverage.State == monitor.StateNotRunning {
		ui.Text(c, monitorNotRunningText()).FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// monitorEmptyText is the panel's empty-state line: shown when the host has no
// sample at all (nothing saved, no live session). The base line is always
// there; when the snapshot carries a reason (the daemon said why there is
// nothing: no session, monitoring switched off) it is appended.
func monitorEmptyText(snap *proto.HealthSnapshot) string {
	base := tr("这台主机还没有采样记录；连接后开始记录")
	if snap != nil {
		if reason := strings.TrimSpace(snap.Reason); reason != "" {
			return base + " — " + reason
		}
	}
	return base
}

// monitorNotRunningText adds the second line for a host whose history range
// shows nothing because recording was never started.
func monitorNotRunningText() string {
	return tr("尚未开启记录")
}

// monitorHeader is the one line above the panel: title, connection state, the
// actions and the metadata; then the range bar with the coverage interval.
func (a *App) monitorHeader(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("主机概览 · ")+tb.host).FontSize(fontCard).Bold()
		if snap := tb.health; snap != nil {
			ui.Text(c, healthStateText(snap.ConnectionState)).FontSize(fontSmall).
				TextColor(healthStateColor(snap.ConnectionState, t))
			if tb.monitorPane.busy || snap.ConnectionState == health.StateSampling {
				ui.Text(c, tr("采样中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		}
		ui.Spacer(c)
		a.exportButtons(c, t, tb)
		a.stripButton(c, t, "mon:refresh", "refresh", tr("立即刷新"), t.TextMuted, func() {
			tb.monitorPane.busy = false
			a.refreshMonitor(context.Background(), tb)
		})
	})
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		a.monitorRangeBar(c, t, tb)
		ui.Spacer(c)
		if a.monitorRangeName() != monRangeRealtime {
			a.monitorCoverageLine(c, t, tb)
		}
	})
	var meta []string
	if snap := tb.health; snap != nil {
		meta = append(meta, healthStatusText(snap.Status))
		if !snap.TS.IsZero() {
			meta = append(meta, fmt.Sprintf(tr("更新于 %s"), snap.TS.Format("15:04:05")))
		}
		if snap.IntervalS > 0 {
			meta = append(meta, fmt.Sprintf(tr("每 %d 秒采样"), snap.IntervalS))
		}
	} else if !tb.healthAt.IsZero() {
		meta = append(meta, fmt.Sprintf(tr("更新于 %s"), tb.healthAt.Format("15:04:05")))
	}
	if len(meta) > 0 {
		ui.Text(c, strings.Join(meta, " · ")).FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// buttonText gives a ButtonBase its visible text. ButtonBase is "a button
// without a look" that draws only its children and ui.Label only names it for
// assistive technology, so a bare .Label leaves an empty box that takes the
// row's height and shows nothing (issue #22). Every text button in the
// monitor and container panes goes through here.
func buttonText(c *ui.Context, el ui.Element, text string, color ui.Color) {
	el.Children(func() {
		t := ui.Text(c, text).FontSize(fontSmall).SingleLine()
		if color.A > 0 {
			t.TextColor(color)
		}
	})
}

// monitorRangeBar is the realtime | 1h | 24h | 7d | all switch.
func (a *App) monitorRangeBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cur := a.monitorRangeName()
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		for _, name := range monitorRanges {
			label := monitorRangeLabel(name)
			el := ui.ButtonBase(c.Key("mon:range:"+name)).Label(label).Tooltip(label).
				Height(controlH).Padding(10, 4).Radius(radiusTab)
			color := t.TextMuted
			if name == cur {
				color = t.Text
			}
			buttonText(c, el, label, color)
			if name == cur {
				el.Background(t.SurfacePressed)
			} else if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			if el.Clicked() && name != cur {
				a.setMonitorRange(tb, name)
			}
		}
	})
}

// monitorRangeLabel localizes a range name.
func monitorRangeLabel(name string) string {
	switch name {
	case monRangeRealtime:
		return tr("实时")
	case monRangeAll:
		return tr("全部")
	default:
		return name
	}
}

// monitorCoverageLine shows the coverage interval, the three-state chip and
// the stored size with the clear button.
func (a *App) monitorCoverageLine(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		if tb.monitorPane.historyLoading {
			ui.Text(c, tr("读取历史中…")).FontSize(fontMicro).TextColor(t.TextMuted)
			return
		}
		if errText := tb.monitorPane.historyErr; errText != "" {
			ui.Text(c, tr("历史读取失败：")+errText).FontSize(fontMicro).TextColor(t.Danger)
			return
		}
		hist := tb.monitorPane.history
		if hist == nil {
			return
		}
		ui.Text(c, coverageText(hist.Coverage)).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, coverageStateText(hist.Coverage.State)).FontSize(fontMicro).
			TextColor(coverageStateColor(hist.Coverage.State, t))
		if hist.Coverage.Bytes > 0 {
			ui.Text(c, fmt.Sprintf(tr("已用 %.1f KB"), float64(hist.Coverage.Bytes)/1024)).FontSize(fontMicro).TextColor(t.TextMuted)
			el := ui.ButtonBase(c.Key("mon:clear")).Label(tr("清理")).Tooltip(tr("清理")).Height(controlH).Radius(radiusTab)
			buttonText(c, el, tr("清理"), t.Text)
			if el.Clicked() {
				a.purgeMonitorHistory(tb)
			}
		}
	})
}

// monitorHistorySection is the saved-history part of the panel: the state of
// the recording and the place to read the aggregated points from.
func (a *App) monitorHistorySection(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	hist := tb.monitorPane.history
	if hist == nil {
		return
	}
	cov := hist.Coverage
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("记录状态")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			ui.Text(c, coverageStateText(cov.State)).FontSize(fontSmall).
				TextColor(coverageStateColor(cov.State, t))
			ui.Text(c, coverageText(cov)).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		if cov.State == monitor.StateNotRunning && cov.Points == 0 {
			ui.Text(c, tr("这台主机没有已保存的历史；在配置里设 monitor.save 或设置 HUFU_MONITOR_SAVE=1 后开始记录")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// coverageText is the coverage interval in one line.
func coverageText(cov monitor.Coverage) string {
	if cov.First.IsZero() {
		return tr("覆盖区间：无记录")
	}
	return fmt.Sprintf(tr("覆盖区间 %s → %s · %d 点"),
		cov.First.Format("01-02 15:04"), cov.Last.Format("01-02 15:04"), cov.Points)
}

// coverageStateText names the three-state verdict.
func coverageStateText(state string) string {
	switch state {
	case monitor.StateOK:
		return tr("记录正常")
	case monitor.StateError:
		return tr("采集失败")
	case monitor.StateNotRunning:
		return tr("客户端未运行")
	default:
		return state
	}
}

// coverageStateColor paints the three-state chip.
func coverageStateColor(state string, t *ui.Theme) ui.Color {
	switch state {
	case monitor.StateOK:
		return t.Success
	case monitor.StateError:
		return t.Danger
	default:
		return t.Warning
	}
}

// ── cards ───────────────────────────────────────────────────────────────────

// healthCards is the grouped metric grid: 资源 (CPU, load, memory, swap),
// 存储 (disk, inode), 网络 (throughput, TCP) and 系统 (processes, failed units,
// OOM, open files). Each group folds, and the fold is remembered.
func (a *App) healthCards(c *ui.Context, t *ui.Theme, tb *terminalTab, snap proto.HealthSnapshot) {
	cur := *snap.Current
	loadPct := 0.0
	if cur.Cores > 0 {
		loadPct = cur.Load1 / float64(cur.Cores) * 100
	}
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		for _, g := range monitorGroups {
			a.monitorGroupHeader(c, t, g)
			if a.monitorGroupCollapsed(g.key) {
				continue
			}
			switch g.key {
			case "resource":
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					a.healthCard(c, t, tb, snap, "cpu", "CPU", fmt.Sprintf("%.1f%%", cur.CPUPct),
						cpuContextText(cur), cur.CPUPct)
					a.healthCard(c, t, tb, snap, "load1", tr("负载"), fmt.Sprintf("%.2f", cur.Load1),
						fmt.Sprintf(tr("%d 核 · 5m %.2f · 15m %.2f"), cur.Cores, cur.Load5, cur.Load15), loadPct)
					a.healthCard(c, t, tb, snap, "mem", tr("内存"),
						fmt.Sprintf("%.1f / %.1f GiB", float64(cur.MemUsedKB)/1024/1024, float64(cur.MemTotalKB)/1024/1024),
						memContextText(cur), cur.MemPct)
				})
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					a.healthCard(c, t, tb, snap, "swap", "Swap",
						fmt.Sprintf("%.1f / %.1f GiB", float64(cur.SwapUsedKB)/1024/1024, float64(cur.SwapTotalKB)/1024/1024),
						tr("交换分区"), cur.SwapPct)
				})
			case "storage":
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					mount := "—"
					if d, ok := cur.Busiest(); ok {
						mount = d.Mount
					}
					a.healthCard(c, t, tb, snap, "disk", tr("磁盘"), fmt.Sprintf("%.0f%%", cur.DiskPct), mount, cur.DiskPct)
					inodeMount := "—"
					if d, ok := cur.BusiestInode(); ok {
						inodeMount = d.Mount
					}
					a.healthCard(c, t, tb, snap, "inode", "Inode", fmt.Sprintf("%.0f%%", cur.InodePct), inodeMount, cur.InodePct)
				})
			case "network":
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					netValue, netSub := netCardValue(cur)
					a.healthCard(c, t, tb, snap, "net_rx", tr("网络"), netValue, netSub, -1)
					tcpValue, tcpSub := tcpCardValue(cur)
					a.healthCard(c, t, tb, snap, "tcp_est", "TCP", tcpValue, tcpSub, -1)
				})
			case "system":
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					a.healthCard(c, t, tb, snap, "procs", tr("进程"), procsCardValue(cur), tr("进程总数"), -1)
					a.healthCard(c, t, tb, snap, "failed_units", tr("失败单元"), failedCardValue(cur), tr("systemd failed"), -1)
					a.healthCard(c, t, tb, snap, "oom_kill", "OOM", oomCardValue(cur), tr("oom_kill 累计"), -1)
					a.healthCard(c, t, tb, snap, "fd", tr("打开文件"), fdCardValue(cur), tr("file-nr 已分配"), -1)
				})
			}
		}
	})
}

// monitorGroupHeader is the foldable group title.
func (a *App) monitorGroupHeader(c *ui.Context, t *ui.Theme, g monitorGroup) {
	arrow := "▾"
	if a.monitorGroupCollapsed(g.key) {
		arrow = "▸"
	}
	label := tr(g.label) + " " + arrow
	// Left aligned like the section titles around it (section() in settings.go),
	// not the centered look a bare ButtonBase gives.
	el := ui.ButtonBase(c.Key("mon:group:" + g.key)).Label(label).Height(controlH).Justify(ui.Start)
	el.Children(func() {
		ui.Text(c, label).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
	})
	if el.Clicked() {
		a.toggleMonitorGroup(g.key)
	}
}

// cpuContextText is the one-line context under the CPU value.
func cpuContextText(s health.Sample) string {
	if s.CPUUser == 0 && s.CPUSys == 0 && s.CPUIowait == 0 && s.CPUSteal == 0 {
		return fmt.Sprintf(tr("%d 核"), s.Cores)
	}
	return fmt.Sprintf(tr("%d 核 · 用户 %.1f · 系统 %.1f · 等待 %.1f · 窃取 %.1f"),
		s.Cores, s.CPUUser, s.CPUSys, s.CPUIowait, s.CPUSteal)
}

// memContextText is the memory detail line: available plus the cached,
// buffers and slab parts when the host answered them.
func memContextText(s health.Sample) string {
	base := fmt.Sprintf(tr("可用 %.1f GiB"), float64(s.MemAvailKB)/1024/1024)
	if s.MemCachedKB == 0 && s.MemBuffersKB == 0 && s.MemSlabKB == 0 {
		return base
	}
	return base + fmt.Sprintf(tr(" · 缓存 %.1f · 缓冲 %.1f · Slab %.1f GiB"),
		float64(s.MemCachedKB)/1024/1024, float64(s.MemBuffersKB)/1024/1024, float64(s.MemSlabKB)/1024/1024)
}

// netCardValue is the network card: the summed interface rates, or a dash when
// there is no rate yet (the first sample of a session has none: a 0 B/s would
// be a fabricated value).
func netCardValue(s health.Sample) (value, sub string) {
	rx, tx, ok := s.NetRate()
	if !ok {
		return "—", tr("等待下一个采样")
	}
	return fmt.Sprintf("↓ %s/s · ↑ %s/s", formatBps(rx), formatBps(tx)),
		fmt.Sprintf(tr("%d 个网卡"), len(s.Net))
}

// tcpCardValue is established / timewait / listen, or a dash when the host
// could not answer the socket block.
func tcpCardValue(s health.Sample) (value, sub string) {
	if s.TCP == nil {
		return "—", tr("该主机不支持")
	}
	return fmt.Sprintf("%d / %d / %d", s.TCP.Established, s.TCP.TimeWait, s.TCP.Listen),
		tr("已建立 / 等待关闭 / 监听")
}

func procsCardValue(s health.Sample) string {
	if !s.Supports("procs") || s.Procs == 0 {
		return "—"
	}
	return strconv.Itoa(s.Procs)
}

func failedCardValue(s health.Sample) string {
	if !s.Supports("failedunits") {
		return "—"
	}
	return strconv.Itoa(s.FailedUnits)
}

func oomCardValue(s health.Sample) string {
	if !s.Supports("vmstat") {
		return "—"
	}
	return strconv.FormatInt(s.OOMKill, 10)
}

func fdCardValue(s health.Sample) string {
	if s.Deep == nil {
		return "—"
	}
	return strconv.Itoa(s.Deep.OpenFiles)
}

// formatBps renders a byte-per-second rate compactly.
func formatBps(v float64) string {
	switch {
	case v >= 1024*1024*1024:
		return fmt.Sprintf("%.1f GiB", v/1024/1024/1024)
	case v >= 1024*1024:
		return fmt.Sprintf("%.1f MiB", v/1024/1024)
	case v >= 1024:
		return fmt.Sprintf("%.1f KiB", v/1024)
	default:
		return fmt.Sprintf("%.0f B", v)
	}
}

// healthCard is one metric: current value, threshold colour, the two deltas and
// a sparkline of the recent samples (or of the stored history in a historical
// range, broken at its gaps). pct < 0 means "not a percentage": no meter.
func (a *App) healthCard(c *ui.Context, t *ui.Theme, tb *terminalTab, snap proto.HealthSnapshot, field, title, value, sub string, pct float64) {
	color := t.Text
	if pct >= 0 {
		color = levelColor(pct, snap.Thresholds, t)
	}
	ui.Column(c).Grow(1).Padding(14).Radius(radiusCard).Gap(6).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(fontPage).Bold().TextColor(color)
		if pct >= 0 {
			a.meter(c, t, int(pct), color)
		}
		if delta := deltaSub(snap, field); delta != "" {
			ui.Text(c, delta).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Text(c, sub).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		a.sparkFor(c, t, tb, field, color)
	})
}

// ── filesystems ─────────────────────────────────────────────────────────────

// healthDisks lists the filesystems with usage and inode pressure. The table
// header sorts (pct | inode | mount) and more than monitorDiskLimit mounts
// fold behind a toggle.
func (a *App) healthDisks(c *ui.Context, t *ui.Theme, tb *terminalTab, snap proto.HealthSnapshot) {
	cur := *snap.Current
	if len(cur.Disks) == 0 {
		return
	}
	section(c, t, tr("文件系统"))
	a.diskSortHeader(c, t, tb)
	disks := sortDisks(cur.Disks, tb.monitorPane.diskSort)
	shown := disks
	folded := 0
	if !tb.monitorPane.disksOpen && len(disks) > monitorDiskLimit {
		shown = disks[:monitorDiskLimit]
		folded = len(disks) - monitorDiskLimit
	}
	for _, dk := range shown {
		ui.Column(c).Gap(4).Children(func() {
			ui.Row(c).Gap(gapSmall).Children(func() {
				ui.Text(c, dk.Mount).Font(mono).FontSize(fontSmall)
				ui.Spacer(c)
				ui.Textf(c, "%s / %s", gib(dk.UsedKB), gib(dk.TotalKB)).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
				if dk.Inodes > 0 {
					ui.Textf(c, tr("Inode %.0f%%"), dk.InodePct).Font(mono).FontSize(fontMicro).
						TextColor(levelColor(dk.InodePct, snap.Thresholds, t))
				}
				ui.Textf(c, "%.0f%%", dk.Pct).Font(mono).FontSize(fontSmall).
					TextColor(levelColor(dk.Pct, snap.Thresholds, t))
			})
			a.meter(c, t, int(dk.Pct), levelColor(dk.Pct, snap.Thresholds, t))
		})
	}
	if folded > 0 || tb.monitorPane.disksOpen && len(disks) > monitorDiskLimit {
		label := fmt.Sprintf(tr("展开其余 %d 个"), folded)
		if folded == 0 {
			label = tr("折叠")
		}
		el := ui.ButtonBase(c.Key("mon:disks-toggle")).Label(label).Height(controlH)
		buttonText(c, el, label, t.Text)
		if el.Clicked() {
			tb.monitorPane.disksOpen = !tb.monitorPane.disksOpen
		}
	}
}

// diskSortHeader is the clickable table header.
func (a *App) diskSortHeader(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		for _, col := range []struct{ key, label string }{
			{"mount", tr("挂载点")}, {"pct", tr("占用")}, {"inode", "Inode"},
		} {
			arrow := ""
			if tb.monitorPane.diskSort == col.key {
				arrow = " ▾"
			} else if tb.monitorPane.diskSort == "" && col.key == "pct" {
				arrow = " ▾"
			}
			label := col.label + arrow
			el := ui.ButtonBase(c.Key("mon:sort:" + col.key)).Label(label).Height(controlH)
			buttonText(c, el, label, t.TextMuted)
			if el.Clicked() {
				tb.monitorPane.diskSort = col.key
			}
		}
	})
}

// sortDisks orders the filesystems by the chosen column, busiest first for the
// two percentage columns. An empty key means pct.
func sortDisks(disks []health.Disk, by string) []health.Disk {
	out := append([]health.Disk(nil), disks...)
	switch by {
	case "mount":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Mount < out[j].Mount })
	case "inode":
		sort.SliceStable(out, func(i, j int) bool { return out[i].InodePct > out[j].InodePct })
	default:
		sort.SliceStable(out, func(i, j int) bool { return out[i].Pct > out[j].Pct })
	}
	return out
}

func gib(kb int64) string {
	return fmt.Sprintf("%.1f GiB", float64(kb)/1024/1024)
}

// ── deep sampling ───────────────────────────────────────────────────────────

// healthDeep renders the deep-sampling section. Without a deep sample it says
// so instead of showing zeros.
func (a *App) healthDeep(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot) {
	cur := *snap.Current
	section(c, t, tr("深度采样"))
	if cur.Deep == nil {
		ui.Text(c, tr("未启用深度采样")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	d := cur.Deep
	if d.OpenFiles > 0 {
		ui.Textf(c, tr("打开文件句柄 %d"), d.OpenFiles).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
	}
	if len(d.TopCPU) > 0 {
		a.procRows(c, t, tr("进程（按 CPU）"), d.TopCPU)
	}
	if len(d.TopMem) > 0 {
		a.procRows(c, t, tr("进程（按内存）"), d.TopMem)
	}
	if len(d.DiskIO) > 0 {
		ui.Text(c, tr("磁盘 IO")).FontSize(fontSmall).TextColor(t.TextMuted)
		for _, io := range d.DiskIO {
			ui.Textf(c, "%s 读 %s/s · 写 %s/s · 繁忙 %.0f%%", io.Dev, formatBps(io.ReadBps), formatBps(io.WriteBps), io.UtilPct).
				Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	}
	if len(d.Unsupported) > 0 {
		ui.Text(c, tr("深度采样不支持：")+strings.Join(d.Unsupported, " · ")).FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

func (a *App) procRows(c *ui.Context, t *ui.Theme, title string, procs []health.Proc) {
	ui.Text(c, title).FontSize(fontSmall).TextColor(t.TextMuted)
	for _, p := range procs {
		ui.Row(c).Gap(gapSmall).Children(func() {
			ui.Textf(c, "%d", p.PID).Font(mono).FontSize(fontMicro).Width(56).TextColor(t.TextMuted)
			ui.Text(c, p.Comm).Font(mono).FontSize(fontMicro).Grow(1)
			ui.Textf(c, "%.1f%%", p.CPUPct).Font(mono).FontSize(fontMicro).Width(56).TextAlign(ui.End)
			ui.Textf(c, "%.1f%%", p.MemPct).Font(mono).FontSize(fontMicro).Width(56).TextAlign(ui.End).TextColor(t.TextMuted)
		})
	}
}

// ── footer ──────────────────────────────────────────────────────────────────

// healthFooter is the one-line summary: uptime, users, services, the three-
// state of the recording and the reason a partial collection gave.
func (a *App) healthFooter(c *ui.Context, t *ui.Theme, tb *terminalTab, snap proto.HealthSnapshot) {
	cur := *snap.Current
	ui.Column(c).Gap(2).Children(func() {
		if cur.UptimeS > 0 || cur.Users > 0 {
			ui.Textf(c, tr("%s · %d 个登录用户"), formatDuration(time.Duration(cur.UptimeS)*time.Second), cur.Users).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if len(cur.Services) > 0 {
			var parts []string
			for _, sv := range cur.Services {
				parts = append(parts, sv.Name+" "+serviceStateText(sv.State))
			}
			ui.Text(c, strings.Join(parts, " · ")).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if hist := tb.monitorPane.history; hist != nil {
			ui.Text(c, coverageStateText(hist.Coverage.State)).FontSize(fontMicro).
				TextColor(coverageStateColor(hist.Coverage.State, t))
		}
		if snap.Reason != "" {
			ui.Text(c, snap.Reason).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Textf(c, tr("数据来源：%s"), healthSourceText(snap.Source)).FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

// serviceStateText words one unit's state. "unknown" is the collector
// saying the host has no such unit (LoadState not-found) or no systemd at
// all: it is shown as unknown, never as "not running" (issue #21).
func serviceStateText(state string) string {
	switch state {
	case "active":
		return tr("运行中")
	case "inactive":
		return tr("未运行")
	case "failed":
		return tr("失败")
	case "unknown", "not-found":
		return tr("未知")
	default:
		// activating/deactivating/reloading/maintenance: no answer yet.
		return tr("未知")
	}
}

// meter is a 6px bar, filled by pct.
func (a *App) meter(c *ui.Context, t *ui.Theme, pct int, color ui.Color) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	ui.Row(c).FillWidth().Height(6).Radius(3).Background(t.SurfacePressed).Children(func() {
		w := float32(pct)
		if pct > 0 && w < 2 {
			w = 2
		}
		ui.Box(c).WidthPercent(w).Height(6).Radius(3).Background(color)
	})
}

// monitorColor paints a sampled line: section headers muted, a nearly full disk
// or memory red, a filling one amber.
func monitorColor(line string, t *ui.Theme) ui.Color {
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "## "):
		return t.TextMuted
	case strings.HasPrefix(trimmed, "Mem:"):
		pct := memPercent(trimmed)
		if pct >= 90 {
			return t.Danger
		}
		if pct >= 80 {
			return t.Warning
		}
	case strings.HasPrefix(trimmed, "/"):
		pct := lastPercent(trimmed)
		if pct >= 90 {
			return t.Danger
		}
		if pct >= 80 {
			return t.Warning
		}
	}
	return t.Text
}

// lastPercent reads the last "N%" of a line, -1 when there is none.
func lastPercent(s string) int {
	end := strings.LastIndexByte(s, '%')
	if end <= 0 {
		return -1
	}
	start := end
	for start > 0 && s[start-1] >= '0' && s[start-1] <= '9' {
		start--
	}
	n, err := strconv.Atoi(s[start:end])
	if err != nil {
		return -1
	}
	return n
}

// memPercent reads free(1)'s "Mem: total used ..." line.
func memPercent(line string) int {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return -1
	}
	total, err1 := strconv.ParseFloat(fields[1], 64)
	used, err2 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil || total <= 0 {
		return -1
	}
	return int(used * 100 / total)
}

// usageColor marks a percentage as it fills up (kept for the raw fallback and
// its test).
func usageColor(pct int, t *ui.Theme) ui.Color {
	switch {
	case pct >= 90:
		return t.Danger
	case pct >= 80:
		return t.Warning
	}
	return t.Text
}
