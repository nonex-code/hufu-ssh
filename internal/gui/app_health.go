package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Health export formats.
const (
	healthExportJSON = "json"
	healthExportCSV  = "csv"
)

// errNotificationsUnsupported is the fallback when the platform cannot show a
// desktop notification: the in-app banner is then the only notice.
var errNotificationsUnsupported = errors.New("system notifications are not available")

// systemNotify is the one place the window talks to the desktop notifier.
// Tests swap it to exercise the failure path.
var systemNotify = defaultSystemNotify

func defaultSystemNotify(opts mygo.NotificationOptions) error {
	if !mygo.NotificationsSupported() {
		return errNotificationsUnsupported
	}
	mygo.NewNotification(opts).Show()
	return nil
}

// startHealthWatch polls the daemon-side sampler of a live session, so the
// panel and the alert banner update without the window ever sampling on its
// own. It stops with the tab (stopHealthWatch) and keeps nothing after it.
func (a *App) startHealthWatch(tb *terminalTab) {
	if tb.shell == nil || tb.healthStop != nil {
		return
	}
	interval := tb.shell.HealthInterval()
	if interval < time.Second {
		interval = time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	tb.healthStop = cancel
	go a.watchHealth(ctx, tb, interval)
}

// stopHealthWatch releases the watcher of a tab.
func (a *App) stopHealthWatch(tb *terminalTab) {
	if tb.healthStop != nil {
		tb.healthStop()
		tb.healthStop = nil
	}
	tb.health = nil
	tb.healthSeen = nil
	tb.monitorPane.snap = nil
}

func (a *App) watchHealth(ctx context.Context, tb *terminalTab, interval time.Duration) {
	a.onMain(func() { a.refreshHealth(tb) })
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.onMain(func() { a.refreshHealth(tb) })
		}
	}
}

// refreshHealth reads the session's in-memory snapshot. It never touches the
// network: the daemon sampler has already done that.
func (a *App) refreshHealth(tb *terminalTab) {
	if tb == nil || tb.shell == nil || tb.closed {
		return
	}
	snap := tb.shell.HealthSnapshot()
	tb.health = &snap
	tb.healthAt = time.Now()
	tb.monitorPane.snap = &snap
	tb.monitorPane.busy = false
	a.presentHealthAlerts(tb, snap)
	a.invalidate()
}

// requestHealthSample asks the daemon sampler for a round now; the next
// refresh shows it.
func (a *App) requestHealthSample(tb *terminalTab) {
	if tb.shell == nil {
		return
	}
	tb.shell.SampleHealthNow()
	tb.monitorPane.busy = true
	a.invalidate()
}

// presentHealthAlerts notifies only freshly fired alerts, once per incident.
// A recovery forgets the key, so the next incident can notify again (the
// daemon's cooldown still applies).
func (a *App) presentHealthAlerts(tb *terminalTab, snap proto.HealthSnapshot) {
	active := map[string]bool{}
	for _, al := range snap.Alerts {
		if !al.Cleared {
			active[health.Key(al.Kind, al.Target)] = true
		}
	}
	for key := range tb.healthSeen {
		if !active[key] {
			delete(tb.healthSeen, key)
		}
	}
	for _, al := range snap.Alerts {
		if !al.Fresh || al.Cleared {
			continue
		}
		key := health.Key(al.Kind, al.Target)
		if tb.healthSeen[key] {
			continue
		}
		if tb.healthSeen == nil {
			tb.healthSeen = map[string]bool{}
		}
		tb.healthSeen[key] = true
		a.notifyAlert(tb, al, snap.Notify)
	}
}

// notifyAlert shows the alert in the app, and on the desktop when the user
// opted in. A notifier failure falls back to the in-app line, never to silence.
func (a *App) notifyAlert(tb *terminalTab, al health.Alert, desktop bool) {
	text := tr("健康提醒：") + alertText(al)
	a.flash = text
	a.flashStyle = flashWarning

	if a.win == nil || !desktop {
		return // in-app only: no window, or the host did not opt in
	}
	if err := systemNotify(mygo.NotificationOptions{
		ID:    "hufu-health-" + tb.host + "-" + health.Key(al.Kind, al.Target),
		Title: tr("虎符 · ") + tb.host,
		Body:  alertText(al) + "\n" + alertProvenance(al),
		Group: "hufu-health",
	}); err != nil {
		a.flash = text + tr("（系统通知失败：") + err.Error() + tr("）")
	}
}

// alertText is the localized one-line description of an alert.
func alertText(al health.Alert) string {
	var text string
	switch al.Kind {
	case health.AlertDisk:
		text = fmt.Sprintf(tr("磁盘 %s 使用率 %.0f%%"), al.Target, al.Value)
	case health.AlertMemory:
		text = fmt.Sprintf(tr("内存使用率 %.0f%%"), al.Value)
	case health.AlertService:
		text = fmt.Sprintf(tr("关键服务 %s 未运行"), al.Target)
	case health.AlertConnection:
		text = tr("连接已中断")
	default:
		text = al.Message
	}
	if al.Cleared {
		text += tr("（已恢复）")
	}
	return text
}

