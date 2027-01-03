package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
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

// startHealthWatch refreshes the tab's health on the configured interval
// (defaults.health.interval from the catalogue snapshot), asking the server
// for its sampler's snapshot — the window never samples on its own. It stops
// with the tab (stopHealthWatch) and keeps nothing after it.
func (a *App) startHealthWatch(tb *terminalTab) {
	if tb.shell == nil || tb.healthStop != nil {
		return
	}
	interval := config.DefaultHealthInterval
	if cfg := a.config(); cfg != nil {
		if h := cfg.HealthFor(tb.host); h.Interval > 0 {
			interval = h.Interval
		}
	}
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

// refreshHealth asks the server for the session's sampler snapshot (the health
// op names the host and the session id). It runs off the main thread: the op
// is one round trip on the connection.
func (a *App) refreshHealth(tb *terminalTab) {
	if tb == nil || tb.shell == nil || tb.closed {
		return
	}
	rc := a.client()
	if rc == nil {
		return
	}
	host, sid := tb.host, tb.shell.SessionID()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
		defer cancel()
		resp, err := rc.Do(ctx, proto.Request{Op: proto.OpHealth, Host: host, SessionID: sid})
		if err != nil || resp.Error != nil || resp.Health == nil {
			return
		}
		snap := *resp.Health
		a.onMain(func() {
			if tb.closed {
				return
			}
			tb.health = &snap
			tb.healthAt = time.Now()
			tb.monitorPane.snap = &snap
			tb.monitorPane.busy = false
			a.presentHealthAlerts(tb, snap)
			a.invalidate()
		})
	}()
}

