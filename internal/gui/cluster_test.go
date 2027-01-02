package gui

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// clusterTestHosts is the catalogue the cluster tests resolve against.
func clusterTestHosts(aliases ...string) map[string]*config.Host {
	out := make(map[string]*config.Host, len(aliases))
	for _, a := range aliases {
		out[a] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
	}
	return out
}

// clusterTestApp is a window whose agent's config carries the given hosts and
// clusters, with the monitor's one-host health read replaced by fetch so no
// daemon runs.
func clusterTestApp(t *testing.T, hosts map[string]*config.Host, clusters map[string]config.Cluster,
	fetch func(ctx context.Context, host string) (health.Snapshot, error)) *App {
	t.Helper()
	a := readyApp()
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		if cfg.Hosts == nil {
			cfg.Hosts = map[string]*config.Host{}
		}
		for alias, h := range hosts {
			cfg.Hosts[alias] = h
		}
		cfg.Clusters = clusters
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.clusterFetch = fetch
	// The 服务器 page lists the catalogue's hosts: the clusters' members are
	// drawn as that page's own server rows, so the test app carries the host
	// list the config was just given.
	aliases := make([]string, 0, len(hosts))
	for alias := range hosts {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	a.mu.Lock()
	for _, alias := range aliases {
		h := hosts[alias]
		a.hosts = append(a.hosts, proto.HostInfo{
			Alias: alias, Addr: h.Addr, User: h.User, Group: h.Group,
			Tags: h.Tags, Auth: string(h.Auth.Type),
		})
	}
	a.mu.Unlock()
	return a
}

// clusterTestFetch answers four hosts with the four states of the matrix: ok,
// warn (a warning alert), alert (a critical alert) and a failed read.
func clusterTestFetch(t *testing.T) func(ctx context.Context, host string) (health.Snapshot, error) {
	t.Helper()
	ts := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	return func(ctx context.Context, host string) (health.Snapshot, error) {
		switch host {
		case "web-1":
			return health.Snapshot{Host: host, TS: ts, Current: &health.Sample{
				CPUPct: 12.5, MemPct: 34, DiskPct: 56.5, Load1: 0.42,
			}}, nil
		case "web-2":
			return health.Snapshot{Host: host, TS: ts, Current: &health.Sample{
				CPUPct: 40, MemPct: 60, DiskPct: 70, Load1: 1.5,
			}, Alerts: []health.Alert{{
				Kind: health.AlertMemory, Severity: health.SeverityWarning,
				Message: "memory over warning threshold",
			}}}, nil
		case "db-1":
			return health.Snapshot{Host: host, TS: ts, Current: &health.Sample{
				CPUPct: 90, MemPct: 80, DiskPct: 50, Load1: 3.1,
			}, Alerts: []health.Alert{{
				Kind: health.AlertDisk, Severity: health.SeverityCritical,
				Message: "disk usage critical",
			}}}, nil
		case "db-2":
			return health.Snapshot{}, errors.New("dial 10.0.0.9:22: connection refused")
		}
		return health.Snapshot{}, fmt.Errorf("no such host %s", host)
	}
}

// clusterWaitRead waits until the matrix for the named cluster is on screen
// (the read happens on its own goroutine, as it does in the window).
func clusterWaitRead(t *testing.T, a *App, tt *ui.Tester, name string, rows int) {
	t.Helper()
	st := a.ensureCluster()
	waitTrue(t, "the cluster matrix of "+name, func() bool {
		tt.Frame()
		return st.loadedFor == name && len(st.rows) == rows
	})
	tt.Frame()
}

// clusterTester renders the 服务器 page — where the clusters are sections now
// — with one cluster's section opened, and returns the tester. name "" leaves
// every section folded.
func clusterTester(t *testing.T, a *App, name string, w, h int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.serversView, w, h)
	tt.Frame()
	if name != "" {
		clusterExpand(t, tt, name)
	}
	return tt
}

// clusterExpand clicks a cluster's section header to open or fold it.
func clusterExpand(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("click the %s cluster section: %v", name, err)
	}
	tt.Frame()
}

// TestClusterNoSectionWithoutClusters: a config without clusters draws no
// cluster section on the 服务器 page: no heading, no matrix, and the hosts are
// still listed under their own group.
func TestClusterNoSectionWithoutClusters(t *testing.T) {
	a := clusterTestApp(t, clusterTestHosts("web-1"), nil, nil)
	tt := ui.NewTester(a.serversView, 900, 600)
	tt.Frame()
	for _, gone := range []string{"集群", "监控矩阵 · ", "未读取"} {
		if tt.HasText(gone) {
			t.Fatalf("a config without clusters drew %q: %v", gone, tt.Texts())
		}
	}
	if _, ok := tt.Find("web-1"); !ok {
		t.Fatalf("the server list lost its host: %v", tt.Texts())
	}
}

// TestClusterSectionsInTheServerManager: the configured clusters are sections
// of the 服务器 page in name order, each with its member count, its roles and a
// health summary; all folded at first (nothing is read), and opening one reads
// its matrix, lists its members as server rows, and folds the one before it.
func TestClusterSectionsInTheServerManager(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod":  {Members: []string{"web-1", "web-2"}, Roles: map[string]string{"web-1": "primary", "web-2": "replica"}},
		"stage": {Tags: []string{"staging"}},
	}
	hosts := clusterTestHosts("web-1", "web-2", "db-1")
	hosts["db-1"].Tags = []string{"staging"}
	a := clusterTestApp(t, hosts, clusters, clusterTestFetch(t))
	a.openServers()
	tt := ui.NewTester(a.serversView, 1000, 700)
	tt.Frame()

	for _, want := range []string{"集群", "prod", "stage", "2 个成员", "1 个成员",
		"角色：web-1=primary、web-2=replica", "未读取"} {
		if !tt.HasText(want) {
			t.Fatalf("the server page is missing %q: %v", want, tt.Texts())
		}
	}
	// Every section is folded: nothing was read and no matrix is drawn.
	if st := a.ensureCluster(); st.sel != "" || st.loadedFor != "" || st.loading {
		t.Fatalf("a cluster section opened on its own: sel=%q loadedFor=%q loading=%v", st.sel, st.loadedFor, st.loading)
	}
	if tt.HasText("监控矩阵 · prod") {
		t.Fatalf("a folded cluster drew its matrix: %v", tt.Texts())
	}
	// prod is listed before stage (name order).
	prod, ok := tt.Find("prod")
	if !ok {
		t.Fatalf("no prod section: %v", tt.Texts())
	}
	stage, ok := tt.Find("stage")
	if !ok {
		t.Fatalf("no stage section: %v", tt.Texts())
	}
	if prod.Y >= stage.Y {
		t.Fatalf("the clusters are not in name order: prod y=%.0f stage y=%.0f", prod.Y, stage.Y)
	}

	// Opening prod reads its matrix and lists its members as server rows: the
	// member is in the cluster section and in its host group, so its row is
	// drawn twice (a row is an entry: its 连接 is in the panel it opens).
	clusterExpand(t, tt, "prod")
	clusterWaitRead(t, a, tt, "prod", 2)
	if !tt.HasText("监控矩阵 · prod") {
		t.Fatalf("the matrix did not open with the section: %v", tt.Texts())
	}
	if got := countExactLabel(tt, "选择 web-1"); got != 2 {
		t.Fatalf("the web-1 row is drawn %d times, want 2 (its host group and its cluster): %v", got, tt.Texts())
	}
	if tt.HasText("连接 web-1") {
		t.Fatalf("a folded member row shows its actions: %v", tt.Texts())
	}
	if !tt.HasText("正常 1 · 警告 1") {
		t.Fatalf("the section's health summary does not count the members: %v", tt.Texts())
	}

	// Opening stage folds prod: one section at a time.
	clusterExpand(t, tt, "stage")
	clusterWaitRead(t, a, tt, "stage", 1)
	if !tt.HasText("监控矩阵 · stage") {
		t.Fatalf("the matrix did not follow the section: %v", tt.Texts())
	}
	if tt.HasText("监控矩阵 · prod") {
		t.Fatalf("the previous cluster's matrix stayed: %v", tt.Texts())
	}
	if _, ok := tt.Find("db-1"); !ok {
		t.Fatalf("stage's member db-1 is not on the page: %v", tt.Texts())
	}
	if got := countExactLabel(tt, "选择 web-1"); got != 1 {
		t.Fatalf("the web-1 row is drawn %d times, want 1 (its host group only): %v", got, tt.Texts())
	}
	if a.ensureCluster().sel != "stage" {
		t.Fatalf("sel = %q, want stage", a.ensureCluster().sel)
	}
}