// alertProvenance is the sample time, connection state and data source the
// alert must show (F3.3.4).
func alertProvenance(al health.Alert) string {
	at := al.SampleTime
	if at.IsZero() {
		at = al.At
	}
	return fmt.Sprintf(tr("采样 %s · %s · 数据来源 %s"),
		at.Format("15:04:05"), healthStateText(al.ConnectionState), healthSourceText(al.Source))
}

// healthSourceText localizes the sampler's provenance string.
func healthSourceText(source string) string {
	switch source {
	case "daemon session sampler":
		return tr("会话采集器")
	case "on-demand ssh_sample":
		return tr("按需采样")
	default:
		return source
	}
}

// healthStateText localizes a connection state.
func healthStateText(state string) string {
	switch state {
	case health.StateConnected:
		return tr("已连接")
	case health.StateSampling:
		return tr("采样中")
	case health.StateDisconnected:
		return tr("连接中断")
	case health.StateNoSession:
		return tr("无活跃会话")
	default:
		return state
	}
}

// healthStateColor paints the state chip.
func healthStateColor(state string, t *ui.Theme) ui.Color {
	switch state {
	case health.StateConnected:
		return t.Success
	case health.StateSampling:
		return t.TextMuted
	case health.StateDisconnected:
		return t.Danger
	default:
		return t.Warning
	}
}

// healthStatusText summarizes the collection status.
func healthStatusText(status string) string {
	switch status {
	case health.StatusOK:
		return tr("采集正常")
	case health.StatusPartial:
		return tr("部分指标缺失")
	case health.StatusUnsupported:
		return tr("该主机系统不支持完整采集")
	case health.StatusError:
		return tr("采集失败")
	case health.StatusSampling:
		return tr("采样中")
	case health.StatusNoSession:
		return tr("没有活跃会话")
	default:
		return status
	}
}

// levelColor colours a percentage by the configured thresholds.
func levelColor(pct float64, th health.Thresholds, t *ui.Theme) ui.Color {
	switch th.Level(pct) {
	case health.LevelCrit:
		return t.Danger
	case health.LevelWarn:
		return t.Warning
	default:
		return t.Text
	}
}

// healthFieldLabel localizes a delta field.
func healthFieldLabel(field string) string {
	switch field {
	case "cpu":
		return "CPU"
	case "load1":
		return tr("负载")
	case "mem":
		return tr("内存")
	case "swap":
		return tr("Swap")
	case "disk":
		return tr("磁盘")
	case "inode":
		return tr("Inode")
	case "uptime":
		return tr("运行时长")
	default:
		return field
	}
}

// formatDelta renders a signed change with the field's unit.
func formatDelta(field, unit string, v float64) string {
	sign := "+"
	if v < 0 {
		sign = "−"
		v = -v
	}
	if v == 0 {
		sign = ""
	}
	switch unit {
	case "%":
		return fmt.Sprintf("%s%.1f%%", sign, v)
	case "s":
		return sign + formatDuration(time.Duration(v)*time.Second)
	default:
		if field == "load1" {
			return fmt.Sprintf("%s%.2f", sign, v)
		}
		return fmt.Sprintf("%s%.1f", sign, v)
	}
}