// requestHealthSample asks the server for a round of samples now (the sample
// op). The next refresh shows the result.
func (a *App) requestHealthSample(tb *terminalTab) {
	if tb.shell == nil {
		return
	}
	rc := a.client()
	if rc == nil {
		return
	}
	tb.monitorPane.busy = true
	a.invalidate()
	host := tb.host
	go func() {
		// One collection: the op spaces its samples and runs over the
		// connection, so it gets a longer bound than an ordinary request.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = rc.Do(ctx, proto.Request{Op: proto.OpSample, Host: host, Samples: 1, Interval: 1})
		a.onMain(func() {
			a.refreshHealth(tb)
		})
	}()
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
		// A service alert only fires for a unit that exists and is inactive or
		// failed (health.Alerter judges sshd/ssh as one daemon family), so
		// "not running" is the truth here; a unit the host does not have is
		// "unknown" and never reaches this text (issue #21).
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
		case "load5":
			out = append(out, s.Load5)
		case "load15":
			out = append(out, s.Load15)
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
		case "net_rx":
			if v, _, ok := s.NetRate(); ok {
				out = append(out, v)
			}
		case "net_tx":
			if _, v, ok := s.NetRate(); ok {
				out = append(out, v)
			}
		case "tcp_est":
			if s.TCP != nil {
				out = append(out, float64(s.TCP.Established))
			}
		case "tcp_tw":
			if s.TCP != nil {
				out = append(out, float64(s.TCP.TimeWait))
			}
		case "tcp_listen":
			if s.TCP != nil {
				out = append(out, float64(s.TCP.Listen))
			}
		case "procs":
			if s.Procs > 0 {
				out = append(out, float64(s.Procs))
			}
		case "failed_units":
			if s.Supports("failedunits") {
				out = append(out, float64(s.FailedUnits))
			}
		case "oom_kill":
			if s.Supports("vmstat") {
				out = append(out, float64(s.OOMKill))
			}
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

// gapBefore reports whether a series gap ends at the given point: that is
// where the line has to break.
func gapBefore(gaps []monitor.Gap, at time.Time) bool {
	for _, g := range gaps {
		if g.To.Equal(at) {
			return true
		}
	}
	return false
}

// sparkSegments maps a stored series onto a w×h box, breaking the line at
// every gap: the X axis is the point's time across the series span, so a gap
// is a hole (never an interpolated segment), and the Y scale is the series
// maximum (at least 1).
func sparkSegments(s monitor.Series, w, h float32) [][]sparkPoint {
	if len(s.Points) == 0 {
		return nil
	}
	max := 1.0
	for _, p := range s.Points {
		if v := p.Vals[s.Field]; v > max {
			max = v
		}
	}
	first, last := s.Points[0].At, s.Points[len(s.Points)-1].At
	span := last.Sub(first).Seconds()
	xOf := func(at time.Time) float32 {
		if span <= 0 {
			return 0
		}
		return float32(at.Sub(first).Seconds() / span * float64(w))
	}
	var segs [][]sparkPoint
	var cur []sparkPoint
	for i, p := range s.Points {
		if i > 0 && gapBefore(s.Gaps, p.At) {
			if len(cur) > 0 {
				segs = append(segs, cur)
			}
			cur = nil
		}
		y := h - float32(p.Vals[s.Field]/max)*h
		if y < 0 {
			y = 0
		}
		if y > h {
			y = h
		}
		cur = append(cur, sparkPoint{X: xOf(p.At), Y: y})
	}
	if len(cur) > 0 {
		segs = append(segs, cur)
	}
	return segs
}

// sparkFor draws one card's sparkline: the live ring's samples in realtime, or
// the stored history series (with its gaps broken) in a historical range.
func (a *App) sparkFor(c *ui.Context, t *ui.Theme, tb *terminalTab, field string, color ui.Color) {
	ui.Box(c).FillWidth().Height(22).Draw(func(p *ui.Painter, r ui.Rect) {
		var segs [][]sparkPoint
		switch {
		case tb != nil && a.monitorRangeName() != monRangeRealtime && tb.monitorPane.history != nil:
			for _, s := range tb.monitorPane.history.Series {
				if s.Field == field {
					segs = sparkSegments(s, 100, 1)
					break
				}
			}
		case tb != nil && tb.health != nil:
			if values := seriesFor(tb.health.Samples, field); len(values) > 0 {
				segs = [][]sparkPoint{sparkPoints(values, 100, 1)}
			}
		}
		for _, seg := range segs {
			if len(seg) < 2 {
				continue
			}
			for i := 1; i < len(seg); i++ {
				p.Line(
					r.X+r.W*seg[i-1].X/100, r.Y+r.H*seg[i-1].Y,
					r.X+r.W*seg[i].X/100, r.Y+r.H*seg[i].Y,
					1.2, color,
				)
			}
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

// exportHealth asks for a destination and writes what the current range shows:
// the session's samples in realtime, or the aggregated history points for a
// historical range.
func (a *App) exportHealth(tb *terminalTab, format string) {
	if !a.monitorHasExportData(tb) {
		a.flash = tr("还没有可导出的采样")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	data, err := a.monitorExportBytes(tb, format)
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

// monitorHasExportData reports whether the current range has anything to write.
func (a *App) monitorHasExportData(tb *terminalTab) bool {
	if a.monitorRangeName() != monRangeRealtime && tb.monitorPane.history != nil {
		return len(tb.monitorPane.history.Series) > 0
	}
	return tb.health != nil && tb.health.Current != nil
}

// monitorExportBytes is the pure part of the range-aware export: realtime
// writes the session snapshot (the ring, at most Retain points); a historical
// range writes the aggregated points of the history answer.
func (a *App) monitorExportBytes(tb *terminalTab, format string) ([]byte, error) {
	if a.monitorRangeName() != monRangeRealtime && tb.monitorPane.history != nil {
		return monitorHistoryBytes(*tb.monitorPane.history, format)
	}
	if tb.health == nil {
		return nil, fmt.Errorf("no samples yet")
	}
	return healthExportBytes(*tb.health, format)
}

// monitorHistoryBytes renders a history answer as JSON (the history itself) or
// CSV (its aggregated points as sample rows, so the column contract is the
// same as a live export).
func monitorHistoryBytes(h proto.MonitorHistory, format string) ([]byte, error) {
	switch format {
	case healthExportJSON:
		return json.MarshalIndent(h, "", "  ")
	case healthExportCSV:
		return health.SamplesCSV(historyToSamples(h))
	default:
		return nil, fmt.Errorf("unknown export format %q", format)
	}
}

// historyToSamples folds the aggregated series back into sample rows: one row
// per bucket that any series has a point for, with only the aggregated fields
// filled.
func historyToSamples(h proto.MonitorHistory) []health.Sample {
	byTime := map[int64]*health.Sample{}
	var order []int64
	for _, s := range h.Series {
		for _, p := range s.Points {
			key := p.At.UnixNano()
			sm := byTime[key]
			if sm == nil {
				sm = &health.Sample{Time: p.At, OS: "linux"}
				byTime[key] = sm
				order = append(order, key)
			}
			v := p.Vals[s.Field]
			switch s.Field {
			case "cpu":
				sm.CPUPct = v
			case "load1":
				sm.Load1 = v
			case "load5":
				sm.Load5 = v
			case "load15":
				sm.Load15 = v
			case "mem":
				sm.MemPct = v
			case "swap":
				sm.SwapPct = v
			case "disk":
				sm.DiskPct = v
			case "inode":
				sm.InodePct = v
			case "net_rx":
				n := historyNet(sm)
				n.RxBps = v
				n.HasRate = true
			case "net_tx":
				n := historyNet(sm)
				n.TxBps = v
				n.HasRate = true
			case "tcp_est":
				historyTCP(sm).Established = int(v)
			case "tcp_tw":
				historyTCP(sm).TimeWait = int(v)
			case "tcp_listen":
				historyTCP(sm).Listen = int(v)
			case "procs":
				sm.Procs = int(v)
			case "failed_units":
				sm.FailedUnits = int(v)
			case "oom_kill":
				sm.OOMKill = int64(v)
			}
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]health.Sample, 0, len(order))
	for _, key := range order {
		out = append(out, *byTime[key])
	}
	return out
}

func historyNet(sm *health.Sample) *health.NetIface {
	if len(sm.Net) == 0 {
		sm.Net = []health.NetIface{{Name: "total"}}
	}
	return &sm.Net[0]
}

func historyTCP(sm *health.Sample) *health.TCPCounts {
	if sm.TCP == nil {
		sm.TCP = &health.TCPCounts{}
	}
	return sm.TCP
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