// TestClusterSectionHoldsMatrixAndRunPanel: an open cluster's section holds
// its monitor matrix, its member rows and the 运行 panel, all between its
// header and the next cluster's header, inside the 服务器 page's own list.
func TestClusterSectionHoldsMatrixAndRunPanel(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod":  {Members: []string{"web-1", "web-2"}},
		"stage": {Members: []string{"web-1"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	a.openServers()
	// 900 wide: the single-list layout, where a member row is an expandable
	// entry like every other row (the wide window selects the host instead;
	// see the split tests in servers_split_test.go).
	tt := clusterTester(t, a, "prod", 900, 1000)
	clusterWaitRead(t, a, tt, "prod", 2)

	line := func(label string) float32 {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q is not on the server page: %v", label, tt.Texts())
		}
		return r.Y
	}
	head := line(tr("展开或收起集群 ") + "prod")
	matrix := line("监控矩阵 · prod")
	run := line("运行 · prod")
	next := line(tr("展开或收起集群 ") + "stage")
	if !(head < matrix && matrix < run && run < next) {
		t.Fatalf("the section does not hold the matrix and the run panel in order: header=%.0f matrix=%.0f run=%.0f next section=%.0f",
			head, matrix, run, next)
	}
	// The member hosts are the manager's own rows inside the section too.
	for _, want := range []string{"选择 web-1", "选择 web-2"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the open cluster does not list its member as a server row (%q): %v", want, tt.Texts())
		}
	}
	// A member row opens its actions like every other row: the cluster's own
	// row (its key carries the cluster's name), one row at a time.
	a.hostsUI.openRow = "srv:cl:prod:row:web-1"
	tt.Frame()
	if _, ok := tt.Find("连接 web-1"); !ok {
		t.Fatalf("the member row does not open its actions: %v", tt.Texts())
	}
	a.hostsUI.openRow = ""
	tt.Frame()
	// The host groups are still there, below the clusters.
	ungrouped := line(tr("未分组"))
	if ungrouped < next {
		t.Fatalf("the host groups are not below the cluster sections: 未分组=%.0f, stage=%.0f", ungrouped, next)
	}
}

// TestClusterSectionFitsANarrowWindow: the section header and the open
// section fit the 720-DIP window the main window allows, with the role and
// notes text elided instead of pushing the row sideways.
func TestClusterSectionFitsANarrowWindow(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2"},
			Roles: map[string]string{"web-1": "primary", "web-2": "replica"},
			Notes: "生产集群，改动需要双人确认"},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	a.openServers()
	tt := clusterTester(t, a, "prod", 720, 620)
	clusterWaitRead(t, a, tt, "prod", 2)
	for _, txt := range tt.Texts() {
		r, ok := tt.Find(txt)
		if !ok || strings.TrimSpace(txt) == "" {
			continue
		}
		if r.X+r.W > 721 {
			t.Errorf("%q runs past the right edge at 720 wide: x=%.0f..%.0f", txt, r.X, r.X+r.W)
		}
	}
}

// TestClusterSectionsFollowTheFilter: a search that matches no member of a
// cluster hides its section too, and the open section stays (its matrix is
// what the operator is looking at). Clearing the filter brings them back.
func TestClusterSectionsFollowTheFilter(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod":  {Members: []string{"web-1", "web-2"}},
		"stage": {Members: []string{"db-1"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-1"), clusters, clusterTestFetch(t))
	a.openServers()
	tt := ui.NewTester(a.serversView, 1000, 800)
	tt.Frame()
	clusterExpand(t, tt, "prod")
	clusterWaitRead(t, a, tt, "prod", 2)

	a.serverQuery = "web-1"
	tt.Frame()
	if !tt.HasText("展开或收起集群 prod") {
		t.Fatalf("the filter hid the cluster that has a matching member: %v", tt.Texts())
	}
	// stage has no member matching web-1: its section is hidden.
	if tt.HasText("展开或收起集群 stage") {
		t.Fatalf("the filter kept a cluster without a matching member: %v", tt.Texts())
	}
	// Only the matching member is listed as a row of the open cluster, and the
	// matrix (what the operator is reading) is still there.
	if got := countExactLabel(tt, "选择 web-1"); got != 2 {
		t.Fatalf("the web-1 row is drawn %d times, want 2 (its group and the open cluster): %v", got, tt.Texts())
	}
	if got := countExactLabel(tt, "选择 web-2"); got != 0 {
		t.Fatalf("the filter kept a non-matching member row: %v", tt.Texts())
	}
	if !tt.HasText("监控矩阵 · prod") {
		t.Fatalf("the filter hid the open cluster's matrix: %v", tt.Texts())
	}

	a.serverQuery = ""
	tt.Frame()
	if !tt.HasText("展开或收起集群 stage") {
		t.Fatalf("clearing the filter did not bring the hidden cluster back: %v", tt.Texts())
	}
}

// TestClusterWindowMatrixStates: one row per member in member order, the four
// states (ok / warn / alert / error) with their badges and colours, the metric
// columns, and the alert count.
func TestClusterWindowMatrixStates(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2", "db-1", "db-2"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-1", "db-2"), clusters, clusterTestFetch(t))
	var theme *ui.Theme
	tt := ui.NewTester(func(c *ui.Context) {
		theme = a.applyTheme(c)
		a.serversView(c)
	}, 1100, 700)
	tt.Frame()
	clusterExpand(t, tt, "prod")
	clusterWaitRead(t, a, tt, "prod", 4)

	st := a.ensureCluster()
	wantStatus := []string{"ok", "warn", "alert", "error"}
	for i, host := range []string{"web-1", "web-2", "db-1", "db-2"} {
		if st.rows[i].Host != host {
			t.Fatalf("row %d = %q, want %q (member order)", i, st.rows[i].Host, host)
		}
		if st.rows[i].Status != wantStatus[i] {
			t.Fatalf("row %s status = %q, want %q", host, st.rows[i].Status, wantStatus[i])
		}
	}
	if st.rows[3].Error == "" || !strings.Contains(st.rows[3].Error, "connection refused") {
		t.Fatalf("the failed member's error = %q", st.rows[3].Error)
	}

	// The rows are drawn in member order.
	lastY := float32(-1)
	for _, host := range []string{"web-1", "web-2", "db-1", "db-2"} {
		r, ok := tt.Find(host)
		if !ok {
			t.Fatalf("the matrix is missing %q: %v", host, tt.Texts())
		}
		if r.Y <= lastY {
			t.Fatalf("the matrix is not in member order: %q y=%.1f after %.1f", host, r.Y, lastY)
		}
		lastY = r.Y
	}
	// The badges: one per row. 告警 is also the name of the alerts column, so it
	// is counted rather than found by rect; the other two are checked on their
	// own row.
	wantBadges := map[string]int{"正常": 1, "警告": 1, "告警": 2, "错误": 1}
	for label, want := range wantBadges {
		if got := countExactLabel(tt, label); got != want {
			t.Fatalf("badge %q appears %d times, want %d: %v", label, got, want, tt.Texts())
		}
	}
	for host, status := range map[string]string{"web-1": "ok", "web-2": "warn"} {
		row, ok := tt.Find(host)
		if !ok {
			t.Fatalf("the row of %s is missing: %v", host, tt.Texts())
		}
		badge, ok := tt.Find(clusterStatusLabel(status))
		if !ok {
			t.Fatalf("no %q badge for %s: %v", clusterStatusLabel(status), host, tt.Texts())
		}
		if badge.X < row.X || badge.Y < row.Y-0.5 || badge.Y > row.Y+row.H+0.5 {
			t.Fatalf("the %s badge %+v is not on its row %+v", status, badge, row)
		}
	}
	// The metrics of the ok row are shown; a failed row shows a dash, not 0 %.
	for _, want := range []string{"12.5%", "34.0%", "56.5%", "0.42"} {
		if !tt.HasText(want) {
			t.Fatalf("the matrix is missing the metric %q: %v", want, tt.Texts())
		}
	}
	for _, text := range tt.Texts() {
		if text == "0.0%" || text == "0.00" {
			t.Fatalf("a failed row showed %q instead of a dash: %v", text, tt.Texts())
		}
	}
	// Five dashes on the failed row (CPU, memory, disk, load, alerts) plus
	// the ok row's empty alerts cell.
	if got := countExactLabel(tt, "—"); got != 6 {
		t.Fatalf("the matrix shows %d dashes, want 6 (5 on the failed row + 1 empty alerts cell): %v", got, tt.Texts())
	}

	// The colours follow the state: green ok, amber warn, red alert/error.
	if clusterStatusColor(theme, "ok") != theme.Success || clusterStatusColor(theme, "warn") != theme.Warning {
		t.Fatal("ok/warn badges do not use the success/warning colours")
	}
	if clusterStatusColor(theme, "alert") != theme.Danger || clusterStatusColor(theme, "error") != theme.Danger {
		t.Fatal("alert/error badges do not use the danger colour")
	}
}