func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d >= 24*time.Hour {
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// fieldDelta finds the delta for a field.
func fieldDelta(snap proto.HealthSnapshot, field string) *health.Delta {
	for i := range snap.Deltas {
		if snap.Deltas[i].Field == field {
			return &snap.Deltas[i]
		}
	}
	return nil
}

// deltaSub is the two-line change summary of one metric: since the previous
// sample and since the session started.
func deltaSub(snap proto.HealthSnapshot, field string) string {
	d := fieldDelta(snap, field)
	if d == nil {
		return ""
	}
	return fmt.Sprintf(tr("上次 %s · 会话 %s"),
		formatDelta(field, d.Unit, d.SincePrev),
		formatDelta(field, d.Unit, d.SinceStart))
}

// seriesFor extracts one metric over the buffered samples.
func seriesFor(samples []health.Sample, field string) []float64 {
	out := make([]float64, 0, len(samples))
	for _, s := range samples {
		switch field {
		case "cpu":
			out = append(out, s.CPUPct)
		case "load1":
			out = append(out, s.Load1)
		case "mem":
			out = append(out, s.MemPct)
		case "swap":
			out = append(out, s.SwapPct)
		case "disk":
			out = append(out, s.DiskPct)
		case "inode":
			out = append(out, s.InodePct)
		case "uptime":
			out = append(out, float64(s.UptimeS))
		}
	}
	return out
}

// sparkPoint is one point of a sparkline, in the drawing box's coordinates.
type sparkPoint struct {
	X, Y float32
}

// sparkPoints maps the last n values into a w×h box. The scale is the series
// maximum (at least 1), so an idle host does not look like a flat line at zero
// amplitude while a busy one fills the box.
func sparkPoints(values []float64, w, h float32) []sparkPoint {
	if len(values) == 0 {
		return nil
	}
	max := 1.0
	for _, v := range values {
		if v > max {
			max = v
		}
	}
	pts := make([]sparkPoint, len(values))
	for i, v := range values {
		x := float32(0)
		if len(values) > 1 {
			x = float32(i) * w / float32(len(values)-1)
		}
		y := h - float32(v/max)*h
		if y < 0 {
			y = 0
		}
		if y > h {
			y = h
		}
		pts[i] = sparkPoint{X: x, Y: y}
	}
	return pts
}

// sparkline draws the last points of one metric.
func (a *App) sparkline(c *ui.Context, t *ui.Theme, values []float64, color ui.Color) {
	pts := sparkPoints(values, 100, 1)
	ui.Box(c).FillWidth().Height(22).Draw(func(p *ui.Painter, r ui.Rect) {
		if len(pts) < 2 {
			return
		}
		for i := 1; i < len(pts); i++ {
			p.Line(
				r.X+r.W*pts[i-1].X/100, r.Y+r.H*pts[i-1].Y,
				r.X+r.W*pts[i].X/100, r.Y+r.H*pts[i].Y,
				1.2, color,
			)
		}
	})
}

// healthBanner is the in-app alert strip above the pane (F3.3.2). It shows the
// two most urgent active alerts with their provenance.
func (a *App) healthBanner(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	snap := tb.health
	if snap == nil {
		return
	}
	var active []health.Alert
	for _, al := range snap.Alerts {
		if !al.Cleared {
			active = append(active, al)
		}
	}
	if len(active) == 0 {
		return
	}
	ui.Column(c).FillWidth().Padding(12, 8).Radius(radiusCard).Background(t.Surface).
		Border(1, t.Danger).Gap(3).Children(func() {
		for i, al := range active {
			if i >= 2 {
				break
			}
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
				ui.Text(c, alertText(al)).FontSize(fontSmall).TextColor(t.Danger)
				ui.Spacer(c)
				ui.Text(c, alertProvenance(al)).FontSize(fontMicro).TextColor(t.TextMuted)
			})
		}
		if len(active) > 2 {
			ui.Textf(c, tr("另有 %d 条提醒"), len(active)-2).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
}

// healthTopChanges pins the three biggest changes at the top of the panel.
func (a *App) healthTopChanges(c *ui.Context, t *ui.Theme, snap proto.HealthSnapshot) {
	top := health.TopChanges(snap.Deltas, 3)
	if len(top) == 0 {
		return
	}
	ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
		for _, d := range top {
			ui.Column(c).Padding(12, 8).Radius(radiusCard).Background(t.Surface).Border(1, t.Border).Gap(2).Children(func() {
				ui.Text(c, healthFieldLabel(d.Field)).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.Text(c, formatDelta(d.Field, d.Unit, d.SincePrev)).FontSize(fontCard).Bold().
					TextColor(t.Accent)
				ui.Textf(c, tr("会话 %s"), formatDelta(d.Field, d.Unit, d.SinceStart)).
					FontSize(fontMicro).TextColor(t.TextMuted)
			})
		}
	})
}

// exportHealth asks for a destination and writes the current session's samples
// as JSON or CSV.
func (a *App) exportHealth(tb *terminalTab, format string) {
	if tb.health == nil || tb.health.Current == nil {
		a.flash = tr("还没有可导出的采样")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	data, err := healthExportBytes(*tb.health, format)
	if err != nil {
		a.flash = tr("导出失败：") + err.Error()
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	name := fmt.Sprintf("health-%s-%s.%s", tb.host, time.Now().Format("20060102-150405"), format)
	filters := []mygo.FileFilter{{Name: strings.ToUpper(format), Extensions: []string{format}}}
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.window(),
			Title:       tr("导出采样"),
			DefaultPath: name,
			Filters:     filters,
		})
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			a.onMain(func() {
				a.flash = tr("导出失败：") + err.Error()
				a.flashStyle = flashWarning
				a.invalidate()
			})
			return
		}
		a.onMain(func() {
			a.flash = tr("已导出到 ") + shortenHome(path)
			a.flashStyle = flashSuccess
			a.invalidate()
		})
	}()
}

// healthExportBytes is the pure part of the export, so the format can be
// tested without a file dialog.
func healthExportBytes(snap proto.HealthSnapshot, format string) ([]byte, error) {
	switch format {
	case healthExportCSV:
		return health.SamplesCSV(snap.Samples)
	case healthExportJSON:
		return health.SnapshotJSON(snap)
	default:
		return nil, fmt.Errorf("unknown export format %q", format)
	}
}

// exportButtons are the JSON/CSV pair in the monitor toolbar.
func (a *App) exportButtons(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	a.stripButton(c, t, "mon:export-json", "download", tr("导出 JSON"), t.TextMuted, func() {
		a.exportHealth(tb, healthExportJSON)
	})
	a.stripButton(c, t, "mon:export-csv", "download", tr("导出 CSV"), t.TextMuted, func() {
		a.exportHealth(tb, healthExportCSV)
	})
}
