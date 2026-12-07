package gui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// monitorPane is the详情 pane. Sampling itself lives in the daemon, behind the
// session: the pane renders the snapshot the session's sampler keeps, so it
// keeps showing data while the connection is alive and stops when it closes.
type monitorPane struct {
	open bool
	text string
	err  string
	busy bool
	at   time.Time
	snap *proto.HealthSnapshot
}

func (a *App) showMonitor(tb *terminalTab) {
	mp := &tb.monitorPane
	tb.filesPane.open = false
	tb.forwardPane.open = false
	mp.open = true
	a.refreshHealth(tb)
	a.invalidate()
}

func (a *App) stopMonitor(tb *terminalTab) {
	tb.monitorPane.open = false
}

// refreshMonitor is the F5 shortcut's entry point: samples now, then lets the
// watcher pick the snapshot up.
func (a *App) refreshMonitor(_ context.Context, tb *terminalTab) {
	a.requestHealthSample(tb)
}

// monitorData is a parsed sample. raw keeps the output for a machine whose
// tools print something unexpected, so the pane never shows nothing.
type monitorData struct {
	uptime                      string
	load                        []string
	cores                       int
	memTotal, memUsed, memAvail int
	disks                       []diskStat
	procs                       []procStat
	users                       []string
	raw                         string
}

type diskStat struct {
	mount, size, used, avail string
	pct                      int
}

type procStat struct {
	pid, comm, cpu, mem string
}

func parseMonitor(output string) *monitorData {
	d := &monitorData{raw: strings.TrimRight(output, "\n")}
	sections := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "## ") {
			cur = strings.TrimSpace(line[3:])
			continue
		}
		if cur != "" && strings.TrimSpace(line) != "" {
			sections[cur] = append(sections[cur], line)
		}
	}
	if ls := sections["uptime"]; len(ls) > 0 {
		d.uptime = strings.TrimSpace(ls[0])
	}
	if ls := sections["load"]; len(ls) > 0 {
		if f := strings.Fields(ls[0]); len(f) >= 3 {
			d.load = f[:3]
		}
	}
	if ls := sections["cores"]; len(ls) > 0 {
		d.cores, _ = strconv.Atoi(strings.TrimSpace(ls[0]))
	}
	for _, line := range sections["memory"] {
		f := strings.Fields(line)
		if len(f) >= 7 && f[0] == "Mem:" {
			d.memTotal, _ = strconv.Atoi(f[1])
			d.memUsed, _ = strconv.Atoi(f[2])
			d.memAvail, _ = strconv.Atoi(f[6])
			break
		}
	}
	for i, line := range sections["disk"] {
		if i == 0 {
			continue // the header
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		pct, err := strconv.Atoi(strings.TrimSuffix(f[4], "%"))
		if err != nil {
			continue
		}
		d.disks = append(d.disks, diskStat{
			mount: f[5], size: f[1], used: f[2], avail: f[3], pct: pct,
		})
	}
	if ls := sections["topcpu"]; len(ls) > 1 {
		for _, line := range ls[1:] {
			f := strings.Fields(line)
			if len(f) < 4 {
				continue
			}
			d.procs = append(d.procs, procStat{pid: f[0], comm: f[1], cpu: f[2], mem: f[3]})
		}
	}
	d.users = sections["who"]
	return d
}

func (d *monitorData) empty() bool {
	return d.uptime == "" && len(d.load) == 0 && d.memTotal == 0 &&
		len(d.disks) == 0 && len(d.procs) == 0 && len(d.users) == 0
}

// usageColor marks a percentage as it fills up.
func usageColor(pct int, t *ui.Theme) ui.Color {
	switch {
	case pct >= 90:
		return t.Danger
	case pct >= 80:
		return t.Warning
	}
	return t.Text
}

func (a *App) monitorView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		a.monitorHeader(c, t, tb)
		a.healthBanner(c, t, tb)
		snap := tb.health
		if snap == nil || snap.Current == nil {
			a.monitorLegacy(c, t, tb)
			return
		}
		ui.Scroll(c).Grow(1).Gap(gapMid).Children(func() {
			a.healthTopChanges(c, t, *snap)
			a.healthCards(c, t, *snap)
			a.healthDisks(c, t, *snap)
			a.healthFooter(c, t, *snap)
		})
	})
}