// TestClusterWindowRowExpandsOneAtATime: a click on a member row opens its
// detail under that row (between it and the next), a second click closes it,
// and opening another row closes the one before it.
func TestClusterWindowRowExpandsOneAtATime(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2", "db-1", "db-2"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-1", "db-2"), clusters, clusterTestFetch(t))
	tt := clusterTester(t, a, "prod", 1100, 700)
	clusterWaitRead(t, a, tt, "prod", 4)

	// Default: nothing is open.
	for _, gone := range []string{"状态 · web-2", "状态 · db-2"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("a row is open before any click (%q): %v", gone, tt.Texts())
		}
	}

	// Open web-2: its detail sits under it and above the next row.
	if err := tt.Click("web-2"); err != nil {
		t.Fatalf("click web-2: %v", err)
	}
	tt.Frame()
	row, ok := tt.Find("web-2")
	if !ok {
		t.Fatalf("the web-2 row is gone: %v", tt.Texts())
	}
	next, ok := tt.Find("db-1")
	if !ok {
		t.Fatalf("the next row is gone: %v", tt.Texts())
	}
	detail, ok := tt.Find("状态 · web-2")
	if !ok {
		t.Fatalf("the open row has no detail under it: %v", tt.Texts())
	}
	if !(detail.Y > row.Y && detail.Y < next.Y) {
		t.Fatalf("the detail (y=%.1f) is not between its row (y=%.1f) and the next one (y=%.1f)",
			detail.Y, row.Y, next.Y)
	}
	if !tt.HasText("memory over warning threshold") {
		t.Fatalf("the open row does not list its alert: %v", tt.Texts())
	}
	if !tt.HasText("告警数: 1") {
		t.Fatalf("the open row does not give the alert count: %v", tt.Texts())
	}

	// Opening another row closes the first: one detail at a time.
	if err := tt.Click("db-2"); err != nil {
		t.Fatalf("click db-2: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("状态 · web-2"); ok {
		t.Fatalf("the first row stayed open: %v", tt.Texts())
	}
	if _, ok := tt.Find("状态 · db-2"); !ok {
		t.Fatalf("the second row did not open: %v", tt.Texts())
	}
	if !tt.HasText("connection refused") {
		t.Fatalf("the failed row does not show why it failed: %v", tt.Texts())
	}

	// Clicking the open row again closes it.
	if err := tt.Click("db-2"); err != nil {
		t.Fatalf("click db-2 again: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("状态 · db-2"); ok {
		t.Fatalf("the detail stayed open after a second click: %v", tt.Texts())
	}
	if a.ensureCluster().expanded != "" {
		t.Fatalf("expanded = %q after closing", a.ensureCluster().expanded)
	}
}

// TestClusterWindowFetchIsBoundedAndIsolated: twenty members are read five at a
// time at most, and one member failing is that row's error, not the matrix's.
func TestClusterWindowFetchIsBoundedAndIsolated(t *testing.T) {
	var members []string
	for i := 0; i < 20; i++ {
		members = append(members, fmt.Sprintf("host-%02d", i))
	}
	var inFlight, peak int32
	ts := time.Now()
	fetch := func(ctx context.Context, host string) (health.Snapshot, error) {
		n := atomic.AddInt32(&inFlight, 1)
		for {
			old := atomic.LoadInt32(&peak)
			if n <= old || atomic.CompareAndSwapInt32(&peak, old, n) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		if host == "host-07" {
			return health.Snapshot{}, errors.New("timeout talking to " + host)
		}
		return health.Snapshot{Host: host, TS: ts, Current: &health.Sample{CPUPct: 1}}, nil
	}
	a := clusterTestApp(t, clusterTestHosts(members...),
		map[string]config.Cluster{"big": {Members: members}}, fetch)
	tt := clusterTester(t, a, "big", 1100, 700)
	clusterWaitRead(t, a, tt, "big", 20)

	if got := atomic.LoadInt32(&peak); got > clusterFetchConcurrency {
		t.Fatalf("%d reads ran at once, want at most %d", got, clusterFetchConcurrency)
	} else if got < 2 {
		t.Fatalf("the members were read one at a time (peak %d): the reads are not concurrent", got)
	}
	st := a.ensureCluster()
	for i, r := range st.rows {
		if r.Host != members[i] {
			t.Fatalf("row %d = %q, want %q", i, r.Host, members[i])
		}
		// Only host-07 failed; every other row is ok.
		if (r.Host == "host-07") != (r.Status == "error") {
			t.Fatalf("row %s status = %q", r.Host, r.Status)
		}
	}
	if !tt.HasText("timeout talking to host-07") && !tt.HasText("错误") {
		t.Fatalf("the failed member is not on screen: %v", tt.Texts())
	}
}

// TestClusterWindowSwitchCancelsTheReadInFlight: picking another cluster
// cancels the read still running for the first one, and its late answer never
// reaches the screen.
func TestClusterWindowSwitchCancelsTheReadInFlight(t *testing.T) {
	cancelled := make(chan struct{}, 1)
	fetch := func(ctx context.Context, host string) (health.Snapshot, error) {
		if host == "slow-1" {
			<-ctx.Done()
			select {
			case cancelled <- struct{}{}:
			default:
			}
			return health.Snapshot{}, ctx.Err()
		}
		return health.Snapshot{Host: host, TS: time.Now(), Current: &health.Sample{CPUPct: 5}}, nil
	}
	// Opening alpha starts its read (the slow one); clicking beta then folds
	// alpha and opens beta, so the read in flight when beta is clicked is
	// alpha's.
	clusters := map[string]config.Cluster{
		"alpha": {Members: []string{"slow-1"}},
		"beta":  {Members: []string{"quick-1"}},
	}
	a := clusterTestApp(t, clusterTestHosts("slow-1", "quick-1"), clusters, fetch)
	tt := clusterTester(t, a, "", 1000, 700)
	clusterExpand(t, tt, "alpha")

	// alpha is open and its read blocks until the context ends.
	st := a.ensureCluster()
	if st.sel != "alpha" || !st.loading {
		t.Fatalf("the first read did not start: sel=%q loading=%v", st.sel, st.loading)
	}
	if err := tt.Click("beta"); err != nil {
		t.Fatalf("click beta: %v", err)
	}
	tt.Frame()
	clusterWaitRead(t, a, tt, "beta", 1)

	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("switching clusters did not cancel the read in flight")
	}
	// The cancelled read's answer was dropped: the rows are beta's.
	time.Sleep(20 * time.Millisecond)
	tt.Frame()
	st = a.ensureCluster()
	if st.loadedFor != "beta" || len(st.rows) != 1 || st.rows[0].Host != "quick-1" {
		t.Fatalf("the cancelled read landed on screen: loadedFor=%q rows=%+v", st.loadedFor, st.rows)
	}
	if _, ok := tt.Find("slow-1"); ok {
		// slow-1 is still listed under its host group, but it is no longer a
		// member row of an open cluster: one row, not two.
		if got := countExactLabel(tt, "选择 slow-1"); got != 1 {
			t.Fatalf("the old cluster's member stayed in the open section: %v", tt.Texts())
		}
	}
}

// TestClusterWindowExportJSONAndCSV: the pure export part writes the matrix in
// both formats, and the dialog-less path says there is nothing to export yet.
func TestClusterWindowExportJSONAndCSV(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2", "db-2"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	tt := clusterTester(t, a, "prod", 1000, 700)
	clusterWaitRead(t, a, tt, "prod", 3)

	st := a.ensureCluster()
	// With no rows read there is nothing to export.
	a.clusterSt = &clusterState{}
	a.exportCluster(healthExportJSON)
	if got := a.ensureCluster().msg; got != tr("还没有可导出的行") {
		t.Fatalf("exporting before a read said %q", got)
	}
	a.clusterSt = st

	js, err := clusterExportBytes(st.sel, st.rows, healthExportJSON)
	if err != nil {
		t.Fatalf("export JSON: %v", err)
	}
	var doc struct {
		Cluster string              `json:"cluster"`
		Rows    []health.ClusterRow `json:"rows"`
	}
	if err := json.Unmarshal(js, &doc); err != nil {
		t.Fatalf("the JSON export does not parse: %v\n%s", err, js)
	}
	if doc.Cluster != "prod" || len(doc.Rows) != 3 {
		t.Fatalf("JSON export = %+v", doc)
	}
	if doc.Rows[0].Host != "web-1" || doc.Rows[0].Status != "ok" {
		t.Fatalf("the first JSON row = %+v", doc.Rows[0])
	}
	if doc.Rows[2].Host != "db-2" || doc.Rows[2].Status != "error" || doc.Rows[2].Error == "" {
		t.Fatalf("the failed JSON row = %+v", doc.Rows[2])
	}

	cs, err := clusterExportBytes(st.sel, st.rows, healthExportCSV)
	if err != nil {
		t.Fatalf("export CSV: %v", err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(cs))).ReadAll()
	if err != nil {
		t.Fatalf("the CSV export does not parse: %v\n%s", err, cs)
	}
	if len(rows) != 4 {
		t.Fatalf("CSV rows = %d, want a header and three members:\n%s", len(rows), cs)
	}
	if got := strings.Join(rows[0], ","); got != "host,status,cpu_pct,mem_pct,disk_pct,load1,alerts,severity,error,updated_at" {
		t.Fatalf("CSV header = %q", got)
	}
	if rows[1][0] != "web-1" || rows[1][1] != "ok" || rows[1][2] != "12.5" || rows[1][5] != "0.42" {
		t.Fatalf("the first CSV row = %v", rows[1])
	}
	if rows[3][0] != "db-2" || rows[3][1] != "error" || !strings.Contains(rows[3][8], "connection refused") {
		t.Fatalf("the failed CSV row = %v", rows[3])
	}
	if _, err := clusterExportBytes(st.sel, st.rows, "xml"); err == nil {
		t.Fatal("an unknown export format was accepted")
	}

	// The headless export path writes nothing and asks no dialog.
	st.msg = ""
	a.exportCluster(healthExportJSON)
	if st.msg != "" {
		t.Fatalf("the headless export left a message %q", st.msg)
	}
}

// TestClusterWindowInEnglishHasNoChinese: every string the window shows has an
// English text (the alert messages come from the host and are the fixture's).
func TestClusterWindowInEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2", "db-1", "db-2"},
			Roles: map[string]string{"web-1": "primary"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-1", "db-2"), clusters, clusterTestFetch(t))
	// readyApp pins the language to zh, so the switch comes after the app.
	setLanguage("en")
	tt := clusterTester(t, a, "prod", 1100, 700)
	clusterWaitRead(t, a, tt, "prod", 4)
	// Open every row's detail in turn so its labels are rendered too.
	for _, host := range []string{"web-1", "web-2", "db-1", "db-2"} {
		if err := tt.Click(host); err != nil {
			t.Fatalf("click %s: %v", host, err)
		}
		tt.Frame()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("the cluster window leaked Chinese with %s open: %q", host, text)
			}
		}
	}
	// The server page without any cluster too.
	empty := clusterTestApp(t, nil, nil, nil)
	setLanguage("en")
	tt2 := ui.NewTester(empty.serversView, 900, 600)
	tt2.Frame()
	for _, text := range tt2.Texts() {
		if containsHan(text) {
			t.Fatalf("the server page without clusters leaked Chinese: %q", text)
		}
	}
}

