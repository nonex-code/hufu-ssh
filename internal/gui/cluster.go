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

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The clusters (cluster M1/M2): the clusters defined in the config — each with
// its members resolved against the catalogue — are sections of the 服务器 page
// (servers.go), a cluster being a group of servers rather than a page of its
// own. Each section's header is the cluster's name, its member count and a
// health summary badge; opened, it shows the monitor matrix of its members (one
// row per member host with the last health reading the agent has for it, or why
// there is none), its member hosts as the manager's own server rows, and the
// 运行 panel (cluster M2). One section is open at a time.
//
// The state is per server (a.clusterSts, keyed by the registry entry id): the
// cluster whose section is open, its matrix, the open row, the run in flight.
// The sections belong to the server whose catalogue the clusters come from, so
// a read or a run started on one server lands in that server's state even when
// the window has moved on to another one (workspace.go).
// The matrix rows keep the row-expansion style the tables use (panelsRow /
// panelsExpand / panelsDetail): a click on a member row opens its detail under
// it, one row at a time, and a second click closes it.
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

	// The 运行 panel (cluster M2). The scheduler is internal/cluster; these
	// are only what the panel puts around it.
	// clusterRunDefaultConcurrency is how many members one run touches at
	// once until the operator says otherwise, the same default `exec --hosts`
	// and the batch dialog use.
	clusterRunDefaultConcurrency = daemon.DefaultBatchConcurrency
	// clusterRunTimeout bounds one host of a run: a host that hangs must not
	// hold its slot (or the matrix) forever.
	clusterRunTimeout = 20 * time.Second
	// clusterRunStatusW and clusterRunExitW are the result matrix's fixed
	// columns; host and summary share what is left.
	clusterRunStatusW float32 = 76
	clusterRunExitW   float32 = 56
	// clusterRunRowsMaxH bounds the result rows and clusterRunListMaxH the
	// runbook picker: the 运行 panel sits under the monitor matrix, so a long
	// list scrolls inside its own box instead of pushing the window apart.
	clusterRunRowsMaxH = 280
	clusterRunListMaxH = 120
	// clusterRunOutputLimit caps what one row's detail shows of stdout (and of
	// stderr): a command that dumps a log must not turn the window into a
	// megabyte of text.
	clusterRunOutputLimit = 4000
)

// clusterRunFunc is one cluster run over a target list: production binds it to
// cluster.Run with client.Call, a headless test hands in its own answer so no
// daemon is needed. It is the seam named in a.clusterRun.
type clusterRunFunc func(ctx context.Context, targets []string, t cluster.Task, opts cluster.Options) daemon.BatchReport

// clusterEntry is one configured cluster: the name, the declaration it came
// from and its members resolved against the catalogue (the explicit members
// first in declared order, then the hosts the selector matches, in catalogue
// order — config.ResolveClusterMembers).
type clusterEntry struct {
	Name    string
	Cluster config.Cluster
	Members []string
}

// clusterState is one server's cluster view state: the cluster picked in the
// list, the last matrix read for it, the row whose detail is open and the read
// in flight. It lives on the App, keyed by server id (a.clusterSts): the
// window is window-wide, the clusters of each server are that server's.
type clusterState struct {
	// serverID is the registry entry this state belongs to: the clusters, the
	// matrix and the run are that server's, and its connection is the one they
	// travel on (App.serverClientFor).
	serverID string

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

	// the 运行 panel: the task the controls name, the run in flight and the
	// matrix of the last one (the run section at the end of this file).
	runKind     string // cluster.KindCommand | cluster.KindRunbook
	runCmd      string // the command line (KindCommand)
	runBook     string // the picked runbook id (KindRunbook)
	runDry      bool   // KindRunbook: read-only guards only (default on)
	runConc     int    // concurrency; 0 = clusterRunDefaultConcurrency
	runFailFast bool   // 立刻停 on the first failed host
	runInit     bool   // the defaults above were applied once

	runRunning    bool // a run is in flight
	runCancelling bool // 取消 was clicked, the worker is winding down
	runCancel     context.CancelFunc
	runJob        int // generation of the run in flight; a superseded answer is dropped
	runStarted    int // hosts the run has dispatched (progress n of runTotal)
	runTotal      int // hosts the run was given

	runReport   daemon.BatchReport // the matrix on screen
	runHas      bool               // a run has landed for this cluster
	runLastTask cluster.Task       // what produced runReport (重试失败的 re-runs it)
	runLastOpts cluster.Options
	runExpanded string          // the host whose result row is open; "" for none
	runMsg      string          // the last export result of the run matrix
	runbooks    []runbook.Entry // the library picker's list, read once
}