// monitorHeader is the one line above the panel: title, connection state and
// the collection metadata.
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
			a.requestHealthSample(tb)
		})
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
	if tb.monitorPane.err != "" {
		ui.Text(c, tb.monitorPane.err).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// monitorLegacy renders a raw sample: a machine whose collection is not
// supported, or a pane filled by a test with plain text.
func (a *App) monitorLegacy(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	mp := &tb.monitorPane
	if mp.text == "" {
		ui.Text(c, tr("还没有数据。")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	d := parseMonitor(mp.text)
	ui.Scroll(c).Grow(1).Gap(gapMid).Children(func() {
		if d.empty() {
			// A machine whose tools print something else: show its output as
			// it came, colouring what can be recognised.
			for _, line := range strings.Split(strings.TrimRight(mp.text, "\n"), "\n") {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).TextColor(monitorColor(line, t))
			}
			return
		}
		a.metricCards(c, t, d)
		if d.uptime != "" || len(d.users) > 0 {
			ui.Textf(c, tr("%s · %d 个登录用户"), strings.TrimSpace(d.uptime), len(d.users)).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if len(d.disks) > 1 {
			section(c, t, tr("文件系统"))
			for _, dk := range d.disks {
				a.diskRow(c, t, dk)
			}
		}
		if len(d.procs) > 0 {
			section(c, t, tr("进程（按 CPU）"))
			a.procTable(c, t, d.procs)
		}
		if len(d.users) > 0 {
			section(c, t, tr("登录用户"))
			for _, u := range d.users {
				ui.Text(c, u).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		}
	})
}

// healthCards is the structured metric grid: CPU, load, memory and swap in
// one row, the busiest disk and inode usage in the next.
func (a *App) healthCards(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot) {
	cur := *snap.Current
	loadPct := 0.0
	if cur.Cores > 0 {
		loadPct = cur.Load1 / float64(cur.Cores) * 100
	}
	ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
		a.healthCard(c, t, snap, "cpu", "CPU", fmt.Sprintf("%.1f%%", cur.CPUPct),
			fmt.Sprintf(tr("%d 核"), cur.Cores), cur.CPUPct)
		a.healthCard(c, t, snap, "load1", tr("负载"), fmt.Sprintf("%.2f", cur.Load1),
			fmt.Sprintf(tr("%d 核 · 5m %.2f · 15m %.2f"), cur.Cores, cur.Load5, cur.Load15), loadPct)
		a.healthCard(c, t, snap, "mem", tr("内存"),
			fmt.Sprintf("%.1f / %.1f GiB", float64(cur.MemUsedKB)/1024/1024, float64(cur.MemTotalKB)/1024/1024),
			fmt.Sprintf(tr("可用 %.1f GiB"), float64(cur.MemAvailKB)/1024/1024), cur.MemPct)
	})
	ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
		a.healthCard(c, t, snap, "swap", "Swap",
			fmt.Sprintf("%.1f / %.1f GiB", float64(cur.SwapUsedKB)/1024/1024, float64(cur.SwapTotalKB)/1024/1024),
			tr("交换分区"), cur.SwapPct)
		mount := "—"
		if d, ok := cur.Busiest(); ok {
			mount = d.Mount
		}
		a.healthCard(c, t, snap, "disk", tr("磁盘"), fmt.Sprintf("%.0f%%", cur.DiskPct), mount, cur.DiskPct)
		inodeMount := "—"
		if d, ok := cur.BusiestInode(); ok {
			inodeMount = d.Mount
		}
		a.healthCard(c, t, snap, "inode", "Inode", fmt.Sprintf("%.0f%%", cur.InodePct), inodeMount, cur.InodePct)
	})
}

// healthCard is one metric: current value, threshold colour, the two deltas and
// a sparkline of the recent samples.
func (a *App) healthCard(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot, field, title, value, sub string, pct float64) {
	color := levelColor(pct, snap.Thresholds, t)
	ui.Column(c).Grow(1).Padding(14).Radius(radiusCard).Gap(6).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(fontPage).Bold().TextColor(color)
		a.meter(c, t, int(pct), color)
		if delta := deltaSub(snap, field); delta != "" {
			ui.Text(c, delta).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Text(c, sub).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		a.sparkline(c, t, seriesFor(snap.Samples, field), color)
	})
}