// TestClusterHasNoPageOfItsOwn: 集群 is not a page any more — no menu button,
// no page tab — because the clusters are sections of the 服务器 page.
func TestClusterHasNoPageOfItsOwn(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if _, ok := tt.Find(tr("集群")); ok {
		t.Fatalf("the menu row still offers a 集群 button: %v", tt.Texts())
	}
	for _, id := range pageIDs {
		if id == "cluster" {
			t.Fatalf("pageIDs still lists a cluster page: %v", pageIDs)
		}
	}
	a.openServers()
	tt.Frame()
	if a.activePage != pageServers || !a.pageOpen(pageServers) {
		t.Fatalf("the 服务器 page is not in front as a tab: active=%q pages=%v", a.activePage, a.pages)
	}
	if _, ok := tt.Find("切换到 " + tr("集群")); ok {
		t.Fatalf("the strip carries a 集群 page tab: %v", tt.Texts())
	}
}

// TestClusterLangCoversEveryTrInSource: every tr("...") literal in cluster.go
// has an English entry, so a new string cannot ship without one.
func TestClusterLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	src, err := os.ReadFile("cluster.go")
	if err != nil {
		t.Fatalf("read cluster.go: %v", err)
	}
	keys := re.FindAllStringSubmatch(string(src), -1)
	if len(keys) == 0 {
		t.Fatal("no tr() literal found in cluster.go; the scan is broken")
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("missing English text for tr(%q)", m[1])
		}
	}
}

