package gui

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The 集群 window (cluster M1): the clusters defined in the config — each with
// its members resolved against the catalogue — and, for the cluster picked in
// the list, the monitor matrix of those members: one row per member host with
// the last health reading the agent has for it, or why there is none.
//
// It is built like the 脚本库 window (openOps): a window of its own
// (a.clusterWin), a window-wide state on the App (a.clusterSt) instead of on a
// tab, Escape closes it, and a headless test renders clusterWindowView
// directly. The matrix rows keep the row-expansion style the tables use
// (panelsRow / panelsExpand / panelsDetail): a click on a member row opens its
// detail under it, one row at a time, and a second click closes it.
//
// The matrix itself is health.ClusterMatrix: the member order of
// config.ResolveClusterMembers, the status of each row from the reading (ok /
// warn / alert / error). A member that fails is that row's error, never the
// whole matrix's: every member is read on its own.
const (
	// clusterFetchConcurrency is how many members are read at once: a cluster
	// of a dozen hosts must not flood the agent, and a dead host must not hold
	// up the rest of the matrix.
	clusterFetchConcurrency = 5
	// clusterFetchTimeout bounds one read of a cluster's matrix. A member that
	// has not answered by then is reported as timed out, on its own row.
	clusterFetchTimeout = 20 * time.Second

	// The matrix columns, in DIPs. The host column takes what is left.
	clusterStatusW float32 = 76
	clusterPctW    float32 = 68
	clusterLoadW   float32 = 64
	clusterAlertW  float32 = 56
)

// clusterEntry is one configured cluster: the name, the declaration it came
// from and its members resolved against the catalogue (the explicit members
// first in declared order, then the hosts the selector matches, in catalogue
// order — config.ResolveClusterMembers).
type clusterEntry struct {
	Name    string
	Cluster config.Cluster
	Members []string
}

// clusterState is the 集群 window's state: the cluster picked in the list, the
// last matrix read for it, the row whose detail is open and the read in
// flight. It lives on the App, not on a tab: the window is window-wide.
type clusterState struct {
	open     bool
	sel      string // the cluster picked; "" before the first pick
	expanded string // the member row whose detail is open; "" for none

	rows      []health.ClusterRow
	snaps     map[string]health.Snapshot // what the detail's alert list reads
	loadedFor string                     // the cluster rows/snaps belong to
	loadedAt  time.Time                  // when the last read landed
	loading   bool
	msg       string // the last export result, shown in the header

	job    int // generation of the read in flight; a superseded read is dropped
	cancel context.CancelFunc
}

// ensureCluster returns the cluster window's state, creating it on first use.
func (a *App) ensureCluster() *clusterState {
	if a.clusterSt == nil {
		a.clusterSt = &clusterState{}
	}
	return a.clusterSt
}

// openClusterWindow shows the 集群 window, creating it on first use; a second
// click only focuses the one window. Headless it only sets the open flag:
// tests render clusterWindowView themselves.
func (a *App) openClusterWindow() {
	st := a.ensureCluster()
	st.open = true
	if a.clusterWin != nil {
		a.clusterWin.Focus()
		a.clusterInvalidate()
		return
	}
	if a.window() == nil {
		return // headless: tests render clusterWindowView themselves
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("集群"),
		Width:         980,
		Height:        680,
		MinWidth:      720,
		MinHeight:     480,
		DisableResize: false,
		Content:       ui.View(a.clusterWindowView),
	})
	setWindowIcon(win)
	a.clusterWin = win
	win.OnClosed(func() {
		if a.clusterWin == win {
			a.clusterWin = nil
			st.open = false
			// The window is gone: the read in flight belongs to it.
			st.cancelRead()
		}
	})
	win.Center()
	win.Focus()
}

// closeClusterWindow closes the 集群 window and cancels the read in flight.
func (a *App) closeClusterWindow() {
	st := a.ensureCluster()
	st.open = false
	st.cancelRead()
	if a.clusterWin != nil {
		a.clusterWin.Close()
	}
}