// healthDisks lists every filesystem with usage and inode pressure.
func (a *App) healthDisks(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot) {
	cur := *snap.Current
	if len(cur.Disks) == 0 {
		return
	}
	section(c, t, tr("文件系统"))
	for _, dk := range cur.Disks {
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
}

func gib(kb int64) string {
	return fmt.Sprintf("%.1f GiB", float64(kb)/1024/1024)
}

// healthFooter is the one-line summary: uptime, users, services and the reason
// a partial collection gave.
func (a *App) healthFooter(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot) {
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
		if snap.Reason != "" {
			ui.Text(c, snap.Reason).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Textf(c, tr("数据来源：%s"), healthSourceText(snap.Source)).FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func serviceStateText(state string) string {
	switch state {
	case "active":
		return tr("运行中")
	case "inactive":
		return tr("未运行")
	case "failed":
		return tr("失败")
	default:
		return tr("未知")
	}
}

// metricCards is the top row: load, memory, the busiest disk.
func (a *App) metricCards(c *ui.Context, t *ui.Theme, d *monitorData) {
	ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
		// Load, against the core count.
		loadPct, loadValue, loadSub := -1, "—", ""
		if len(d.load) > 0 {
			loadValue = d.load[0]
			loadSub = "5m " + d.load[1] + " · 15m " + d.load[2]
			if d.cores > 0 {
				if f, err := strconv.ParseFloat(d.load[0], 64); err == nil {
					loadPct = int(f / float64(d.cores) * 100)
				}
				loadSub = strconv.Itoa(d.cores) + tr(" 核 · ") + loadSub
			}
		}
		a.metricCard(c, t, tr("负载"), loadValue, loadSub, loadPct)

		memPct, memValue, memSub := -1, "—", ""
		if d.memTotal > 0 {
			memPct = d.memUsed * 100 / d.memTotal
			memValue = fmt.Sprintf("%.1f / %.1f GiB",
				float64(d.memUsed)/1024, float64(d.memTotal)/1024)
			memSub = fmt.Sprintf(tr("可用 %.1f GiB"), float64(d.memAvail)/1024)
		}
		a.metricCard(c, t, tr("内存"), memValue, memSub, memPct)

		diskPct, diskValue, diskSub := -1, "—", ""
		if len(d.disks) > 0 {
			dk := d.disks[0]
			for _, other := range d.disks {
				if other.pct > dk.pct {
					dk = other
				}
			}
			diskPct, diskValue, diskSub = dk.pct, strconv.Itoa(dk.pct)+"%", dk.mount
		}
		a.metricCard(c, t, tr("磁盘"), diskValue, diskSub, diskPct)
	})
}

func (a *App) metricCard(c *ui.Context, t *ui.Theme, title, value, sub string, pct int) {
	ui.Column(c).Grow(1).Padding(14).Radius(radiusCard).Gap(6).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(fontPage).Bold()
		if pct >= 0 {
			a.meter(c, t, pct, usageColor(pct, t))
		}
		if sub != "" {
			ui.Text(c, sub).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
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

func (a *App) diskRow(c *ui.Context, t *ui.Theme, dk diskStat) {
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(gapSmall).Children(func() {
			ui.Text(c, dk.mount).Font(mono).FontSize(fontSmall)
			ui.Spacer(c)
			ui.Textf(c, "%s / %s", dk.used, dk.size).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Textf(c, "%d%%", dk.pct).Font(mono).FontSize(fontSmall).TextColor(usageColor(dk.pct, t))
		})
		a.meter(c, t, dk.pct, usageColor(dk.pct, t))
	})
}

func (a *App) procTable(c *ui.Context, t *ui.Theme, procs []procStat) {
	row := func(pid, comm, cpu, mem string, color ui.Color) {
		ui.Row(c).Gap(gapSmall).Children(func() {
			ui.Text(c, pid).Font(mono).FontSize(fontSmall).Width(56).TextColor(t.TextMuted)
			ui.Text(c, comm).Font(mono).FontSize(fontSmall).Grow(1).TextColor(color)
			ui.Text(c, cpu).Font(mono).FontSize(fontSmall).Width(56).TextAlign(ui.End).TextColor(t.Text)
			ui.Text(c, mem).Font(mono).FontSize(fontSmall).Width(56).TextAlign(ui.End).TextColor(t.TextMuted)
		})
	}
	ui.Column(c).Gap(2).Children(func() {
		row("PID", "COMMAND", "CPU%", "MEM%", t.TextMuted)
		ui.Box(c).Height(1).FillWidth().Background(t.Border)
		for _, p := range procs {
			color := t.Text
			if f, err := strconv.ParseFloat(p.cpu, 64); err == nil && f >= 50 {
				color = t.Warning
			}
			row(p.pid, p.comm, p.cpu, p.mem, color)
		}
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