// TestClusterWindowCloseCancelsTheReadInFlight: closing the window cancels the
// read still in flight for it, and its late answer never reaches the state.
func TestClusterWindowCloseCancelsTheReadInFlight(t *testing.T) {
	cancelled := make(chan struct{}, 1)
	fetch := func(ctx context.Context, host string) (health.Snapshot, error) {
		<-ctx.Done()
		select {
		case cancelled <- struct{}{}:
		default:
		}
		return health.Snapshot{}, ctx.Err()
	}
	clusters := map[string]config.Cluster{"alpha": {Members: []string{"slow-1"}}}
	a := clusterTestApp(t, clusterTestHosts("slow-1"), clusters, fetch)
	a.openServers()
	clusterTester(t, a, "alpha", 1000, 700)
	if !a.ensureCluster().loading {
		t.Fatal("the read did not start")
	}
	a.closeServers()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("closing the window did not cancel the read in flight")
	}
	time.Sleep(20 * time.Millisecond)
	st := a.ensureCluster()
	if st.loading || st.loadedFor != "" || len(st.rows) != 0 {
		t.Fatalf("the cancelled read landed after the window closed: loading=%v loadedFor=%q rows=%+v",
			st.loading, st.loadedFor, st.rows)
	}
}

// ── the 运行 panel (cluster M2) ─────────────────────────────────────────────

// clusterRunCall is one call the fake run seam saw.
type clusterRunCall struct {
	Targets []string
	Task    cluster.Task
	Opts    cluster.Options
}

// clusterRunFake is the 运行 panel's test seam (a.clusterRun): it records every
// call and answers from reply, on the worker goroutine as the real run does.
type clusterRunFake struct {
	mu    sync.Mutex
	calls []clusterRunCall
	reply func(call clusterRunCall, ctx context.Context) daemon.BatchReport
}

func (f *clusterRunFake) fn() clusterRunFunc {
	return func(ctx context.Context, targets []string, task cluster.Task, opts cluster.Options) daemon.BatchReport {
		c := clusterRunCall{Targets: append([]string(nil), targets...), Task: task, Opts: opts}
		f.mu.Lock()
		f.calls = append(f.calls, c)
		reply := f.reply
		f.mu.Unlock()
		return reply(c, ctx)
	}
}

func (f *clusterRunFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *clusterRunFake) callAt(i int) clusterRunCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.calls) {
		return clusterRunCall{}
	}
	return f.calls[i]
}

// clusterRunRow is one row of a fake run report: an exit code is only given to
// rows that ran (a skipped or cancelled row never got one).
func clusterRunRow(host, status string, exit int, stdout, stderr, errMsg string) daemon.BatchResult {
	r := daemon.BatchResult{Host: host, Status: status, Stdout: stdout, Stderr: stderr, Error: errMsg, DurationMs: 12}
	if status == daemon.BatchOK || status == daemon.BatchFailed {
		code := exit
		r.ExitCode = &code
	}
	return r
}

// clusterRunReport builds the report the fake returns.
func clusterRunReport(targets []string, rows ...daemon.BatchResult) daemon.BatchReport {
	rep := daemon.BatchReport{Op: proto.OpExec, Targets: targets, Results: rows, DurationMs: 20}
	rep.OK = true
	for _, r := range rows {
		if !r.OK() {
			rep.OK = false
		}
	}
	return rep
}

// clusterRunWait waits until the run in flight landed with the given number of
// rows on screen.
func clusterRunWait(t *testing.T, a *App, tt *ui.Tester, rows int) {
	t.Helper()
	st := a.ensureCluster()
	waitTrue(t, "the cluster run report", func() bool {
		tt.Frame()
		return !st.runRunning && st.runHas && len(st.runReport.Results) == rows
	})
	tt.Frame()
}