// cancelRead cancels the read in flight (the window closed, or another cluster
// was picked): its late answer must not land on the screen. Bumping job is what
// makes the answer droppable even if it was already on its way to the main
// thread.
func (st *clusterState) cancelRead() {
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.job++
	st.loading = false
}

// clusterInvalidate repaints the 集群 window; the main window is repainted too,
// its title bar carries the button that opens it.
func (a *App) clusterInvalidate() {
	if a.clusterWin != nil {
		a.clusterWin.Invalidate()
	}
	a.invalidate()
}

// clusterCatalogue is the configured clusters in name order, each with its
// members resolved against the catalogue. No agent or no clusters key is an
// empty list, which the window shows as an empty state.
func (a *App) clusterCatalogue() []clusterEntry {
	ag := a.agentRef()
	if ag == nil {
		return nil
	}
	cfg := ag.Config()
	if cfg == nil || len(cfg.Clusters) == 0 {
		return nil
	}
	metas := cfg.HostMetas()
	names := cfg.ClusterNames()
	out := make([]clusterEntry, 0, len(names))
	for _, name := range names {
		cl := cfg.Clusters[name]
		out = append(out, clusterEntry{
			Name:    name,
			Cluster: cl,
			Members: config.ResolveClusterMembers(cl, metas),
		})
	}
	return out
}

// clusterEntryFor is the entry of one cluster by name, nil when the config no
// longer has it.
func (a *App) clusterEntryFor(name string) *clusterEntry {
	for _, e := range a.clusterCatalogue() {
		if e.Name == name {
			e := e
			return &e
		}
	}
	return nil
}

// pick keeps the selection pointing at a cluster the config still has: the
// first one is shown until one is picked, and a cluster that left the config
// takes its rows and open row with it.
func (st *clusterState) pick(entries []clusterEntry) *clusterEntry {
	if len(entries) == 0 {
		if st.sel != "" {
			st.sel = ""
			st.expanded = ""
			st.rows, st.snaps = nil, nil
			st.loadedFor, st.loadedAt = "", time.Time{}
		}
		return nil
	}
	for i := range entries {
		if entries[i].Name == st.sel {
			return &entries[i]
		}
	}
	if st.sel != "" {
		// The picked cluster is gone: what was read for it is not this one's.
		st.rows, st.snaps = nil, nil
		st.loadedFor, st.loadedAt = "", time.Time{}
	}
	st.sel = entries[0].Name
	st.expanded = ""
	return &entries[0]
}

// selectCluster switches the matrix to another cluster: the read in flight is
// cancelled (its answer is dropped), the open row closes, and the new
// cluster's members are read.
func (a *App) selectCluster(name string) {
	st := a.ensureCluster()
	if st.sel == name {
		return
	}
	st.cancelRead()
	st.sel = name
	st.expanded = ""
	st.rows, st.snaps = nil, nil
	st.loadedFor, st.loadedAt = "", time.Time{}
	st.msg = ""
	if e := a.clusterEntryFor(name); e != nil {
		a.loadClusterMonitor(e)
	}
	a.clusterInvalidate()
}

// refreshClusterMonitor re-reads the picked cluster's matrix.
func (a *App) refreshClusterMonitor() {
	st := a.ensureCluster()
	if e := a.clusterEntryFor(st.sel); e != nil {
		st.msg = ""
		a.loadClusterMonitor(e)
	}
}