// clusterStateFor is one server's cluster state, creating it on first use.
func (a *App) clusterStateFor(serverID string) *clusterState {
	if a.clusterSts == nil {
		a.clusterSts = map[string]*clusterState{}
	}
	st := a.clusterSts[serverID]
	if st == nil {
		st = &clusterState{serverID: serverID}
		a.clusterSts[serverID] = st
	}
	st.initRun()
	return st
}

// ensureCluster is the cluster state of the server in front: the sections on
// the 资产 page show the clusters of the catalogue the current server gave.
func (a *App) ensureCluster() *clusterState {
	return a.clusterStateFor(a.curServerID())
}

// initRun applies the 运行 panel's defaults once: a command task, dry-run on
// (a runbook only ever runs its read-only guards until the operator says
// otherwise) and the default concurrency. Called from ensureCluster and again
// from the view, so a state built without ensureCluster still gets them.
func (st *clusterState) initRun() {
	if st.runInit {
		return
	}
	st.runInit = true
	if st.runKind == "" {
		st.runKind = cluster.KindCommand
	}
	st.runDry = true
	if st.runConc <= 0 {
		st.runConc = clusterRunDefaultConcurrency
	}
}

// cancelRead cancels the read in flight (the section folded, another cluster
// was opened, or the page closed): its late answer must not land on the screen.
// Bumping job is what makes the answer droppable even if it was already on its
// way to the main thread.
func (st *clusterState) cancelRead() {
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.job++
	st.loading = false
}

// clusterInvalidate repaints the page the cluster sections live on.
func (a *App) clusterInvalidate() {
	a.invalidatePage(pageServers)
}