// TestClusterRunPanelIsDisabledUntilThereIsATask: the 运行 panel sits under the
// monitor matrix. A config without clusters draws none at all; with a cluster
// and no task the 运行 button is there but disabled and a click starts nothing;
// typing a command is what makes it runnable.
func TestClusterRunPanelIsDisabledUntilThereIsATask(t *testing.T) {
	// No cluster at all: no 运行 panel.
	empty := clusterTestApp(t, clusterTestHosts("web-1"), nil, nil)
	tt0 := ui.NewTester(empty.serversView, 1000, 700)
	tt0.Frame()
	if _, ok := tt0.Find("运行"); ok {
		t.Fatalf("a page without clusters drew a 运行 button: %v", tt0.Texts())
	}

	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "up", "", ""),
			clusterRunRow("web-2", daemon.BatchOK, 0, "up", "", ""),
		)
	}}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 900)
	clusterWaitRead(t, a, tt, "prod", 2)

	for _, want := range []string{"运行 · prod", "命令行", "脚本库脚本", "失败策略", "继续", "立刻停", "并发上限"} {
		if !tt.HasText(want) {
			t.Fatalf("the run panel is missing %q: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("运行"); !ok {
		t.Fatalf("no 运行 button: %v", tt.Texts())
	}
	// The task is empty: the button is disabled and a click starts nothing.
	if err := tt.Click("运行"); err == nil {
		tt.Frame()
	}
	if fake.count() != 0 {
		t.Fatalf("an empty task started a run: %+v", fake.callAt(0))
	}
	// Typing a command makes it runnable.
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if got := a.ensureCluster().runCmd; got != "uptime" {
		t.Fatalf("the command box holds %q, want uptime", got)
	}
}

// TestClusterRunCommandAndResultMatrix: the whole path of a command run — the
// click, the seam's arguments (targets, task, options), and the result matrix
// that lands: summary, badges, exit code, output digest, colours.
func TestClusterRunCommandAndResultMatrix(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2", "db-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "up 3 days\nload 0.1", "", ""),
			clusterRunRow("web-2", daemon.BatchOK, 0, "up 5 days", "", ""),
			clusterRunRow("db-2", daemon.BatchFailed, 7, "", "permission denied", ""),
		)
	}}
	a.clusterRun = fake.fn()
	var theme *ui.Theme
	tt := ui.NewTester(func(c *ui.Context) {
		theme = a.applyTheme(c)
		a.serversView(c)
	}, 1100, 900)
	tt.Frame()
	clusterExpand(t, tt, "prod")
	clusterWaitRead(t, a, tt, "prod", 3)

	// 继续 is the default; 立刻停 switches the failure policy.
	st := a.ensureCluster()
	if st.runFailFast {
		t.Fatal("the failure policy is not 继续 by default")
	}
	if err := tt.Click("立刻停"); err != nil {
		t.Fatalf("click 立刻停: %v", err)
	}
	tt.Frame()
	if !st.runFailFast {
		t.Fatal("clicking 立刻停 did not switch the failure policy")
	}
	if err := tt.Click("继续"); err != nil {
		t.Fatalf("click 继续: %v", err)
	}
	tt.Frame()
	if st.runFailFast {
		t.Fatal("clicking 继续 did not switch the failure policy back")
	}

	// Concurrency defaults to 5 and the + button steps it.
	if st.runConc != clusterRunDefaultConcurrency {
		t.Fatalf("the default concurrency = %d, want %d", st.runConc, clusterRunDefaultConcurrency)
	}
	if err := tt.Click("Increase"); err != nil {
		t.Fatalf("click the concurrency +: %v", err)
	}
	tt.Frame()
	if st.runConc != clusterRunDefaultConcurrency+1 {
		t.Fatalf("the concurrency after + = %d, want %d", st.runConc, clusterRunDefaultConcurrency+1)
	}

	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	clusterRunWait(t, a, tt, 3)

	if got := fake.count(); got != 1 {
		t.Fatalf("the run seam was called %d times, want 1", got)
	}
	call := fake.callAt(0)
	if got := strings.Join(call.Targets, ","); got != "web-1,web-2,db-2" {
		t.Fatalf("the run targeted %q, want the cluster's members in order", got)
	}
	if call.Task.Kind != cluster.KindCommand || call.Task.Command != "uptime" {
		t.Fatalf("the run's task = %+v", call.Task)
	}
	if call.Opts.Concurrency != clusterRunDefaultConcurrency+1 || call.Opts.FailFast {
		t.Fatalf("the run's options = %+v", call.Opts)
	}
	if call.Opts.Timeout != clusterRunTimeout || call.Opts.Source != proto.SourceGUI {
		t.Fatalf("the run's options = %+v", call.Opts)
	}
	if !strings.HasPrefix(call.Opts.SessionID, "cluster-prod-") {
		t.Fatalf("the run's session id = %q, want cluster-prod-<time>", call.Opts.SessionID)
	}

	// The result matrix: the summary line and one row per host.
	for _, want := range []string{"3 台：2 成功，1 失败", "up 3 days", "up 5 days", "permission denied"} {
		if !tt.HasText(want) {
			t.Fatalf("the result matrix is missing %q: %v", want, tt.Texts())
		}
	}
	for _, want := range []string{"主机", "状态", "退出码", "摘要"} {
		if !tt.HasText(want) {
			t.Fatalf("the result matrix is missing the column %q: %v", want, tt.Texts())
		}
	}
	// The status badges: 2 成功, 1 失败.
	if got := countExactLabel(tt, batchStatusLabel(daemon.BatchOK)); got != 2 {
		t.Fatalf("%d ok badges, want 2: %v", got, tt.Texts())
	}
	if got := countExactLabel(tt, batchStatusLabel(daemon.BatchFailed)); got != 1 {
		t.Fatalf("%d failed badges, want 1: %v", got, tt.Texts())
	}
	// The exit-code column: the failed row's 7 and the two 0s.
	if got := countExactLabel(tt, "7"); got != 1 {
		t.Fatalf("%q appears %d times, want 1 (the failed exit code): %v", "7", got, tt.Texts())
	}
	if got := countExactLabel(tt, "0"); got != 2 {
		t.Fatalf("%q appears %d times, want 2 (the ok exit codes): %v", "0", got, tt.Texts())
	}

	// The colours: ok green, failed red, skipped/cancelled muted.
	if clusterRunStatusColor(theme, daemon.BatchOK) != theme.Success {
		t.Fatal("ok does not use the success colour")
	}
	if clusterRunStatusColor(theme, daemon.BatchFailed) != theme.Danger {
		t.Fatal("failed does not use the danger colour")
	}
	for _, status := range []string{daemon.BatchSkipped, daemon.BatchCancelled} {
		if clusterRunStatusColor(theme, status) != theme.TextMuted {
			t.Fatalf("%s does not use the muted colour", status)
		}
	}
}

// TestClusterRunRunbookDryRunByDefault: picking 脚本库脚本 shows the library
// picker and the dry-run box, checked, so a runbook only runs its read-only
// guards until the operator unchecks it; the seam sees the runbook task.
func TestClusterRunRunbookDryRunByDefault(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "结果：ok", "", ""),
			clusterRunRow("web-2", daemon.BatchOK, 0, "结果：ok", "", ""),
		)
	}}
	a.clusterRun = fake.fn()
	st := a.ensureCluster()
	st.runbooks = []runbook.Entry{
		{ID: "demo-rb", Title: "Demo runbook"},
		{ID: "other-rb", Title: "Other runbook"},
	}
	tt := clusterTester(t, a, "prod", 1100, 960)
	clusterWaitRead(t, a, tt, "prod", 2)

	// In command mode there is no runbook picker and no dry-run box.
	if _, ok := tt.Find(tr("dry-run（只跑只读守卫）")); ok {
		t.Fatalf("the dry-run box is drawn for a command task: %v", tt.Texts())
	}
	if err := tt.Click("脚本库脚本"); err != nil {
		t.Fatalf("click 脚本库脚本: %v", err)
	}
	tt.Frame()
	if st.runKind != cluster.KindRunbook {
		t.Fatalf("runKind = %q after clicking 脚本库脚本", st.runKind)
	}
	// The picker shows title and id, and the dry-run box is there, checked.
	for _, want := range []string{"Demo runbook", "demo-rb", "Other runbook", "other-rb", tr("dry-run（只跑只读守卫）")} {
		if !tt.HasText(want) {
			t.Fatalf("the runbook picker is missing %q: %v", want, tt.Texts())
		}
	}
	if !st.runDry {
		t.Fatal("dry-run is not checked by default")
	}
	// No runbook picked yet: 运行 stays disabled.
	if err := tt.Click("运行"); err == nil {
		tt.Frame()
	}
	if fake.count() != 0 {
		t.Fatalf("a runbook run started with no runbook picked: %+v", fake.callAt(0))
	}

	if err := tt.Click("Demo runbook"); err != nil {
		t.Fatalf("click Demo runbook: %v", err)
	}
	tt.Frame()
	if st.runBook != "demo-rb" {
		t.Fatalf("the picked runbook = %q, want demo-rb", st.runBook)
	}
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	clusterRunWait(t, a, tt, 2)
	call := fake.callAt(0)
	if call.Task.Kind != cluster.KindRunbook || call.Task.Runbook != "demo-rb" || !call.Task.DryRun {
		t.Fatalf("the dry run's task = %+v, want a dry-run of demo-rb", call.Task)
	}

	// Unchecking dry-run turns it into a real run.
	if err := tt.Click(tr("dry-run（只跑只读守卫）")); err != nil {
		t.Fatalf("click the dry-run box: %v", err)
	}
	tt.Frame()
	if st.runDry {
		t.Fatal("clicking the dry-run box did not uncheck it")
	}
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行 after unchecking dry-run: %v", err)
	}
	waitTrue(t, "the second runbook run", func() bool {
		tt.Frame()
		return !st.runRunning && fake.count() == 2
	})
	if got := fake.callAt(1).Task; got.Kind != cluster.KindRunbook || got.Runbook != "demo-rb" || got.DryRun {
		t.Fatalf("the real run's task = %+v, want demo-rb without dry-run", got)
	}
}