// loadClusterMonitor reads the health of one cluster's members — at most
// clusterFetchConcurrency at a time, clusterFetchTimeout in all — and builds
// the matrix with health.ClusterMatrix. A read already in flight is cancelled
// first: the answer must belong to the cluster on screen.
func (a *App) loadClusterMonitor(e *clusterEntry) {
	st := a.ensureCluster()
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.job++
	job := st.job
	ctx, cancel := context.WithTimeout(context.Background(), clusterFetchTimeout)
	st.cancel = cancel
	st.loading = true
	members := append([]string(nil), e.Members...)
	name := e.Name
	go func() {
		snaps, errs := a.clusterFetchAll(ctx, members)
		a.onMain(func() {
			if st.job != job {
				// Superseded by another cluster or another 刷新: this answer
				// is about a screen nobody is looking at any more.
				cancel()
				return
			}
			st.loading = false
			st.cancel = nil
			st.loadedFor = name
			st.loadedAt = time.Now()
			st.snaps = snaps
			st.rows = health.ClusterMatrix(members, snaps, errs)
			cancel()
			a.clusterInvalidate()
		})
	}()
}

// clusterFetchAll reads every member's last health snapshot: at most
// clusterFetchConcurrency reads at once, and each failure is kept for that one
// host, so an unreachable member cannot take the matrix down. Once the context
// is done no new member is started.
func (a *App) clusterFetchAll(ctx context.Context, members []string) (map[string]health.Snapshot, map[string]string) {
	snaps := make(map[string]health.Snapshot, len(members))
	errs := make(map[string]string)
	var mu sync.Mutex
	sem := make(chan struct{}, clusterFetchConcurrency)
	var wg sync.WaitGroup
	for _, host := range members {
		host := host
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				errs[host] = ctx.Err().Error()
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			snap, err := a.clusterHealthFor(ctx, host)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[host] = err.Error()
				return
			}
			snaps[host] = snap
		}()
	}
	wg.Wait()
	return snaps, errs
}

// clusterHealthFor reads one member's last health snapshot from the agent
// (proto.OpHealth, read-only). a.clusterFetch is the test seam: a headless
// test answers without a daemon.
func (a *App) clusterHealthFor(ctx context.Context, host string) (health.Snapshot, error) {
	if fn := a.clusterFetch; fn != nil {
		return fn(ctx, host)
	}
	resp := client.Call(ctx, a.opts.Endpoint, proto.Request{
		Op:     proto.OpHealth,
		Host:   host,
		Source: proto.SourceGUI,
		Tool:   "cluster_monitor",
	})
	if resp.Error != nil {
		return health.Snapshot{}, fmt.Errorf("%s", resp.Error.Message)
	}
	if resp.Health == nil {
		return health.Snapshot{}, fmt.Errorf("no health answer for %s", host)
	}
	return *resp.Health, nil
}

// ── view ───────────────────────────────────────────────────────────────────

// clusterWindowView is the whole 集群 window: the header, the cluster list and
// the picked cluster's monitor matrix.
func (a *App) clusterWindowView(c *ui.Context) {
	t := a.applyTheme(c)
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeClusterWindow() })
	st := a.ensureCluster()
	entries := a.clusterCatalogue()
	sel := st.pick(entries)
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		a.clusterHeader(c, t, st, sel)
		ui.Divider(c)
		ui.Column(c).Grow(1).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).Children(func() {
			if len(entries) == 0 {
				ctEmptyState(c, t, "server", tr("还没有集群"), tr("在配置里定义 clusters 后这里会列出"))
				return
			}
			a.clusterList(c, t, st, entries, sel)
			if sel == nil {
				return
			}
			// First frame, 刷新, or a pick that just changed: read the members
			// whose answer is not on screen yet.
			if !st.loading && st.loadedFor != sel.Name {
				a.loadClusterMonitor(sel)
			}
			a.clusterMatrixView(c, t, st, sel)
		})
	})
}

