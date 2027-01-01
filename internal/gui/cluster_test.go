package gui

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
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

// TestClusterWindowEmptyState: a config without clusters says so and points at
// the config; no matrix header is drawn.
func TestClusterWindowEmptyState(t *testing.T) {
	a := clusterTestApp(t, clusterTestHosts("web-1"), nil, nil)
	tt := ui.NewTester(a.clusterWindowView, 900, 600)
	tt.Frame()
	for _, want := range []string{"集群", "还没有集群", "在配置里定义 clusters 后这里会列出"} {
		if !tt.HasText(want) {
			t.Fatalf("the empty window is missing %q: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("主机"); ok {
		t.Fatalf("an empty window drew the matrix header: %v", tt.Texts())
	}
}

// TestClusterWindowListsClustersAndPicksTheFirst: the list is the config's
// clusters in name order with member counts and roles; the first is picked
// until another one is clicked.
func TestClusterWindowListsClustersAndPicksTheFirst(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod":  {Members: []string{"web-1", "web-2"}, Roles: map[string]string{"web-1": "primary", "web-2": "replica"}},
		"stage": {Tags: []string{"staging"}},
	}
	hosts := clusterTestHosts("web-1", "web-2", "db-1")
	hosts["db-1"].Tags = []string{"staging"}
	a := clusterTestApp(t, hosts, clusters, clusterTestFetch(t))
	tt := ui.NewTester(a.clusterWindowView, 1000, 700)
	tt.Frame()
	clusterWaitRead(t, a, tt, "prod", 2)

	for _, want := range []string{"prod", "stage", "2 个成员", "1 个成员",
		"角色：web-1=primary、web-2=replica", "监控矩阵 · prod"} {
		if !tt.HasText(want) {
			t.Fatalf("the window is missing %q: %v", want, tt.Texts())
		}
	}
	// prod is listed before stage (name order) and is picked by default.
	prod, ok := tt.Find("prod")
	if !ok {
		t.Fatalf("no prod in the list: %v", tt.Texts())
	}
	stage, ok := tt.Find("stage")
	if !ok {
		t.Fatalf("no stage in the list: %v", tt.Texts())
	}
	if prod.Y >= stage.Y {
		t.Fatalf("the clusters are not in name order: prod y=%.0f stage y=%.0f", prod.Y, stage.Y)
	}
	if a.ensureCluster().sel != "prod" {
		t.Fatalf("sel = %q, want prod", a.ensureCluster().sel)
	}

	// Picking stage switches the matrix to its members (the selector's match).
	if err := tt.Click("stage"); err != nil {
		t.Fatalf("click stage: %v", err)
	}
	tt.Frame()
	clusterWaitRead(t, a, tt, "stage", 1)
	if !tt.HasText("监控矩阵 · stage") {
		t.Fatalf("the matrix did not follow the pick: %v", tt.Texts())
	}
	if _, ok := tt.Find("db-1"); !ok {
		t.Fatalf("stage's member db-1 is not in the matrix: %v", tt.Texts())
	}
	if _, ok := tt.Find("web-1"); ok {
		t.Fatalf("the previous cluster's member stayed in the matrix: %v", tt.Texts())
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
		a.clusterWindowView(c)
	}, 1100, 700)
	tt.Frame()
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
	tt := ui.NewTester(a.clusterWindowView, 1100, 700)
	tt.Frame()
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
	tt := ui.NewTester(a.clusterWindowView, 1100, 700)
	tt.Frame()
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
	// The names sort alpha, beta: alpha is picked first, so its read (the slow
	// one) is the one in flight when beta is clicked.
	clusters := map[string]config.Cluster{
		"alpha": {Members: []string{"slow-1"}},
		"beta":  {Members: []string{"quick-1"}},
	}
	a := clusterTestApp(t, clusterTestHosts("slow-1", "quick-1"), clusters, fetch)
	tt := ui.NewTester(a.clusterWindowView, 1000, 700)
	tt.Frame()

	// alpha is picked first and its read blocks until the context ends.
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
		t.Fatalf("the old cluster's member is still in the matrix: %v", tt.Texts())
	}
}

// TestClusterWindowExportJSONAndCSV: the pure export part writes the matrix in
// both formats, and the dialog-less path says there is nothing to export yet.
func TestClusterWindowExportJSONAndCSV(t *testing.T) {
	clusters := map[string]config.Cluster{
		"prod": {Members: []string{"web-1", "web-2", "db-2"}},
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2", "db-2"), clusters, clusterTestFetch(t))
	tt := ui.NewTester(a.clusterWindowView, 1000, 700)
	tt.Frame()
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
	tt := ui.NewTester(a.clusterWindowView, 1100, 700)
	tt.Frame()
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
	// The empty state too.
	empty := clusterTestApp(t, nil, nil, nil)
	setLanguage("en")
	tt2 := ui.NewTester(empty.clusterWindowView, 900, 600)
	tt2.Frame()
	for _, text := range tt2.Texts() {
		if containsHan(text) {
			t.Fatalf("the empty cluster window leaked Chinese: %q", text)
		}
	}
}

// TestClusterStripButtonOpensTheWindow: the entry sits on the menu row beside
// the other window-wide tools, and a click opens the cluster window without
// creating one headless.
func TestClusterStripButtonOpensTheWindow(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	r, ok := tt.Find(tr("集群"))
	if !ok {
		t.Fatalf("no 集群 button on the strip: %v", tt.Texts())
	}
	if r.Y+r.H > titleBarH {
		t.Fatalf("the 集群 button is at y=%.0f..%.0f, not on the menu row (%.0f)", r.Y, r.Y+r.H, titleBarH)
	}
	if err := tt.Click(tr("集群")); err != nil {
		t.Fatalf("click 集群: %v", err)
	}
	tt.Frame()
	if a.clusterSt == nil || !a.clusterSt.open {
		t.Fatal("clicking the strip 集群 button did not open the window")
	}
	if a.clusterWin != nil {
		t.Fatal("headless must not create a cluster window")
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
	tt := ui.NewTester(a.clusterWindowView, 1000, 700)
	tt.Frame()
	if !a.ensureCluster().loading {
		t.Fatal("the read did not start")
	}
	a.closeClusterWindow()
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