// TestClusterRunResultRowExpandsOneAtATime: a click on a result row opens its
// stdout / stderr / error under that row (between it and the next), one row at
// a time, and a second click closes it.
func TestClusterRunResultRowExpandsOneAtATime(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2", "db-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "hello from web-1\nsecond line of web-1", "", ""),
			clusterRunRow("web-2", daemon.BatchOK, 0, "hello from web-2", "", ""),
			clusterRunRow("db-2", daemon.BatchFailed, 1, "", "boom: no space\nextra detail line", ""),
		)
	}}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 1000)
	clusterWaitRead(t, a, tt, "prod", 3)
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("df -h")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	clusterRunWait(t, a, tt, 3)

	// Open web-1's row by its unique summary line (the host name is in the
	// monitor matrix too and would hit that row first).
	if err := tt.Click("hello from web-1"); err != nil {
		t.Fatalf("click the web-1 result row: %v", err)
	}
	tt.Frame()
	if !tt.HasText("运行输出 · web-1") {
		t.Fatalf("the web-1 row did not open: %v", tt.Texts())
	}
	for _, want := range []string{"second line of web-1", "退出码: 0", "stdout:", "stderr:"} {
		if !tt.HasText(want) {
			t.Fatalf("the open row is missing %q: %v", want, tt.Texts())
		}
	}
	if !tt.HasText(tr("（无输出）")) {
		t.Fatalf("the empty stderr is not marked: %v", tt.Texts())
	}

	// Opening another row closes the first: one detail at a time.
	if err := tt.Click("hello from web-2"); err != nil {
		t.Fatalf("click the web-2 result row: %v", err)
	}
	tt.Frame()
	if tt.HasText("运行输出 · web-1") {
		t.Fatalf("the web-1 row stayed open: %v", tt.Texts())
	}
	if !tt.HasText("运行输出 · web-2") {
		t.Fatalf("the web-2 row did not open: %v", tt.Texts())
	}

	// The failed row shows its stderr and its exit code.
	if err := tt.Click("boom: no space"); err != nil {
		t.Fatalf("click the db-2 result row: %v", err)
	}
	tt.Frame()
	if !tt.HasText("运行输出 · db-2") || !tt.HasText("extra detail line") || !tt.HasText("退出码: 1") {
		t.Fatalf("the failed row's detail is incomplete: %v", tt.Texts())
	}
	if tt.HasText("运行输出 · web-2") {
		t.Fatalf("the web-2 row stayed open: %v", tt.Texts())
	}

	// A second click closes it.
	if err := tt.Click("boom: no space"); err != nil {
		t.Fatalf("click the db-2 result row again: %v", err)
	}
	tt.Frame()
	if tt.HasText("运行输出 · db-2") {
		t.Fatalf("the detail stayed open after a second click: %v", tt.Texts())
	}
	if got := a.ensureCluster().runExpanded; got != "" {
		t.Fatalf("runExpanded = %q after closing", got)
	}
}

// TestClusterRunRetrySendsOnlyFailedHostsAndMerges: 重试失败的 re-runs only the
// hosts whose row really failed (report.FailedHosts), with the task and options
// of the run on screen, and merges the new rows over the old ones in place: the
// matrix keeps one row per host in the original order, with the new statuses.
func TestClusterRunRetrySendsOnlyFailedHostsAndMerges(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2", "db-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{}
	fake.reply = func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		if len(c.Targets) == 3 {
			return clusterRunReport(c.Targets,
				clusterRunRow("web-1", daemon.BatchOK, 0, "first run web-1", "", ""),
				clusterRunRow("web-2", daemon.BatchFailed, 1, "", "first run failed", ""),
				clusterRunRow("db-2", daemon.BatchOK, 0, "first run db-2", "", ""),
			)
		}
		return clusterRunReport(c.Targets, clusterRunRow("web-2", daemon.BatchOK, 0, "retry ok", "", ""))
	}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 1000)
	clusterWaitRead(t, a, tt, "prod", 3)
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	clusterRunWait(t, a, tt, 3)
	if !tt.HasText("3 台：2 成功，1 失败") {
		t.Fatalf("the first run's summary is wrong: %v", tt.Texts())
	}

	if err := tt.Click("重试失败的"); err != nil {
		t.Fatalf("click 重试失败的: %v", err)
	}
	waitTrue(t, "the retry", func() bool {
		tt.Frame()
		st := a.ensureCluster()
		return !st.runRunning && fake.count() == 2 && len(st.runReport.Results) == 3
	})
	tt.Frame()

	if got := fake.count(); got != 2 {
		t.Fatalf("the run seam was called %d times, want 2", got)
	}
	call := fake.callAt(1)
	if got := strings.Join(call.Targets, ","); got != "web-2" {
		t.Fatalf("the retry targeted %q, want only the failed host web-2", got)
	}
	if call.Task.Kind != cluster.KindCommand || call.Task.Command != "uptime" {
		t.Fatalf("the retry's task = %+v, want the command of the run on screen", call.Task)
	}
	// Merged in place: same three hosts, same order, web-2's row now ok.
	st := a.ensureCluster()
	rows := st.runReport.Results
	if len(rows) != 3 || rows[0].Host != "web-1" || rows[1].Host != "web-2" || rows[2].Host != "db-2" {
		t.Fatalf("the merged matrix = %+v", rows)
	}
	if rows[1].Status != daemon.BatchOK || rows[1].Summary() != "retry ok" {
		t.Fatalf("web-2's row after the retry = %+v", rows[1])
	}
	if rows[0].Summary() != "first run web-1" || rows[2].Summary() != "first run db-2" {
		t.Fatalf("the hosts the retry did not run lost their rows: %+v", rows)
	}
	if !st.runReport.OK {
		t.Fatal("the merged report is not ok after every host succeeded")
	}
	if !tt.HasText("3 台：3 成功，0 失败") || !tt.HasText("retry ok") {
		t.Fatalf("the merged matrix is not on screen: %v", tt.Texts())
	}
	// Nothing left to retry: the button is disabled and a click does nothing.
	if err := tt.Click("重试失败的"); err == nil {
		tt.Frame()
	}
	time.Sleep(20 * time.Millisecond)
	if got := fake.count(); got != 2 {
		t.Fatalf("a retry ran with no failed host left (%d calls)", got)
	}
}

// TestClusterRunCancelCancelsTheContext: while a run is in flight the panel
// shows 运行中 n/m… and 取消; 取消 cancels the context the seam got, and the
// rows that did not finish land as cancelled, not failed.
func TestClusterRunCancelCancelsTheContext(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, ctx context.Context) daemon.BatchReport {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case cancelled <- struct{}{}:
		default:
		}
		rows := make([]daemon.BatchResult, 0, len(c.Targets))
		for _, h := range c.Targets {
			rows = append(rows, clusterRunRow(h, daemon.BatchCancelled, 0, "", "", ""))
		}
		return clusterRunReport(c.Targets, rows...)
	}}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 900)
	clusterWaitRead(t, a, tt, "prod", 2)
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the run did not start")
	}
	tt.Frame()
	if !tt.HasText("运行中 0/2…") {
		t.Fatalf("the running state does not show the progress: %v", tt.Texts())
	}
	if _, ok := tt.Find("取消"); !ok {
		t.Fatalf("no 取消 button while running: %v", tt.Texts())
	}
	// 运行 is disabled while a run is in flight.
	if err := tt.Click("运行"); err == nil {
		tt.Frame()
	}
	if got := fake.count(); got != 1 {
		t.Fatalf("a second run started while one was in flight (%d calls)", got)
	}

	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("取消 did not cancel the run's context")
	}
	clusterRunWait(t, a, tt, 2)
	if !tt.HasText(batchStatusLabel(daemon.BatchCancelled)) {
		t.Fatalf("the cancelled rows are not labelled: %v", tt.Texts())
	}
	if !tt.HasText("2 台：0 成功，0 失败，2 跳过") {
		t.Fatalf("the cancelled run's summary is wrong: %v", tt.Texts())
	}
	if _, ok := tt.Find("取消"); ok {
		t.Fatalf("the 取消 button is still there after the run ended: %v", tt.Texts())
	}
}