// clusterHeader is the fixed top bar: what the window is, 刷新 and the two
// exports, with the last read's time (or that a read is going on).
func (a *App) clusterHeader(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry) {
	ui.Row(c).FillWidth().Padding(gapMid, gapWide).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("server")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("集群")).FontSize(fontPage).Bold()
		ui.Text(c, tr("成员来自配置的 clusters；点一个集群看它的监控矩阵")).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine().Shrink(1)
		ui.Spacer(c)
		if st.loading {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		} else if !st.loadedAt.IsZero() {
			ui.Text(c, tr("上次刷新 ")+st.loadedAt.Format("15:04:05")).FontSize(fontMicro).
				TextColor(t.TextMuted).SingleLine()
		}
		if st.msg != "" {
			ui.Text(c, st.msg).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		opsButton(c, t, "cluster:refresh", tr("刷新"), func() { a.refreshClusterMonitor() })
		opsButton(c, t, "cluster:export:json", tr("导出 JSON"), func() { a.exportCluster(healthExportJSON) })
		opsButton(c, t, "cluster:export:csv", tr("导出 CSV"), func() { a.exportCluster(healthExportCSV) })
	})
}

// clusterList is the cluster picker: one row per cluster with its name, how
// many members it resolves to and their roles. The picked row carries the
// accent colour; the matrix below belongs to it.
func (a *App) clusterList(c *ui.Context, t *ui.Theme, st *clusterState, entries []clusterEntry, sel *clusterEntry) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		for _, e := range entries {
			e := e
			selected := sel != nil && e.Name == sel.Name
			row := ui.Row(c.Key("cluster:pick:"+e.Name)).FillWidth().Gap(gapSmall).
				AlignItems(ui.Center).Padding(4, 0)
			row.Children(func() {
				nameColor := t.Text
				if selected {
					nameColor = t.Accent
				}
				ui.Text(c, e.Name).Font(mono).FontSize(fontSmall).TextColor(nameColor).SingleLine()
				ui.Text(c, fmt.Sprintf(tr("%d 个成员"), len(e.Members))).FontSize(fontMicro).
					TextColor(t.TextMuted).SingleLine()
				if roles := clusterRolesSummary(e.Cluster); roles != "" {
					ui.Text(c, fmt.Sprintf(tr("角色：%s"), roles)).FontSize(fontMicro).
						TextColor(t.TextMuted).SingleLine()
				}
				if e.Cluster.Notes != "" {
					ui.Text(c, e.Cluster.Notes).FontSize(fontMicro).TextColor(t.TextMuted).
						SingleLine().Shrink(1)
				}
				ui.Spacer(c)
			})
			if selected || row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() {
				a.selectCluster(e.Name)
			}
		}
	})
}

// clusterRolesSummary is the row's one-line summary of the roles a cluster
// declares: alias=role pairs, in alias order, so the list reads the same on
// every frame.
func clusterRolesSummary(cl config.Cluster) string {
	if len(cl.Roles) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cl.Roles))
	for k := range cl.Roles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+cl.Roles[k])
	}
	return strings.Join(pairs, "、")
}

// clusterMatrixView is the picked cluster's monitor matrix: the title line
// (with the read in flight, if any), an error line, the columns and the rows.
func (a *App) clusterMatrixView(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("监控矩阵 · ")+sel.Name).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
		ui.Spacer(c)
		if len(sel.Members) > 0 && !st.loading && st.loadedFor == sel.Name {
			ui.Text(c, fmt.Sprintf(tr("%d 个成员"), len(sel.Members))).FontSize(fontMicro).
				TextColor(t.TextMuted).SingleLine()
		}
	})
	if len(sel.Members) == 0 {
		ui.Text(c, tr("这个集群还没有成员：在配置里的 members、tags、group 或 keyword 加主机")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctColHeader(c, t, tr("主机"), 0, true)
		ctColHeader(c, t, tr("状态"), clusterStatusW, false)
		ctColHeader(c, t, "CPU%", clusterPctW, false)
		ctColHeader(c, t, tr("内存%"), clusterPctW, false)
		ctColHeader(c, t, tr("磁盘%"), clusterPctW, false)
		ctColHeader(c, t, "load1", clusterLoadW, false)
		ctColHeader(c, t, tr("告警"), clusterAlertW, false)
		ctColHeader(c, t, "", panelsChevronW, false)
	})
	ui.Divider(c)
	ui.Scroll(c).Grow(1).Children(func() {
		if st.loadedFor != sel.Name {
			// Nothing read for this cluster yet.
			if st.loading {
				ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			return
		}
		for i, row := range st.rows {
			a.clusterMatrixRow(c, t, st, sel, row)
			if i < len(st.rows)-1 {
				ui.Divider(c)
			}
		}
	})
}

