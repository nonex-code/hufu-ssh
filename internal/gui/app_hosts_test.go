package gui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func hostAssetsApp() *App {
	return readyApp(
		proto.HostInfo{Alias: "web1", User: "u", Addr: "10.0.0.1:22", Auth: "key",
			Group: "prod", Tags: []string{"env=prod", "role=web"}, Notes: "front door"},
		proto.HostInfo{Alias: "web2", User: "u", Addr: "10.0.0.2:22", Auth: "key",
			Group: "prod", Tags: []string{"env=prod", "role=web"}},
		proto.HostInfo{Alias: "db1", User: "u", Addr: "10.0.0.3:22", Auth: "key",
			Group: "test", Tags: []string{"env=test", "role=db"}, Notes: "primary database"},
		proto.HostInfo{Alias: "box", User: "u", Addr: "10.0.0.4:22", Auth: "key"},
	)
}

func aliasesOf(hosts []proto.HostInfo) string {
	out := make([]string, len(hosts))
	for i, h := range hosts {
		out[i] = h.Alias
	}
	return strings.Join(out, ",")
}

func TestFilterHostsByTagGroupAndKeyword(t *testing.T) {
	a := hostAssetsApp()
	hosts := a.snapshot().hosts
	if got := aliasesOf(a.filterHosts(hosts, "")); got != "web1,web2,db1,box" {
		t.Fatalf("all = %q", got)
	}

	a.hostsUI.tagFilter = "env=prod"
	if got := aliasesOf(a.filterHosts(hosts, "")); got != "web1,web2" {
		t.Fatalf("tag filter = %q", got)
	}

	a.hostsUI.tagFilter = ""
	a.hostsUI.groupFilter = "test"
	if got := aliasesOf(a.filterHosts(hosts, "")); got != "db1" {
		t.Fatalf("group filter = %q", got)
	}

	a.hostsUI.groupFilter = ""
	if got := aliasesOf(a.filterHosts(hosts, "front")); got != "web1" {
		t.Fatalf("notes keyword = %q", got)
	}
	if got := aliasesOf(a.filterHosts(hosts, "role=db")); got != "db1" {
		t.Fatalf("tag keyword = %q", got)
	}

	// Tag and group are ANDed, like the connection filter.
	a.hostsUI.tagFilter = "env=prod"
	a.hostsUI.groupFilter = "test"
	if got := aliasesOf(a.filterHosts(hosts, "")); got != "" {
		t.Fatalf("combined filter = %q", got)
	}
}

func TestSelectionAcrossGroupsDedupesAndClears(t *testing.T) {
	a := hostAssetsApp()
	if got := a.selectedAliases(); got != nil {
		t.Fatalf("fresh selection = %v", got)
	}

	a.toggleHostSelected("web1") // prod
	a.toggleHostSelected("db1")  // test
	if got := strings.Join(a.selectedAliases(), ","); got != "web1,db1" {
		t.Fatalf("cross-group selection = %q", got)
	}

	a.hostsUI.groupFilter = "prod"
	if n := a.selectGrouped(a.snapshot().hosts); n != 1 {
		t.Fatalf("group select added %d, want web2 only", n)
	}
	a.hostsUI.groupFilter = ""
	a.hostsUI.tagFilter = "env=prod"
	if n := a.selectTagged(a.snapshot().hosts); n != 0 {
		t.Fatalf("selecting the same tag twice added %d duplicates", n)
	}
	if got := strings.Join(a.selectedAliases(), ","); got != "web1,web2,db1" {
		t.Fatalf("after select all = %q", got)
	}

	a.toggleHostSelected("web1")
	if got := a.selectedCount(); got != 2 {
		t.Fatalf("count after deselect = %d", got)
	}
	a.clearSelection()
	if got := a.selectedAliases(); len(got) != 0 {
		t.Fatalf("after clear = %v", got)
	}
}