// TestClusterRunWindowCloseCancelsTheRun: closing the window cancels the run in
// flight and drops its late answer.
func TestClusterRunWindowCloseCancelsTheRun(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, ctx context.Context) daemon.BatchReport {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case cancelled <- struct{}{}:
		default:
		}
		return clusterRunReport(c.Targets, clusterRunRow("web-1", daemon.BatchCancelled, 0, "", "", ""))
	}}
	a.clusterRun = fake.fn()
	a.openServers()
	tt := clusterTester(t, a, "prod", 1000, 800)
	clusterWaitRead(t, a, tt, "prod", 1)
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the run did not start")
	}
	a.closeServers()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("closing the page did not cancel the run in flight")
	}
	time.Sleep(20 * time.Millisecond)
	st := a.ensureCluster()
	if st.runRunning || st.runHas || len(st.runReport.Results) != 0 {
		t.Fatalf("the cancelled run landed after the window closed: running=%v has=%v results=%+v",
			st.runRunning, st.runHas, st.runReport.Results)
	}
}

// TestClusterRunExportJSONAndCSV: JSON is the BatchReport itself (it unmarshals
// back), CSV is a header and one line per host, and the headless path says
// there is nothing to export before a run landed.
func TestClusterRunExportJSONAndCSV(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2", "db-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "hi\nfrom web-1", "", ""),
			clusterRunRow("web-2", daemon.BatchFailed, 1, "", "boom", ""),
			clusterRunRow("db-2", daemon.BatchOK, 0, "ok", "", ""),
		)
	}}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 1000)
	clusterWaitRead(t, a, tt, "prod", 3)

	// Nothing to export before a run landed: the buttons are there and clicking
	// one says so.
	for _, want := range []string{"导出结果 JSON", "导出结果 CSV"} {
		if !tt.HasText(want) {
			t.Fatalf("the run panel is missing the %q button: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("导出结果 JSON"); err != nil {
		t.Fatalf("click 导出结果 JSON before a run: %v", err)
	}
	tt.Frame()
	if !tt.HasText(tr("还没有可导出的运行结果")) {
		t.Fatalf("exporting before a run did not say there is nothing to export: %v", tt.Texts())
	}
	if got := a.ensureCluster().runMsg; got != tr("还没有可导出的运行结果") {
		t.Fatalf("exporting before a run said %q", got)
	}
	// A direct call on a fresh state says the same.
	a.clusterSt = nil
	fresh := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	fresh.exportClusterRun(healthExportJSON)
	if got := fresh.ensureCluster().runMsg; got != tr("还没有可导出的运行结果") {
		t.Fatalf("exporting before a run on a fresh window said %q", got)
	}
	a = clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	a.clusterRun = fake.fn()
	tt = clusterTester(t, a, "prod", 1100, 1000)
	clusterWaitRead(t, a, tt, "prod", 3)
	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	clusterRunWait(t, a, tt, 3)

	for _, want := range []string{"导出结果 JSON", "导出结果 CSV", "重试失败的"} {
		if !tt.HasText(want) {
			t.Fatalf("the result matrix is missing the %q button: %v", want, tt.Texts())
		}
	}
	st := a.ensureCluster()

	js, err := clusterRunExportBytes(st.runReport, healthExportJSON)
	if err != nil {
		t.Fatalf("export JSON: %v", err)
	}
	var back daemon.BatchReport
	if err := json.Unmarshal(js, &back); err != nil {
		t.Fatalf("the JSON export does not unmarshal into a BatchReport: %v\n%s", err, js)
	}
	if len(back.Results) != 3 || back.Results[0].Host != "web-1" || back.Results[1].Status != daemon.BatchFailed {
		t.Fatalf("the JSON export came back as %+v", back)
	}
	if back.Results[1].ExitCode == nil || *back.Results[1].ExitCode != 1 {
		t.Fatalf("the failed row's exit code did not survive the JSON: %+v", back.Results[1])
	}
	if back.Results[0].Stdout != "hi\nfrom web-1" || back.Results[1].Stderr != "boom" {
		t.Fatalf("the JSON export lost the output: %+v", back.Results)
	}

	cs, err := clusterRunExportBytes(st.runReport, healthExportCSV)
	if err != nil {
		t.Fatalf("export CSV: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(string(cs))).ReadAll()
	if err != nil {
		t.Fatalf("the CSV export does not parse: %v\n%s", err, cs)
	}
	if len(records) != 4 {
		t.Fatalf("CSV lines = %d, want a header and three hosts:\n%s", len(records), cs)
	}
	if got := strings.Join(records[0], ","); got != "host,status,exit_code,error_code,error,duration_ms,stdout,stderr" {
		t.Fatalf("CSV header = %q", got)
	}
	if records[1][0] != "web-1" || records[1][1] != "ok" || records[1][2] != "0" || records[1][6] != "hi\nfrom web-1" {
		t.Fatalf("the first CSV line = %v", records[1])
	}
	if records[2][0] != "web-2" || records[2][1] != "failed" || records[2][2] != "1" || records[2][7] != "boom" {
		t.Fatalf("the failed CSV line = %v", records[2])
	}
	if _, err := clusterRunExportBytes(st.runReport, "xml"); err == nil {
		t.Fatal("an unknown export format was accepted")
	}

	// The headless export writes nothing and leaves no message.
	st.runMsg = ""
	a.exportClusterRun(healthExportJSON)
	if st.runMsg != "" {
		t.Fatalf("the headless export left a message %q", st.runMsg)
	}
}

// TestClusterRunInEnglishHasNoChinese: the whole run panel — controls, the
// result matrix with an open row, and the runbook picker — renders without a
// Chinese character when the language is English. The runbook titles are the
// fixture's (English here, as the alert messages are in the monitor test).
func TestClusterRunInEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "all good", "", ""),
			clusterRunRow("web-2", daemon.BatchFailed, 1, "", "disk full", "exit status 1"),
		)
	}}
	a.clusterRun = fake.fn()
	st := a.ensureCluster()
	st.runbooks = []runbook.Entry{{ID: "demo-rb", Title: "Demo runbook"}}
	// readyApp pins the language to zh, so the switch comes after the app.
	setLanguage("en")
	tt := clusterTester(t, a, "prod", 1200, 1000)
	clusterWaitRead(t, a, tt, "prod", 2)

	if err := tt.Click(tr("要运行的命令")); err != nil {
		t.Fatalf("click the command box: %v", err)
	}
	tt.Type("uptime")
	tt.Frame()
	if err := tt.Click(tr("运行")); err != nil {
		t.Fatalf("click Run: %v", err)
	}
	clusterRunWait(t, a, tt, 2)
	// Open the failed row's detail so its labels render too.
	if err := tt.Click("disk full"); err != nil {
		t.Fatalf("click the failed result row: %v", err)
	}
	tt.Frame()
	// And the runbook picker with its dry-run box.
	if err := tt.Click(tr("脚本库脚本")); err != nil {
		t.Fatalf("click the runbook tab: %v", err)
	}
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the cluster run panel leaked Chinese: %q", text)
		}
	}
}