// clusterMatrixRow is one member of the matrix: host, status badge, CPU / memory
// / disk / load1 / alerts and the chevron. A click opens its detail under the
// row (panelsExpand + panelsDetail), one row at a time, and a second click
// closes it.
func (a *App) clusterMatrixRow(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry, r health.ClusterRow) {
	key := sel.Name + ":" + r.Host
	open := st.expanded == key
	clicked := panelsRow(c, t, "cluster:row:"+key, open, func() {
		ui.Text(c, r.Host).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(r.Host)
		ctBadge(c, t, clusterStatusLabel(r.Status), clusterStatusColor(t, r.Status), clusterStatusW)
		ui.Text(c, clusterPctText(r.CPUPct, r.Status)).Width(clusterPctW).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, clusterPctText(r.MemPct, r.Status)).Width(clusterPctW).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, clusterPctText(r.DiskPct, r.Status)).Width(clusterPctW).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, clusterLoadText(r.Load1, r.Status)).Width(clusterLoadW).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, clusterAlertsText(r.Alerts)).Width(clusterAlertW).
			Font(mono).FontSize(fontMicro).TextColor(clusterAlertsColor(t, r)).SingleLine()
	})
	if clicked {
		st.expanded = ""
		if !open {
			st.expanded = key
		}
		open = !open
		a.clusterInvalidate()
	}
	if !open {
		return
	}
	snap, hasSnap := st.snaps[r.Host]
	panelsExpand(c, t, func() {
		panelsDetail(c, t, tr("状态 · ")+r.Host, clusterRowDetail(r, snap, hasSnap))
	})
}

// clusterStatusLabel is the badge text of a matrix row's status.
func clusterStatusLabel(status string) string {
	switch status {
	case "ok":
		return tr("正常")
	case "warn":
		return tr("警告")
	case "alert":
		return tr("告警")
	case "error":
		return tr("错误")
	}
	return status
}

// clusterStatusColor is the badge colour: green ok, amber warn, red for an
// alert and for a failure (the row's detail says which).
func clusterStatusColor(t *ui.Theme, status string) ui.Color {
	switch status {
	case "ok":
		return t.Success
	case "warn":
		return t.Warning
	}
	return t.Danger
}