// clusterCatalogue is the configured clusters in name order, each with its
// members resolved against the catalogue. No agent or no clusters key is an
// empty list, which the window shows as an empty state.
func (a *App) clusterCatalogue() []clusterEntry {
	cfg := a.config()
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

// toggleClusterSection opens one cluster's section of the 服务器 page — reading
// its matrix — or folds the one already open. One section is open at a time,
// as one cluster was picked at a time.
func (a *App) toggleClusterSection(name string) {
	st := a.ensureCluster()
	if st.sel == name {
		a.collapseClusterSection()
		return
	}
	a.selectCluster(name)
}

// collapseClusterSection folds the open cluster section. What was read for it
// goes with it, and so do the read and the run in flight: a run belongs to the
// members of the cluster it was started on.
func (a *App) collapseClusterSection() {
	st := a.ensureCluster()
	if st.sel == "" && st.loadedFor == "" {
		return
	}
	st.cancelRead()
	st.cancelRun()
	st.runReport, st.runHas = daemon.BatchReport{}, false
	st.runExpanded, st.runMsg = "", ""
	st.sel = ""
	st.expanded = ""
	st.rows, st.snaps = nil, nil
	st.loadedFor, st.loadedAt = "", time.Time{}
	st.msg = ""
	a.clusterInvalidate()
}

// clusterSections is the config's clusters as the sections of the 服务器 page.
// A cluster that left the config closes its section with everything read for
// it, so the page never shows rows of a cluster the config no longer has.
func (a *App) clusterSections() []clusterEntry {
	entries := a.clusterCatalogue()
	st := a.ensureCluster()
	if st.sel != "" {
		found := false
		for _, e := range entries {
			if e.Name == st.sel {
				found = true
				break
			}
		}
		if !found {
			a.collapseClusterSection()
		}
	}
	return entries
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
	// A run belongs to the members of the cluster it was started on: leaving
	// that cluster cancels it and drops its matrix, and the late answer is
	// dropped with it (cancelRun bumps the generation).
	st.cancelRun()
	st.runReport, st.runHas = daemon.BatchReport{}, false
	st.runExpanded, st.runMsg = "", ""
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
	// The read goes out on this state's server, not on whatever server is in
	// front when each host's answer is asked for: the matrix belongs to the
	// server whose clusters it read.
	rc := a.serverClientFor(st.serverID)
	go func() {
		snaps, errs := a.clusterFetchAll(ctx, rc, members)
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
func (a *App) clusterFetchAll(ctx context.Context, rc *serverClient, members []string) (map[string]health.Snapshot, map[string]string) {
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
			snap, err := a.clusterHealthFor(ctx, rc, host)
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
// (proto.OpHealth, read-only) on the connection rc. a.clusterFetch is the test
// seam: a headless test answers without a daemon.
func (a *App) clusterHealthFor(ctx context.Context, rc *serverClient, host string) (health.Snapshot, error) {
	if fn := a.clusterFetch; fn != nil {
		return fn(ctx, host)
	}
	resp := callOn(ctx, rc, proto.Request{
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

// ── the cluster sections of the 服务器 page ────────────────────────────────

// serverClusterSection is one cluster as a section of the 服务器 page: a header
// (name, member count, health summary badge, fold chevron) and, while it is
// open, its members as the manager's own server rows (connect / edit / delete,
// under the section's own key prefix so a member listed in its host group too
// has no duplicate key), its monitor matrix and the 运行 panel. members is the
// member hosts the page's filter left.
func (a *App) serverClusterSection(c *ui.Context, t *ui.Theme, e clusterEntry, members []proto.HostInfo, recent []recentConn) {
	st := a.ensureCluster()
	open := st.sel == e.Name

	header := ui.ButtonBase(c.Key("srv:clfold:"+e.Name)).
		Label(tr("展开或收起集群 ")+e.Name).
		Tooltip(tr("展开或收起集群 ")+e.Name).
		FillWidth().Height(36).Radius(radiusTab).Gap(gapSmall).AlignItems(ui.Center).Padding(0, 4)
	header.Children(func() {
		// The same 22-DIP ▸/▾ marker the tables use, at the head of the section.
		panelsChevron(c, t, open)
		ui.Text(c, e.Name).FontSize(fontBody).Bold().TextColor(t.Text).
			SingleLine().Tooltip(e.Name)
		ui.Row(c).Padding(1, 7).Radius(5).Background(t.Background).Shrink(0).Children(func() {
			ui.Textf(c, "%d", len(e.Members)).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Text(c, fmt.Sprintf(tr("%d 个成员"), len(e.Members))).FontSize(fontMicro).
			TextColor(t.TextMuted).Shrink(0).SingleLine()
		clusterHealthBadge(c, t, st, e)
		if roles := clusterRolesSummary(e.Cluster); roles != "" {
			ui.Text(c, fmt.Sprintf(tr("角色：%s"), roles)).FontSize(fontMicro).
				TextColor(t.TextMuted).SingleLine().Shrink(1)
		}
		if e.Cluster.Notes != "" {
			ui.Text(c, e.Cluster.Notes).FontSize(fontMicro).TextColor(t.TextMuted).
				SingleLine().Shrink(1)
		}
	})
	if open || header.Hovered() {
		header.Background(t.SurfaceHover)
	}
	if header.Clicked() {
		a.toggleClusterSection(e.Name)
	}
	if !open {
		return
	}

	if len(e.Members) == 0 {
		ui.Text(c, tr("这个集群还没有成员：在配置里的 members、tags、group 或 keyword 加主机")).
			FontSize(fontMicro).TextColor(t.TextMuted).Padding(0, 36)
	}
	// A section that just opened (or whose read landed nowhere) reads its
	// members: the answer belongs to the cluster whose section is open.
	if len(e.Members) > 0 && !st.loading && st.loadedFor != e.Name {
		a.loadClusterMonitor(&e)
	}
	a.clusterMatrixView(c, t, st, &e)
	// Its members as the manager's own rows: connect, edit, move, delete.
	for _, h := range members {
		a.serverRowScoped(c, t, h, recent, "srv:cl:"+e.Name+":")
	}
	if len(e.Members) > 0 {
		a.clusterRunView(c, t, st, &e)
	}
	ui.Box(c).Height(gapSmall)
}

// clusterHealthBadge is a cluster section's health summary: how many members
// the last read of it found healthy, warning, alerting and failing, 未读取
// before the first read and 读取中… while one is in flight.
func clusterHealthBadge(c *ui.Context, t *ui.Theme, st *clusterState, e clusterEntry) {
	text, color := tr("未读取"), t.TextMuted
	switch {
	case st.loadedFor == e.Name:
		var ok, warn, alert, fail int
		for _, r := range st.rows {
			switch r.Status {
			case "ok":
				ok++
			case "warn":
				warn++
			case "alert":
				alert++
			default:
				fail++
			}
		}
		var parts []string
		if ok > 0 {
			parts = append(parts, fmt.Sprintf(tr("正常 %d"), ok))
		}
		if warn > 0 {
			parts = append(parts, fmt.Sprintf(tr("警告 %d"), warn))
		}
		if alert > 0 {
			parts = append(parts, fmt.Sprintf(tr("告警 %d"), alert))
		}
		if fail > 0 {
			parts = append(parts, fmt.Sprintf(tr("错误 %d"), fail))
		}
		text = strings.Join(parts, " · ")
		switch {
		case fail > 0 || alert > 0:
			color = t.Danger
		case warn > 0:
			color = t.Warning
		default:
			color = t.Success
		}
	case st.loading && st.sel == e.Name:
		text = tr("读取中…")
	}
	serversBadge(c, t, text, color)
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

// clusterMatrixView is an open cluster's monitor matrix: the title line with
// 刷新 and the two exports (and when the last read landed or that one is going
// on), the error line, the columns and the rows. The rows sit in the page's
// own scroll: the section is part of the 服务器 page's list.
func (a *App) clusterMatrixView(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("监控矩阵 · ")+sel.Name).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
		if len(sel.Members) > 0 && !st.loading && st.loadedFor == sel.Name {
			ui.Text(c, fmt.Sprintf(tr("%d 个成员"), len(sel.Members))).FontSize(fontMicro).
				TextColor(t.TextMuted).SingleLine()
		}
		if !st.loadedAt.IsZero() && st.loadedFor == sel.Name {
			ui.Text(c, tr("上次刷新 ")+st.loadedAt.Format("15:04:05")).FontSize(fontMicro).
				TextColor(t.TextMuted).SingleLine()
		}
		if st.msg != "" {
			ui.Text(c, st.msg).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
		opsButton(c, t, "cluster:refresh", tr("刷新"), func() { a.refreshClusterMonitor() })
		opsButton(c, t, "cluster:export:json", tr("导出 JSON"), func() { a.exportCluster(healthExportJSON) })
		opsButton(c, t, "cluster:export:csv", tr("导出 CSV"), func() { a.exportCluster(healthExportCSV) })
	})
	if len(sel.Members) == 0 {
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
	ui.Column(c).FillWidth().Children(func() {
		if st.loadedFor != sel.Name {
			// Nothing read for this cluster yet.
			if st.loading && st.sel == sel.Name {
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
		path, err := a.saveDialog(mygo.SaveDialogOptions{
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

// ── run ────────────────────────────────────────────────────────────────────

// The 运行 panel (cluster M2): under the monitor matrix of the picked cluster,
// the task to run on its members — one command line, or one runbook of the
// library (dry-run by default, so a runbook only runs its read-only guards
// until the operator unchecks it) — with the concurrency, the failure policy
// and the result matrix of the last run. The run itself is internal/cluster,
// behind a.clusterRun: production calls cluster.Run against the agent
// endpoint with client.Call, a headless test injects its own.

// runTask is the task the panel's controls name right now.
func (st *clusterState) runTask() cluster.Task {
	if st.runKind == cluster.KindRunbook {
		return cluster.Task{Kind: cluster.KindRunbook, Runbook: strings.TrimSpace(st.runBook), DryRun: st.runDry}
	}
	return cluster.Task{Kind: cluster.KindCommand, Command: strings.TrimSpace(st.runCmd)}
}

// clusterTaskEmpty reports whether a task names nothing to run: the 运行 button
// stays disabled while it does.
func clusterTaskEmpty(t cluster.Task) bool {
	if t.Kind == cluster.KindRunbook {
		return strings.TrimSpace(t.Runbook) == ""
	}
	return strings.TrimSpace(t.Command) == ""
}

// cancelRun stops the run in flight and drops its answer: the window closed,
// or another cluster was picked. Bumping runJob is what makes the answer
// droppable even if the worker already posted it.
func (st *clusterState) cancelRun() {
	if st.runCancel != nil {
		st.runCancel()
		st.runCancel = nil
	}
	st.runJob++
	st.runRunning = false
	st.runCancelling = false
	st.runStarted, st.runTotal = 0, 0
}

// cancelClusterRun is the 取消 button: it cancels the context the run was
// started with. The rows that never ran (or were in flight) come back as
// cancelled, not failed, and the partial matrix stays on screen.
func (a *App) cancelClusterRun() {
	st := a.ensureCluster()
	if !st.runRunning || st.runCancelling {
		return
	}
	st.runCancelling = true
	if st.runCancel != nil {
		st.runCancel()
	}
	a.clusterInvalidate()
}

// clusterRunbooks is the library picker's list, read once per server: the
// local (embedded) runbooks plus that server's user ones (script_list).
func (a *App) clusterRunbooks(st *clusterState) []runbook.Entry {
	if st.runbooks == nil {
		st.runbooks = runbook.List()
		for _, e := range a.cachedUserRunbooksFor(st.serverID) {
			found := false
			for _, have := range st.runbooks {
				if have.ID == e.ID {
					found = true
					break
				}
			}
			if !found {
				st.runbooks = append(st.runbooks, e)
			}
		}
	}
	return st.runbooks
}

// startClusterRun runs the panel's task over the picked cluster's members.
func (a *App) startClusterRun(name string) {
	st := a.ensureCluster()
	st.initRun()
	if st.runRunning {
		return
	}
	e := a.clusterEntryFor(name)
	if e == nil || len(e.Members) == 0 {
		return
	}
	task := st.runTask()
	if clusterTaskEmpty(task) {
		return
	}
	opts := cluster.Options{
		Concurrency: st.runConc,
		FailFast:    st.runFailFast,
		Timeout:     clusterRunTimeout,
		Source:      proto.SourceGUI,
		SessionID:   clusterRunSession(e.Name, time.Now()),
	}
	st.runLastTask, st.runLastOpts = task, opts
	st.runExpanded, st.runMsg = "", ""
	st.runReport, st.runHas = daemon.BatchReport{}, false
	a.spawnClusterRun(append([]string(nil), e.Members...), task, opts, false)
}

// clusterRunSession is the audit session id of one run: cluster-<name>-<when>,
// so an audit reader can tell two runs of the same cluster apart.
func clusterRunSession(name string, at time.Time) string {
	return "cluster-" + name + "-" + at.Format("20060102-150405")
}

// retryClusterRun re-runs only the hosts that really failed: report.FailedHosts
// leaves out the rows fail-fast skipped and the ones the cancellation cut off,
// which never ran and so are not worth retrying. The retry uses the task and
// options of the run on screen, and its rows are merged over the old ones in
// place (clusterMergeRetry), so the matrix keeps one row per host.
func (a *App) retryClusterRun() {
	st := a.ensureCluster()
	if st.runRunning || !st.runHas {
		return
	}
	hosts := st.runReport.FailedHosts()
	if len(hosts) == 0 {
		return
	}
	task, opts := st.runLastTask, st.runLastOpts
	opts.SessionID = clusterRunSession(st.sel, time.Now())
	st.runExpanded, st.runMsg = "", ""
	a.spawnClusterRun(hosts, task, opts, true)
}

// spawnClusterRun starts one run off the main thread and applies its report
// when it lands. A newer run, another cluster or a closed window bumps runJob,
// and the report of a superseded generation is dropped.
func (a *App) spawnClusterRun(targets []string, task cluster.Task, opts cluster.Options, merge bool) {
	st := a.ensureCluster()
	if st.runCancel != nil {
		st.runCancel()
		st.runCancel = nil
	}
	st.runJob++
	job := st.runJob
	ctx, cancel := context.WithCancel(context.Background())
	st.runCancel = cancel
	st.runRunning = true
	st.runCancelling = false
	st.runStarted = 0
	st.runTotal = len(targets)
	a.clusterInvalidate()
	// The run travels on this state's server connection, and its report lands
	// in this server's state: switching the window to another server while it
	// runs neither re-routes its requests nor loses its matrix.
	rc := a.serverClientFor(st.serverID)
	go func() {
		var report daemon.BatchReport
		if fn := a.clusterRun; fn != nil {
			report = fn(ctx, targets, task, opts)
		} else {
			report = a.clusterRunProd(ctx, rc, targets, task, opts, func(started int) {
				a.onMain(func() {
					if st.runJob != job {
						return
					}
					st.runStarted = started
					a.clusterInvalidate()
				})
			})
		}
		a.onMain(func() {
			if st.runJob != job {
				cancel()
				return // a newer run, another cluster or the window closed
			}
			st.runRunning = false
			st.runCancelling = false
			st.runCancel = nil
			st.runStarted, st.runTotal = 0, 0
			if merge {
				st.runReport = clusterMergeRetry(st.runReport, report)
			} else {
				st.runReport = report
			}
			st.runHas = true
			cancel()
			a.clusterInvalidate()
		})
	}()
}

// clusterCallOn is the transport of one run request: callOn on the connection
// the run was started on. It is a package var so a test can record which
// connection a run actually used.
var clusterCallOn = callOn

// clusterRunProd is the production seam: cluster.Run against the run's server
// connection (rc), not against whatever server is in front by the time each
// request goes out. progress is told how many distinct hosts the run has
// dispatched so far (a runbook sends several requests per host, so the count is
// by host, not by request).
func (a *App) clusterRunProd(ctx context.Context, rc *serverClient, targets []string, t cluster.Task, opts cluster.Options, progress func(started int)) daemon.BatchReport {
	var mu sync.Mutex
	seen := make(map[string]bool, len(targets))
	call := func(ctx context.Context, req proto.Request) proto.Response {
		if progress != nil && req.Host != "" {
			mu.Lock()
			n := 0
			if !seen[req.Host] {
				seen[req.Host] = true
				n = len(seen)
			}
			mu.Unlock()
			if n > 0 {
				progress(n)
			}
		}
		return clusterCallOn(ctx, rc, req)
	}
	return cluster.Run(ctx, targets, t, call, opts)
}

// clusterMergeRetry folds a retry run into the report on screen: every host the
// retry ran replaces its old row in place, in the original order, and the OK
// flag and duration are recomputed. A host the retry did not touch keeps the
// row it had.
func clusterMergeRetry(base, retry daemon.BatchReport) daemon.BatchReport {
	out := base
	out.Results = append([]daemon.BatchResult(nil), base.Results...)
	index := make(map[string]int, len(out.Results))
	for i, r := range out.Results {
		index[r.Host] = i
	}
	for _, r := range retry.Results {
		if i, ok := index[r.Host]; ok {
			out.Results[i] = r
			continue
		}
		index[r.Host] = len(out.Results)
		out.Results = append(out.Results, r)
		out.Targets = append(out.Targets, r.Host)
	}
	out.OK = true
	for _, r := range out.Results {
		if !r.OK() {
			out.OK = false
			break
		}
	}
	out.DurationMs = base.DurationMs + retry.DurationMs
	if retry.FinishedAt != "" {
		out.FinishedAt = retry.FinishedAt
	}
	return out
}

// clusterRunSummaryLine is the one line over the result matrix: how many hosts
// ran and how they ended, the skipped (fail-fast, cancelled) count only when
// there is one.
func clusterRunSummaryLine(r daemon.BatchReport) string {
	ok, failed, skipped := 0, 0, 0
	for _, row := range r.Results {
		switch row.Status {
		case daemon.BatchOK:
			ok++
		case daemon.BatchSkipped, daemon.BatchCancelled:
			skipped++
		default:
			failed++
		}
	}
	if skipped > 0 {
		return fmt.Sprintf(tr("%d 台：%d 成功，%d 失败，%d 跳过"), len(r.Results), ok, failed, skipped)
	}
	return fmt.Sprintf(tr("%d 台：%d 成功，%d 失败"), len(r.Results), ok, failed)
}

// clusterRunStatusColor is the badge colour of a result row: green ok, red
// failed, muted for the rows that never ran (skipped, cancelled).
func clusterRunStatusColor(t *ui.Theme, status string) ui.Color {
	switch status {
	case daemon.BatchOK:
		return t.Success
	case daemon.BatchFailed:
		return t.Danger
	}
	return t.TextMuted
}

// clusterRunExitText is the exit-code cell: the code, or a dash when the row
// never got one (skipped, cancelled, or a transport error).
func clusterRunExitText(r daemon.BatchResult) string {
	if r.ExitCode == nil {
		return "—"
	}
	return strconv.Itoa(*r.ExitCode)
}

// clusterRunClip caps one stream for the detail panel, and says so when the
// row has no output at all.
func clusterRunClip(s string) string {
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return tr("（无输出）")
	}
	if runes := []rune(s); len(runes) > clusterRunOutputLimit {
		return string(runes[:clusterRunOutputLimit]) + "…"
	}
	return s
}

// clusterRunRowDetail is what an open result row shows under itself: the exit
// code, the time the host took, the error the row carries, and its stdout and
// stderr.
func clusterRunRowDetail(r daemon.BatchResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", tr("退出码"), clusterRunExitText(r))
	fmt.Fprintf(&b, "%s: %dms\n", tr("耗时"), r.DurationMs)
	if r.ErrorCode != "" {
		fmt.Fprintf(&b, "%s: %s\n", tr("错误码"), r.ErrorCode)
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "%s: %s\n", tr("错误"), r.Error)
	}
	b.WriteString("stdout:\n" + clusterRunClip(r.Stdout) + "\n")
	b.WriteString("stderr:\n" + clusterRunClip(r.Stderr))
	return strings.TrimRight(b.String(), "\n")
}

// clusterRunExportBytes is the pure part of the run export: JSON is the
// BatchReport itself (daemon.MarshalBatchReport, so json.Unmarshal into
// daemon.BatchReport reads it back), CSV is a header line and one line per
// host.
func clusterRunExportBytes(report daemon.BatchReport, format string) ([]byte, error) {
	switch format {
	case healthExportJSON:
		return daemon.MarshalBatchReport(report)
	case healthExportCSV:
		var b strings.Builder
		w := csv.NewWriter(&b)
		if err := w.Write([]string{"host", "status", "exit_code", "error_code", "error", "duration_ms", "stdout", "stderr"}); err != nil {
			return nil, err
		}
		for _, r := range report.Results {
			exit := ""
			if r.ExitCode != nil {
				exit = strconv.Itoa(*r.ExitCode)
			}
			rec := []string{r.Host, r.Status, exit, r.ErrorCode, r.Error, strconv.FormatInt(r.DurationMs, 10), r.Stdout, r.Stderr}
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

// exportClusterRun writes the run matrix as JSON or CSV, the file named
// cluster-run-<cluster>-<when>.<format>. There is nothing to write before a run
// landed, and a headless window has no save dialog and writes nothing
// (clusterRunExportBytes is what the tests read).
func (a *App) exportClusterRun(format string) {
	st := a.ensureCluster()
	if !st.runHas || len(st.runReport.Results) == 0 {
		st.runMsg = tr("还没有可导出的运行结果")
		a.clusterInvalidate()
		return
	}
	data, err := clusterRunExportBytes(st.runReport, format)
	if err != nil {
		st.runMsg = tr("导出失败：") + err.Error()
		a.clusterInvalidate()
		return
	}
	if a.window() == nil {
		return
	}
	name := fmt.Sprintf("cluster-run-%s-%s.%s", st.sel, time.Now().Format("20060102-150405"), format)
	filters := []mygo.FileFilter{{Name: strings.ToUpper(format), Extensions: []string{format}}}
	go func() {
		path, err := a.saveDialog(mygo.SaveDialogOptions{
			Parent:      a.window(),
			Title:       tr("导出运行结果"),
			DefaultPath: name,
			Filters:     filters,
		})
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			a.onMain(func() {
				st.runMsg = tr("导出失败：") + err.Error()
				a.clusterInvalidate()
			})
			return
		}
		a.onMain(func() {
			st.runMsg = tr("已导出到 ") + shortenHome(path)
			a.clusterInvalidate()
		})
	}()
}

// clusterRunButton is one button of the run panel: primary (the accent) for
// 运行, a plain surface button for 取消, 重试失败的 and the exports. Disabled it
// is dimmed and does nothing.
func clusterRunButton(c *ui.Context, t *ui.Theme, key, label string, primary, disabled bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab)
	color := t.Text
	if primary {
		el = el.Background(t.Accent)
		color = t.AccentText
	} else {
		el = el.Background(t.Surface).Border(1, t.Border)
	}
	if disabled {
		el = el.Disabled(true)
	} else if el.Hovered() {
		if primary {
			el = el.Background(t.AccentHover)
		} else {
			el = el.Background(t.SurfacePressed)
		}
	}
	buttonText(c, el, label, color)
	if !disabled && el.Clicked() {
		on()
	}
}

// clusterRunView is the 运行 panel under the monitor matrix: the task (one
// command line, or one runbook of the library), its settings, 运行 / 取消 and
// the result matrix of the last run.
func (a *App) clusterRunView(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry) {
	st.initRun()
	kind := cluster.KindCommand
	if st.runKind == cluster.KindRunbook {
		kind = cluster.KindRunbook
	}
	canRun := !st.runRunning && len(sel.Members) > 0 && !clusterTaskEmpty(st.runTask())
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Divider(c)
		// Title line: what this is, the run in flight with its progress, 取消.
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("运行")+" · "+sel.Name).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
			if st.runRunning {
				total := st.runTotal
				if total == 0 {
					total = len(sel.Members)
				}
				ui.Text(c, fmt.Sprintf(tr("运行中 %d/%d…"), st.runStarted, total)).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				if st.runCancelling {
					ui.Text(c, tr("正在取消…")).FontSize(fontMicro).TextColor(t.Danger).SingleLine()
				}
			}
			ui.Spacer(c)
			if st.runRunning {
				clusterRunButton(c, t, "cluster:run:cancel", tr("取消"), false, st.runCancelling, func() {
					a.cancelClusterRun()
				})
			}
		})
		// The task kind and, for a runbook, the dry-run guard.
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ctSegmented(c, t, func() {
				if el := ctSegment(c, t, "cluster:run:kind:cmd", tr("命令行"), kind == cluster.KindCommand); el.Clicked() && kind != cluster.KindCommand {
					st.runKind = cluster.KindCommand
					a.clusterInvalidate()
				}
				if el := ctSegment(c, t, "cluster:run:kind:runbook", tr("脚本库脚本"), kind == cluster.KindRunbook); el.Clicked() && kind != cluster.KindRunbook {
					st.runKind = cluster.KindRunbook
					a.clusterInvalidate()
				}
			})
			if kind == cluster.KindRunbook {
				ui.Checkbox(c.Key("cluster:run:dry"), &st.runDry, tr("dry-run（只跑只读守卫）"))
			}
		})
		// The task itself.
		if kind == cluster.KindRunbook {
			entries := a.clusterRunbooks(st)
			if len(entries) == 0 {
				ui.Text(c, tr("脚本库里还没有可用的脚本")).FontSize(fontMicro).TextColor(t.TextMuted)
			} else {
				ui.Scroll(c).MaxHeight(clusterRunListMaxH).Children(func() {
					ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).Children(func() {
						for _, e := range entries {
							e := e
							opsPickChip(c, t, "cluster:run:rb:"+e.ID, e.Title, e.ID, st.runBook == e.ID, func() {
								st.runBook = e.ID
								a.clusterInvalidate()
							})
						}
					})
				})
			}
		} else {
			ui.TextInput(c.Key("cluster:run:cmd"), &st.runCmd).Placeholder("uptime").
				Label(tr("要运行的命令")).FillWidth()
		}
		// Concurrency, failure policy and 运行.
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			conc := float64(st.runConc)
			ui.Column(c).Width(140).Gap(4).Children(func() {
				ui.Text(c, tr("并发上限")).FontSize(fontMicro).TextColor(t.TextMuted)
				if ui.NumberInput(c.Key("cluster:run:conc"), &conc, 1, 32, 1).Changed() {
					st.runConc = int(conc)
				}
			})
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, tr("失败策略")).FontSize(fontMicro).TextColor(t.TextMuted)
				ctSegmented(c, t, func() {
					if el := ctSegment(c, t, "cluster:run:fail:continue", tr("继续"), !st.runFailFast); el.Clicked() && st.runFailFast {
						st.runFailFast = false
						a.clusterInvalidate()
					}
					if el := ctSegment(c, t, "cluster:run:fail:stop", tr("立刻停"), st.runFailFast); el.Clicked() && !st.runFailFast {
						st.runFailFast = true
						a.clusterInvalidate()
					}
				})
			})
			ui.Spacer(c)
			clusterRunButton(c, t, "cluster:run:start", tr("运行"), true, !canRun, func() {
				a.startClusterRun(sel.Name)
			})
		})
		if st.runMsg != "" {
			ui.Text(c, st.runMsg).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		a.clusterRunMatrix(c, t, st, sel)
	})
}

// clusterRunMatrix is the result area of the run panel: the one-line summary
// with 重试失败的 when a run landed, the two exports (there before the first
// run too: clicking one with nothing to export says so), and, once a run
// landed, the column headers and one row per host.
func (a *App) clusterRunMatrix(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry) {
	report := st.runReport
	hasRows := st.runHas && len(report.Results) > 0
	canRetry := !st.runRunning && len(report.FailedHosts()) > 0
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		if hasRows {
			ui.Text(c, clusterRunSummaryLine(report)).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
		if hasRows {
			clusterRunButton(c, t, "cluster:run:retry", tr("重试失败的"), false, !canRetry, func() {
				a.retryClusterRun()
			})
		}
		clusterRunButton(c, t, "cluster:run:export:json", tr("导出结果 JSON"), false, false, func() {
			a.exportClusterRun(healthExportJSON)
		})
		clusterRunButton(c, t, "cluster:run:export:csv", tr("导出结果 CSV"), false, false, func() {
			a.exportClusterRun(healthExportCSV)
		})
	})
	if !hasRows {
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctColHeader(c, t, tr("主机"), 0, true)
		ctColHeader(c, t, tr("状态"), clusterRunStatusW, false)
		ctColHeader(c, t, tr("退出码"), clusterRunExitW, false)
		ui.Text(c, tr("摘要")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Grow(2)
	})
	ui.Divider(c)
	ui.Scroll(c).MaxHeight(clusterRunRowsMaxH).Children(func() {
		for i, row := range report.Results {
			a.clusterRunMatrixRow(c, t, st, sel, row)
			if i < len(report.Results)-1 {
				ui.Divider(c)
			}
		}
	})
}

// clusterRunMatrixRow is one host of the result matrix: host, status badge,
// exit code and the digest of its output. A click opens stdout / stderr / error
// under the row (panelsExpand + panelsDetail), one row at a time, and a second
// click closes it.
func (a *App) clusterRunMatrixRow(c *ui.Context, t *ui.Theme, st *clusterState, sel *clusterEntry, r daemon.BatchResult) {
	key := sel.Name + ":" + r.Host
	open := st.runExpanded == key
	clicked := panelsRow(c, t, "cluster:run:row:"+key, open, func() {
		ui.Text(c, r.Host).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(r.Host)
		ctBadge(c, t, batchStatusLabel(r.Status), clusterRunStatusColor(t, r.Status), clusterRunStatusW)
		ui.Text(c, clusterRunExitText(r)).Width(clusterRunExitW).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, r.Summary()).Grow(2).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
	if clicked {
		st.runExpanded = ""
		if !open {
			st.runExpanded = key
		}
		open = !open
		a.clusterInvalidate()
	}
	if !open {
		return
	}
	panelsExpand(c, t, func() {
		panelsDetail(c, t, tr("运行输出 · ")+r.Host, clusterRunRowDetail(r))
	})
}