func TestGroupSelectAllAndDeselect(t *testing.T) {
	a := hostAssetsApp()
	prod := []proto.HostInfo{a.hosts[0], a.hosts[1]}
	a.setGroupSelected(prod, true)
	if !a.groupAllSelected(prod) || a.selectedCount() != 2 {
		t.Fatalf("group select = %v", a.selectedAliases())
	}
	a.setGroupSelected(prod, false)
	if a.groupAllSelected(prod) || a.selectedCount() != 0 {
		t.Fatalf("group deselect = %v", a.selectedAliases())
	}
}

func TestRunBatchExecSyncMatrix(t *testing.T) {
	a := hostAssetsApp()
	a.hostsUI.execFn = func(_ context.Context, host, command string) proto.Response {
		if command != "uptime" {
			t.Errorf("command = %q", command)
		}
		if host == "db1" {
			code := 4
			return proto.Response{OK: false, Host: host, ExitCode: &code, Stderr: "boom\n"}
		}
		return proto.Response{OK: true, Host: host, Stdout: host + " ok\n"}
	}
	for _, alias := range []string{"web1", "db1", "web2"} {
		a.toggleHostSelected(alias)
	}
	report, err := a.runBatchExecSync(context.Background(), a.selectedAliases(), "uptime",
		daemon.BatchOptions{Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if report.Op != proto.OpExec || report.Command != "uptime" {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Results) != 3 {
		t.Fatalf("results = %+v", report.Results)
	}
	for _, row := range report.Results {
		if row.Host == "db1" {
			if row.Status != daemon.BatchFailed || row.ExitCode == nil || *row.ExitCode != 4 {
				t.Fatalf("db1 row = %+v", row)
			}
		} else if row.Status != daemon.BatchOK || row.Summary() == "" {
			t.Fatalf("%s row = %+v", row.Host, row)
		}
	}
	if report.OK {
		t.Fatal("a partially failed batch must not be OK")
	}
}

func TestRunBatchTransferSync(t *testing.T) {
	a := hostAssetsApp()
	a.hostsUI.uploadFn = func(_ context.Context, host, local, remote string, filter daemon.FileFilter) (int64, error) {
		if local != "/tmp/app.tar.gz" || remote != "/srv/app" {
			t.Errorf("paths = %q %q", local, remote)
		}
		if !filter.Empty() {
			t.Errorf("filter = %+v, want none", filter)
		}
		if host == "db1" {
			return 0, errors.New("permission denied")
		}
		return 42, nil
	}
	a.toggleHostSelected("web1")
	a.toggleHostSelected("db1")
	report, err := a.runBatchTransferSync(context.Background(), a.selectedAliases(),
		"/tmp/app.tar.gz", "/srv/app", daemon.FileFilter{}, daemon.BatchOptions{Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if report.Op != proto.OpUpload || len(report.Results) != 2 {
		t.Fatalf("report = %+v", report)
	}
	rows := map[string]daemon.BatchResult{}
	for _, row := range report.Results {
		rows[row.Host] = row
	}
	if rows["web1"].Status != daemon.BatchOK || rows["web1"].Bytes != 42 {
		t.Fatalf("web1 = %+v", rows["web1"])
	}
	if rows["db1"].Status != daemon.BatchFailed || !strings.Contains(rows["db1"].Error, "denied") {
		t.Fatalf("db1 = %+v", rows["db1"])
	}
}

func TestStartBatchWithoutSelectionShowsHint(t *testing.T) {
	a := hostAssetsApp()
	a.hostsUI.batch = batchState{mode: "exec", command: "uptime", concurrency: 5}
	a.startBatch()
	if !strings.Contains(a.hostsUI.batch.err, "还没有选择主机") {
		t.Fatalf("err = %q", a.hostsUI.batch.err)
	}
	if a.hostsUI.batch.running {
		t.Fatal("an empty selection must not start a batch")
	}
}

func TestStartBatchRejectsEmptyCommand(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	a.hostsUI.batch = batchState{mode: "exec", command: "  ", concurrency: 5}
	a.startBatch()
	if !strings.Contains(a.hostsUI.batch.err, "命令不能为空") {
		t.Fatalf("err = %q", a.hostsUI.batch.err)
	}
}

func TestBatchViewShowsTargetsAndMatrix(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	a.toggleHostSelected("db1")
	code := 0
	a.hostsUI.batch = batchState{
		mode: "exec", command: "uptime", concurrency: 5,
		report: daemon.BatchReport{
			Op: proto.OpExec, Targets: []string{"web1", "db1"}, OK: false,
			Results: []daemon.BatchResult{
				{Host: "web1", Status: daemon.BatchOK, ExitCode: &code, DurationMs: 12, Stdout: "up 3 days\n"},
				{Host: "db1", Status: daemon.BatchFailed, DurationMs: 40, Error: "boom"},
			},
		},
	}
	tt := ui.NewTester(a.batchView, 760, 640)
	for _, want := range []string{
		"批量执行", "目标主机 · 2", "执行前确认目标清单", "web1", "db1",
		"并发上限", "失败即停（fail-fast）", "结果矩阵", "输出摘要",
		"成功", "失败", "开始执行",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}

	a.hostsUI.batch = batchState{mode: "transfer", local: "/tmp/a", remote: "/srv/a", concurrency: 5}
	tt = ui.NewTester(a.batchView, 760, 640)
	for _, want := range []string{"批量传输", "本地路径", "远端目录", "开始上传"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
}

func TestServersViewFiltersByTagAndShowsSelection(t *testing.T) {
	a := hostAssetsApp()
	a.hostsUI.tagFilter = "env=prod"
	tt := ui.NewTester(a.serversView, 820, 620)
	if !tt.HasText("env=prod") {
		t.Fatalf("tags missing from the row: %v", tt.Texts())
	}
	if tt.HasText("编辑 db1") {
		t.Fatalf("db1 should be filtered out by the tag: %v", tt.Texts())
	}
	if !tt.HasText("已选 0") {
		t.Fatalf("selection counter missing: %v", tt.Texts())
	}

	a.toggleHostSelected("web1")
	tt.Frame()
	if !tt.HasText("已选 1") {
		t.Fatalf("selection counter did not update: %v", tt.Texts())
	}
	for _, want := range []string{"全选标签", "全选分组", "清空选择", "批量执行", "批量传输"} {
		if !tt.HasText(want) {
			t.Fatalf("missing action %q in %v", want, tt.Texts())
		}
	}
}

func TestEditorRoundTripsTagsAndNotes(t *testing.T) {
	cfg := &config.Config{Dir: t.TempDir(), Hosts: map[string]*config.Host{}}
	d := editorDraft{
		alias: "prod", addr: "10.0.0.5:22", user: "deploy",
		auth: "key", key: "/home/u/.ssh/id_ed25519", hostKey: config.HostKeyTOFU,
		tags: "env=prod, role=web, env=prod", notes: "  gateway  ",
	}
	alias, err := applyDraft(cfg, "", d)
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.Hosts[alias]
	if strings.Join(h.Tags, ",") != "env=prod,role=web" {
		t.Fatalf("tags = %v", h.Tags)
	}
	if h.Notes != "gateway" {
		t.Fatalf("notes = %q", h.Notes)
	}

	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := config.Parse(data, "")
	if err != nil {
		t.Fatalf("saved catalogue does not parse: %v", err)
	}
	if got := back.Hosts["prod"]; strings.Join(got.Tags, ",") != "env=prod,role=web" || got.Notes != "gateway" {
		t.Fatalf("reloaded assets = %+v", got)
	}

	draft := draftOf("prod", back.Hosts["prod"])
	if draft.tags != "env=prod, role=web" || draft.notes != "gateway" {
		t.Fatalf("draft = %+v", draft)
	}
}

func TestEditorFormShowsTagsAndNotes(t *testing.T) {
	a := editorApp()
	a.draft.tags = "env=prod"
	a.draft.notes = "gateway"
	a.draft.showAdvanced = true
	tt := ui.NewTester(a.editorView, 540, 700)
	for _, want := range []string{"标签", "备注"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
}

func TestBatchTransferPassesFilterToUpload(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	var got daemon.FileFilter
	a.hostsUI.uploadFn = func(_ context.Context, host, local, remote string, filter daemon.FileFilter) (int64, error) {
		got = filter
		return 7, nil
	}
	a.hostsUI.batch = batchState{
		mode: "transfer", local: t.TempDir(), remote: "/srv/app",
		include: "tar.gz, log", exclude: "tmp", concurrency: 2,
	}
	done := batchDoneChan(a)
	a.startBatch()
	waitBatchDone(t, done)
	if strings.Join(got.Include, ",") != "tar.gz,log" {
		t.Fatalf("include = %v", got.Include)
	}
	if strings.Join(got.Exclude, ",") != "tmp" {
		t.Fatalf("exclude = %v", got.Exclude)
	}
	if len(a.hostsUI.batch.report.Results) != 1 || a.hostsUI.batch.report.Results[0].Bytes != 7 {
		t.Fatalf("report = %+v", a.hostsUI.batch.report)
	}
}

func TestBatchViewShowsTransferFilterFields(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	a.hostsUI.batch = batchState{mode: "transfer", local: "/tmp/a", remote: "/srv/a", concurrency: 5}
	tt := ui.NewTester(a.batchView, 760, 640)
	for _, want := range []string{"包含后缀", "排除后缀"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
}

func TestBatchExportWritesReport(t *testing.T) {
	a := hostAssetsApp()
	code := 0
	a.hostsUI.batch = batchState{
		mode: "exec", command: "uptime", concurrency: 5,
		report: daemon.BatchReport{
			Op: proto.OpExec, Targets: []string{"web1"}, OK: true,
			Results: []daemon.BatchResult{
				{Host: "web1", Status: daemon.BatchOK, ExitCode: &code, DurationMs: 5, Stdout: "ok\n"},
			},
		},
	}
	tt := ui.NewTester(a.batchView, 760, 640)
	if !tt.HasText("导出结果") {
		t.Fatalf("export button missing: %v", tt.Texts())
	}
	path := filepath.Join(t.TempDir(), "report.json")
	a.hostsUI.saveBatchFn = func() (string, error) { return path, nil }
	a.exportBatchReport()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if !strings.Contains(string(b), `"host": "web1"`) {
				t.Fatalf("report content = %s", b)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("report was never written")
}

func TestBatchViewEnglishHasNoChinese(t *testing.T) {
	a := hostAssetsApp()
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	a.toggleHostSelected("web1")
	code := 0
	a.hostsUI.batch = batchState{
		mode: "exec", command: "uptime", concurrency: 5,
		report: daemon.BatchReport{
			Op: proto.OpExec, Targets: []string{"web1"}, OK: true,
			Results: []daemon.BatchResult{
				{Host: "web1", Status: daemon.BatchOK, ExitCode: &code, DurationMs: 5, Stdout: "ok\n"},
			},
		},
	}
	tt := ui.NewTester(a.batchView, 760, 640)
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("batch view leaked Chinese: %q (all: %v)", text, tt.Texts())
		}
	}
}

func TestLockClearsHostSelection(t *testing.T) {
	a := hostAssetsApp()
	a.hostsUI.tagFilter = "env=prod"
	a.hostsUI.groupFilter = "prod"
	a.toggleHostSelected("web1")
	a.lock()
	if got := a.selectedAliases(); len(got) != 0 {
		t.Fatalf("selection survived lock: %v", got)
	}
	if a.hostsUI.tagFilter != "" || a.hostsUI.groupFilter != "" {
		t.Fatalf("filters survived lock: %q %q", a.hostsUI.tagFilter, a.hostsUI.groupFilter)
	}
}

func TestReopenedBatchIgnoresStaleWorker(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	a.hostsUI.execFn = func(_ context.Context, host, command string) proto.Response {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			<-release
			return proto.Response{OK: true, Host: host, Stdout: "old\n"}
		}
		return proto.Response{OK: true, Host: host, Stdout: "new\n"}
	}
	a.openBatch("exec")
	a.hostsUI.batch.command = "first"
	a.startBatch()
	<-started

	a.openBatch("exec")
	a.hostsUI.batch.command = "second"
	done := batchDoneChan(a)
	a.startBatch()
	waitBatchDone(t, done)
	if got := a.hostsUI.batch.report.Command; got != "second" {
		t.Fatalf("report command = %q", got)
	}

	close(release)
	time.Sleep(50 * time.Millisecond)
	if got := a.hostsUI.batch.report.Command; got != "second" {
		t.Fatalf("stale worker overwrote the report: %q", got)
	}
	if len(a.hostsUI.batch.report.Results) != 1 || !strings.Contains(a.hostsUI.batch.report.Results[0].Stdout, "new") {
		t.Fatalf("report = %+v", a.hostsUI.batch.report)
	}
}

// hasExactText is HasText without substring matches: "已取消" must not count as
// the "取消" button.
func hasExactText(texts []string, want string) bool {
	for _, text := range texts {
		if text == want {
			return true
		}
	}
	return false
}

func batchDoneChan(a *App) chan struct{} {
	ch := make(chan struct{}, 1)
	a.hostsUI.batchDone = func() { ch <- struct{}{} }
	return ch
}

func waitBatchDone(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("batch did not finish")
	}
}

// A long bulk run must be stoppable from its own dialog: the modal window covers
// the server manager, so "close" is unreachable while it runs and Esc used to be
// ignored. Cancelling has to end the worker, mark the in-flight rows cancelled
// and hand the buttons back.
func TestBatchDialogCanCancelARunningRun(t *testing.T) {
	a := hostAssetsApp()
	a.toggleHostSelected("web1")
	started := make(chan struct{})
	release := make(chan struct{})
	a.hostsUI.execFn = func(ctx context.Context, host, command string) proto.Response {
		close(started)
		// Hold the worker inside the task after the cancel so the test can
		// render a frame without racing the worker's onMain write (onMain is
		// inline when there is no window).
		<-ctx.Done()
		<-release
		return proto.Response{OK: false, Host: host,
			Error: &proto.Error{Code: proto.ErrTimeout, Message: "aborted"}}
	}
	a.hostsUI.batch = batchState{mode: "exec", command: "sleep 600", concurrency: 2}
	done := batchDoneChan(a)
	a.startBatch()
	<-started

	tt := ui.NewTester(a.batchView, 760, 640)
	if !hasExactText(tt.Texts(), "取消") {
		t.Fatalf("a running batch has no cancel control: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("cancel click: %v", err)
	}
	if !a.hostsUI.batch.cancelling {
		t.Fatalf("the click did not request a cancel: %+v", a.hostsUI.batch)
	}
	close(release)

	waitBatchDone(t, done)
	if a.hostsUI.batch.running || a.hostsUI.batch.cancelling {
		t.Fatalf("the batch is still marked running: %+v", a.hostsUI.batch)
	}
	report := a.hostsUI.batch.report
	if len(report.Results) != 1 || report.Results[0].Status != daemon.BatchCancelled {
		t.Fatalf("cancelled report = %+v", report.Results)
	}

	// The dialog must be usable again instead of staying locked on "running".
	tt = ui.NewTester(a.batchView, 760, 640)
	for _, want := range []string{"开始执行", "关闭"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q after cancel: %v", want, tt.Texts())
		}
	}
	if hasExactText(tt.Texts(), "取消") {
		t.Fatalf("cancel is still offered after the run ended: %v", tt.Texts())
	}
}