// clusterPctText is one percentage cell: one decimal, or a dash when there is
// no reading to show (the matrix reports 0 for a failed member, and 0 % would
// be a lie).
func clusterPctText(v float64, status string) string {
	if status == "error" {
		return "—"
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + "%"
}

// clusterLoadText is the load1 cell, same rule as the percentages.
func clusterLoadText(v float64, status string) string {
	if status == "error" {
		return "—"
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// clusterAlertsText is the alert-count cell: the count, or a dash for none.
func clusterAlertsText(n int) string {
	if n <= 0 {
		return "—"
	}
	return strconv.Itoa(n)
}

// clusterAlertsColor colours the alert count by the row's status: a row with
// alerts is never muted.
func clusterAlertsColor(t *ui.Theme, r health.ClusterRow) ui.Color {
	if r.Alerts <= 0 {
		return t.TextMuted
	}
	return clusterStatusColor(t, r.Status)
}

// clusterRowDetail is what an open matrix row shows under itself: its state,
// the worst alert severity, the alert count, when it was read, the failure
// when the read failed, and the alerts the snapshot carries (the row itself
// only carries their count).
func clusterRowDetail(r health.ClusterRow, snap health.Snapshot, hasSnap bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", tr("状态"), clusterStatusLabel(r.Status))
	if r.Severity != "" {
		fmt.Fprintf(&b, "%s: %s\n", tr("最严重级别"), r.Severity)
	}
	fmt.Fprintf(&b, "%s: %d\n", tr("告警数"), r.Alerts)
	if !r.UpdatedAt.IsZero() {
		fmt.Fprintf(&b, "%s: %s\n", tr("读取时间"), r.UpdatedAt.Format("2006-01-02 15:04:05"))
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "%s: %s\n", tr("错误"), r.Error)
	}
	if hasSnap {
		alerts := make([]health.Alert, 0, len(snap.Alerts))
		for _, al := range snap.Alerts {
			if al.Cleared {
				continue
			}
			alerts = append(alerts, al)
		}
		if len(alerts) == 0 {
			b.WriteString(tr("没有告警") + "\n")
		} else {
			b.WriteString(tr("告警") + ":\n")
			for _, al := range alerts {
				fmt.Fprintf(&b, "- [%s] %s\n", al.Severity, al.Message)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ── export ─────────────────────────────────────────────────────────────────

// clusterExportBytes is the pure part of the export, so both formats can be
// tested without a file dialog: JSON is the cluster name with the matrix rows
// as health.ClusterRow reports them; CSV is one line per member with the same
// columns the matrix shows.
func clusterExportBytes(cluster string, rows []health.ClusterRow, format string) ([]byte, error) {
	switch format {
	case healthExportJSON:
		doc := struct {
			Cluster string              `json:"cluster"`
			Rows    []health.ClusterRow `json:"rows"`
		}{Cluster: cluster, Rows: rows}
		return json.MarshalIndent(doc, "", "  ")
	case healthExportCSV:
		var b strings.Builder
		w := csv.NewWriter(&b)
		if err := w.Write([]string{"host", "status", "cpu_pct", "mem_pct", "disk_pct", "load1", "alerts", "severity", "error", "updated_at"}); err != nil {
			return nil, err
		}
		for _, r := range rows {
			updated := ""
			if !r.UpdatedAt.IsZero() {
				updated = r.UpdatedAt.Format(time.RFC3339)
			}
			rec := []string{
				r.Host,
				r.Status,
				strconv.FormatFloat(r.CPUPct, 'f', 1, 64),
				strconv.FormatFloat(r.MemPct, 'f', 1, 64),
				strconv.FormatFloat(r.DiskPct, 'f', 1, 64),
				strconv.FormatFloat(r.Load1, 'f', 2, 64),
				strconv.Itoa(r.Alerts),
				r.Severity,
				r.Error,
				updated,
			}
			if err := w.Write(rec); err != nil {
				return nil, err
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, err
		}
		return []byte(b.String()), nil
	}
	return nil, fmt.Errorf("unknown export format %q", format)
}

// exportCluster writes the picked cluster's matrix as JSON or CSV. There is
// nothing to write before the first matrix landed, and a headless window has
// no save dialog: the pure part is clusterExportBytes.
func (a *App) exportCluster(format string) {
	st := a.ensureCluster()
	if len(st.rows) == 0 {
		st.msg = tr("还没有可导出的行")
		a.clusterInvalidate()
		return
	}
	data, err := clusterExportBytes(st.sel, st.rows, format)
	if err != nil {
		st.msg = tr("导出失败：") + err.Error()
		a.clusterInvalidate()
		return
	}
	if a.window() == nil {
		return // headless: no dialog; clusterExportBytes is what the tests read
	}
	name := fmt.Sprintf("cluster-%s-%s.%s", st.sel, time.Now().Format("20060102-150405"), format)
	filters := []mygo.FileFilter{{Name: strings.ToUpper(format), Extensions: []string{format}}}
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.window(),
			Title:       tr("导出集群监控"),
			DefaultPath: name,
			Filters:     filters,
		})
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			a.onMain(func() {
				st.msg = tr("导出失败：") + err.Error()
				a.clusterInvalidate()
			})
			return
		}
		a.onMain(func() {
			st.msg = tr("已导出到 ") + shortenHome(path)
			a.clusterInvalidate()
		})
	}()
}
