package gui

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// ── 每个服务端一份工作区 ──────────────────────────────────────────────────

// TestWorkspacePerServerKeepsPageViewState: the view state of the pages that
// act on one server — the settings tab in front, the 资产 page's search, its
// two filters, the selected hosts, the open row and the two destructive clicks
// waiting for their second one, and the armed 删除 of the 补全 abbreviations —
// belongs to that server. Switching away starts clean on the other server and
// coming back restores it (workspace.go).
func TestWorkspacePerServerKeepsPageViewState(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID

	a.settingsTab = "terminal"
	a.serverQuery = "web"
	a.hostsUI.tagFilter = "prod"
	a.hostsUI.groupFilter = "生产"
	a.hostsUI.selected = map[string]bool{"prod": true}
	a.hostsUI.openRow = "srv:row:prod"
	a.hostsUI.delAlias = "prod"
	a.hostsUI.delGroup = "生产"
	a.completerUI.abbrDel = "kl"
	a.serversSel = "prod"
	a.collapsedGroups = map[string]bool{"生产": true}
	a.policyUI.cmd = "rm -rf"

	// The remote server has never been visited: none of the embedded server's
	// view state comes along.
	a.selectServer(remote.ID)
	if a.settingsTab != "" || a.serverQuery != "" || a.hostsUI.tagFilter != "" ||
		a.hostsUI.groupFilter != "" || a.hostsUI.openRow != "" || a.hostsUI.delAlias != "" ||
		a.hostsUI.delGroup != "" || a.completerUI.abbrDel != "" || len(a.hostsUI.selected) != 0 ||
		a.serversSel != "" || len(a.collapsedGroups) != 0 || a.policyUI.cmd != "" {
		t.Fatalf("the remote server inherited view state of the embedded one: settingsTab=%q serverQuery=%q tag=%q group=%q selected=%v open=%q del=%q/%q abbrDel=%q serversSel=%q collapsed=%v policyCmd=%q",
			a.settingsTab, a.serverQuery, a.hostsUI.tagFilter, a.hostsUI.groupFilter, a.hostsUI.selected,
			a.hostsUI.openRow, a.hostsUI.delAlias, a.hostsUI.delGroup, a.completerUI.abbrDel,
			a.serversSel, a.collapsedGroups, a.policyUI.cmd)
	}

	// Its own view state stays with it.
	a.settingsTab = "about"
	a.serverQuery = "db"
	a.hostsUI.tagFilter = "staging"
	a.hostsUI.selected = map[string]bool{"db-1": true}
	a.completerUI.abbrDel = "kk"
	a.completerUI.clearArmed = true
	a.serversSel = "db-1"
	a.collapsedGroups = map[string]bool{"staging": true}
	a.policyUI.cmd = "systemctl restart"

	// Back on the embedded server: its place is exactly where it was left.
	a.selectServer(local.ID)
	if a.settingsTab != "terminal" || a.serverQuery != "web" || a.hostsUI.tagFilter != "prod" ||
		a.hostsUI.groupFilter != "生产" || a.hostsUI.openRow != "srv:row:prod" ||
		a.hostsUI.delAlias != "prod" || a.hostsUI.delGroup != "生产" || a.completerUI.abbrDel != "kl" ||
		!a.hostsUI.selected["prod"] || a.hostsUI.selected["db-1"] || a.completerUI.clearArmed ||
		a.serversSel != "prod" || !a.collapsedGroups["生产"] || a.policyUI.cmd != "rm -rf" {
		t.Fatalf("the embedded server's view state was not restored: settingsTab=%q serverQuery=%q tag=%q group=%q selected=%v open=%q del=%q/%q abbrDel=%q clearArmed=%v serversSel=%q collapsed=%v policyCmd=%q",
			a.settingsTab, a.serverQuery, a.hostsUI.tagFilter, a.hostsUI.groupFilter, a.hostsUI.selected,
			a.hostsUI.openRow, a.hostsUI.delAlias, a.hostsUI.delGroup, a.completerUI.abbrDel, a.completerUI.clearArmed,
			a.serversSel, a.collapsedGroups, a.policyUI.cmd)
	}

	// And the remote server's is still its own.
	a.selectServer(remote.ID)
	if a.settingsTab != "about" || a.serverQuery != "db" || a.hostsUI.tagFilter != "staging" ||
		!a.hostsUI.selected["db-1"] || a.hostsUI.selected["prod"] ||
		a.completerUI.abbrDel != "kk" || !a.completerUI.clearArmed ||
		a.serversSel != "db-1" || !a.collapsedGroups["staging"] || a.policyUI.cmd != "systemctl restart" {
		t.Fatalf("the remote server's view state was not restored: settingsTab=%q serverQuery=%q tag=%q selected=%v abbrDel=%q clearArmed=%v serversSel=%q collapsed=%v policyCmd=%q",
			a.settingsTab, a.serverQuery, a.hostsUI.tagFilter, a.hostsUI.selected,
			a.completerUI.abbrDel, a.completerUI.clearArmed, a.serversSel, a.collapsedGroups, a.policyUI.cmd)
	}
}

// TestUnpairingDropsTheServersWorkspaceState: 解除配对 takes the server's
// per-server state with it — its workspace, its library state and its cluster
// state — because it can never be in front again.
func TestUnpairingDropsTheServersWorkspaceState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, err := appdir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	srv := pairing.Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1"}
	if err := pairing.UpsertServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	a := readyApp(demoHosts...)
	a.loadServers()
	id := serverKey(srv)
	if a.serverIndex(id) < 0 {
		t.Fatalf("loadServers did not read the paired server: %v", a.servers)
	}
	a.selectServer(id)
	a.settingsTab = "about"
	a.ensureCluster().sel = "prod"
	a.ensureOps().sceneSel = "ssh-baseline"
	if _, ok := a.clusterSts[id]; !ok {
		t.Fatal("the paired server has no cluster state to drop")
	}
	if a.opsFor(id) == nil {
		t.Fatal("the paired server has no library state to drop")
	}

	a.unpairServer(*a.serverByID(id))
	if _, ok := a.workspaces[id]; ok {
		t.Fatal("解除配对 kept the workspace of the dropped server")
	}
	if _, ok := a.clusterSts[id]; ok {
		t.Fatal("解除配对 kept the cluster state of the dropped server")
	}
	if a.opsFor(id) != nil {
		t.Fatal("解除配对 kept the library state of the dropped server")
	}
	if a.curServer != localServerID {
		t.Fatalf("curServer = %q, want the built-in server", a.curServer)
	}
}

// ── 服务端数据（主机目录 / 审计尾巴 / 用户 runbook）按服务端 ──────────────

// TestHostsArePerServer: the host catalogue belongs to the server its catalogue
// came from (serverdata.go): a switch shows the other server's hosts, not the
// last one's, and coming back finds them again.
func TestHostsArePerServer(t *testing.T) {
	a := readyApp()
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.setHostsFor(local.ID, []proto.HostInfo{{Alias: "local-1", Addr: "10.0.0.5:22"}})
	if got := a.snapshot().hosts; len(got) != 1 || got[0].Alias != "local-1" {
		t.Fatalf("the embedded server's hosts = %+v", got)
	}

	// The other server has no catalogue of its own yet: the embedded server's
	// hosts do not follow it.
	a.selectServer(remote.ID)
	if got := a.snapshot().hosts; len(got) != 0 {
		t.Fatalf("the other server inherited the embedded one's hosts: %+v", got)
	}
	// Its own catalogue lands in its own entry (what loadCatalogue does with
	// the connection's owner id).
	a.setHostsFor(remote.ID, []proto.HostInfo{{Alias: "remote-1", Addr: "10.0.0.9:22"}})
	if got := a.snapshot().hosts; len(got) != 1 || got[0].Alias != "remote-1" {
		t.Fatalf("the other server's hosts = %+v", got)
	}

	// Back on the embedded server: its own list is still there.
	a.selectServer(local.ID)
	if got := a.snapshot().hosts; len(got) != 1 || got[0].Alias != "local-1" {
		t.Fatalf("the embedded server's hosts came back as %+v", got)
	}
	if got := a.hostsOf(remote.ID); len(got) != 1 || got[0].Alias != "remote-1" {
		t.Fatalf("the other server's hosts were lost: %+v", got)
	}
}

// TestAuditTrailIsPerServer: the audit trail path and the tail read from it are
// the server's own: switching servers does not keep showing the last server's
// audit rows.
func TestAuditTrailIsPerServer(t *testing.T) {
	a := readyApp()
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.setAuditPathFor(local.ID, "/var/lib/hufu/local-audit.log")
	a.setActivity(local.ID, []auditEntry{{Time: "2026-01-02T03:04:05.000Z", Op: "exec", Host: "prod", Command: "local-cmd", OK: true}})
	a.setAuditPathFor(remote.ID, "/srv/hufu/remote-audit.log")
	a.setActivity(remote.ID, []auditEntry{{Time: "2026-01-02T03:04:06.000Z", Op: "exec", Host: "web-1", Command: "remote-cmd", OK: true}})

	s := a.snapshot()
	if s.auditPath != "/var/lib/hufu/local-audit.log" || len(s.activity) != 1 || s.activity[0].Command != "local-cmd" {
		t.Fatalf("the embedded server's audit trail = path %q rows %+v", s.auditPath, s.activity)
	}

	a.selectServer(remote.ID)
	s = a.snapshot()
	if s.auditPath != "/srv/hufu/remote-audit.log" || len(s.activity) != 1 || s.activity[0].Command != "remote-cmd" {
		t.Fatalf("the other server's audit trail = path %q rows %+v (the last server's log must not stay)", s.auditPath, s.activity)
	}

	a.selectServer(local.ID)
	s = a.snapshot()
	if s.auditPath != "/var/lib/hufu/local-audit.log" || len(s.activity) != 1 || s.activity[0].Command != "local-cmd" {
		t.Fatalf("the embedded server's audit trail came back as path %q rows %+v", s.auditPath, s.activity)
	}
}

// TestUserRunbooksArePerServer: the user runbooks cached from script_list are
// the server's that answered: the other server's list is not offered under its
// name, and the 脚本库 catalogue of each server carries its own.
func TestUserRunbooksArePerServer(t *testing.T) {
	a := readyApp()
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.setUserRunbooksFor(local.ID, []runbook.Entry{{ID: "local-rb", Title: "本地流程", Source: "user", Steps: 1}})
	a.setUserRunbooksFor(remote.ID, []runbook.Entry{{ID: "remote-rb", Title: "远端流程", Source: "user", Steps: 2}})

	if got := a.cachedUserRunbooks(); len(got) != 1 || got[0].ID != "local-rb" {
		t.Fatalf("the embedded server's user runbooks = %+v", got)
	}
	if got := a.ensureOps().opsCatalogue.userRunbooks; len(got) != 1 || got[0].ID != "local-rb" {
		t.Fatalf("the embedded server's catalogue = %+v", got)
	}

	a.selectServer(remote.ID)
	if got := a.cachedUserRunbooks(); len(got) != 1 || got[0].ID != "remote-rb" {
		t.Fatalf("the other server's user runbooks = %+v", got)
	}
	if got := a.ensureOps().opsCatalogue.userRunbooks; len(got) != 1 || got[0].ID != "remote-rb" {
		t.Fatalf("the other server's catalogue = %+v", got)
	}

	a.selectServer(local.ID)
	if got := a.cachedUserRunbooks(); len(got) != 1 || got[0].ID != "local-rb" {
		t.Fatalf("the embedded server's user runbooks came back as %+v", got)
	}
}

// TestBatchStateIsPerServer: the bulk dialog's state — the fields, the run in
// flight and its report — is the server's whose hosts it targets: switching
// servers starts clean and coming back finds the matrix.
func TestBatchStateIsPerServer(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID

	*a.batch() = batchState{mode: "exec", command: "uptime", concurrency: 5}
	a.selectServer(remote.ID)
	if st := a.batch(); st.mode != "" || st.command != "" || len(st.report.Results) != 0 {
		t.Fatalf("the other server inherited the embedded one's batch state: %+v", st)
	}
	*a.batch() = batchState{mode: "transfer", local: "/tmp/a", remote: "/srv/a", concurrency: 3}

	a.selectServer(local.ID)
	if st := a.batch(); st.mode != "exec" || st.command != "uptime" {
		t.Fatalf("the embedded server's batch state came back as %+v", st)
	}
	if st := a.batchSts[remote.ID]; st == nil || st.mode != "transfer" || st.local != "/tmp/a" {
		t.Fatalf("the other server's batch state = %+v", st)
	}
}

// TestBatchRunLandsOnItsOwnServer: a bulk run started on one server keeps its
// report on that server after the window switches away, and its requests go to
// that server's connection, not to the server in front.
func TestBatchRunLandsOnItsOwnServer(t *testing.T) {
	a := readyApp()
	rcA := newLocalConn(ipc.Endpoint{Network: "test", Addr: "a"})
	rcA.sess = &ipc.MuxSession{}
	rcB := newRemoteConnFor("tls:b", "10.9.9.9:7443")
	rcB.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{
		{ID: localServerID, Name: tr("本机内嵌"), Kind: "local", conn: rcA},
		{ID: "tls:b", Name: "10.9.9.9:7443", Addr: "10.9.9.9:7443", Kind: "tls", conn: rcB},
	}
	a.curServer = localServerID
	a.setHostsFor(localServerID, []proto.HostInfo{{Alias: "web-1", Addr: "10.0.0.5:22"}})
	a.toggleHostSelected("web-1")

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var used []*ipc.MuxSession
	prev := remoteDo
	remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
		if req.Op != proto.OpExec {
			return proto.Response{OK: true}, nil
		}
		mu.Lock()
		used = append(used, sess)
		mu.Unlock()
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		code := 0
		return proto.Response{OK: true, ExitCode: &code, Stdout: "up"}, nil
	}
	t.Cleanup(func() { remoteDo = prev })

	*a.batch() = batchState{mode: "exec", command: "uptime", concurrency: 1}
	stA := a.batch()
	a.startBatch()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the batch run never sent a request")
	}

	// The window moves to the other server while the run is in flight.
	a.selectServer("tls:b")
	if st := a.batchSts["tls:b"]; st != nil && (st.running || len(st.report.Results) != 0) {
		t.Fatalf("the other server's state took the embedded server's run: %+v", st)
	}
	close(release)
	waitTrue(t, "the batch report on its own server", func() bool {
		return !stA.running && len(stA.report.Results) == 1
	})
	if got := stA.report.Results; len(got) != 1 || got[0].Host != "web-1" || got[0].Status != daemon.BatchOK {
		t.Fatalf("the batch report that landed = %+v", stA.report)
	}
	if st := a.batchSts["tls:b"]; st != nil && len(st.report.Results) != 0 {
		t.Fatalf("the batch report landed on the other server as well: %+v", st)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(used) == 0 {
		t.Fatal("the batch run sent no request")
	}
	for i, sess := range used {
		if sess != rcA.sess {
			t.Fatalf("batch request %d went to session %p, want the run's own server session %p (not the server in front)", i, sess, rcA.sess)
		}
	}
	// Coming back, the report is in the dialog state of the embedded server.
	a.selectServer(localServerID)
	if st := a.batch(); len(st.report.Results) != 1 {
		t.Fatalf("the embedded server's batch state lost its report: %+v", st)
	}
}

// TestBatchDialogOnAnotherServerDoesNotStaleARun: the bulk dialog's generation
// counter lives in the server's own state (batchState.gen), not in a
// window-wide field: opening a dialog on another server must not invalidate a
// run still in flight on the first one — its report lands and its running flag
// clears (doc-reviewer #211 [1]).
func TestBatchDialogOnAnotherServerDoesNotStaleARun(t *testing.T) {
	a := readyApp()
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.setHosts([]proto.HostInfo{{Alias: "web-1", Addr: "10.0.0.5:22"}})
	a.toggleHostSelected("web-1")

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	a.hostsUI.execFn = func(ctx context.Context, host, command string) proto.Response {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		code := 0
		return proto.Response{OK: true, ExitCode: &code, Stdout: "up"}
	}

	*a.batch() = batchState{mode: "exec", command: "uptime", concurrency: 1}
	stA := a.batch()
	a.startBatch()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the batch run never started")
	}

	// The window moves to the other server and opens a bulk dialog there.
	a.selectServer(remote.ID)
	a.openBatch("exec")
	if a.batch() == stA {
		t.Fatal("the other server's dialog is the embedded server's state")
	}

	close(release)
	waitTrue(t, "the embedded server's run to land", func() bool {
		return !stA.running && len(stA.report.Results) == 1
	})
	if stA.report.Results[0].Host != "web-1" || stA.report.Results[0].Status != daemon.BatchOK {
		t.Fatalf("the report that landed = %+v", stA.report)
	}
	if stA.cancel != nil || stA.cancelling {
		t.Fatalf("the finished run left its cancel state behind: cancel=%v cancelling=%v", stA.cancel != nil, stA.cancelling)
	}
	if stB := a.batchSts[remote.ID]; stB != nil && len(stB.report.Results) != 0 {
		t.Fatalf("the report landed on the other server as well: %+v", stB)
	}
}

// ── 脚本库（ops）按服务端 ───────────────────────────────────────────────────

// TestOpsStateIsPerServer: the 脚本库 state — the chosen script, the search,
// and the host status document loaded from the server — is the server's it was
// opened on (a.opss, a.ops being the one of the server in front).
func TestOpsStateIsPerServer(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID

	op := a.ensureOps()
	op.sceneSel = "ssh-baseline"
	op.sceneQuery = "base"
	if a.ops != op {
		t.Fatalf("a.ops is not the library state of the server in front: %p vs %p", a.ops, op)
	}
	if a.opsFor(remote.ID) != nil {
		t.Fatalf("the remote server already holds a library state: %+v", a.opsFor(remote.ID))
	}

	// The other server starts with its own, empty state — its own chosen
	// script, not the embedded server's.
	a.selectServer(remote.ID)
	if a.ops != nil {
		t.Fatalf("after the switch a.ops still points at the embedded server's state: %+v", a.ops)
	}
	rop := a.ensureOps()
	if rop == op || rop.sceneSel != "" || rop.sceneQuery != "" {
		t.Fatalf("the remote server inherited the embedded one's library state: %+v", rop)
	}
	rop.sceneSel = "net-firewall"

	// Back on the embedded server its choice is still there, and the remote
	// one keeps its own.
	a.selectServer(local.ID)
	if a.ops != op {
		t.Fatalf("a.ops did not come back to the embedded server's state: %p vs %p", a.ops, op)
	}
	if got := a.ensureOps(); got.sceneSel != "ssh-baseline" || got.sceneQuery != "base" {
		t.Fatalf("the embedded server's library state = %+v", got)
	}
	if got := a.opsFor(remote.ID); got == nil || got.sceneSel != "net-firewall" {
		t.Fatalf("the remote server's library state = %+v", got)
	}
}

// TestOpsStoreIsPerServer: the host status document (ops_status_get /
// ops_status_save) is read from, kept in and written to the server's own
// connection: two servers never share one store, and coming back reuses the
// store that server already loaded.
func TestOpsStoreIsPerServer(t *testing.T) {
	a := readyApp()
	rcA := newLocalConn(ipc.Endpoint{Network: "test", Addr: "a"})
	rcA.sess = &ipc.MuxSession{}
	rcB := newRemoteConnFor("tls:b", "10.9.9.9:7443")
	rcB.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{
		{ID: localServerID, Name: tr("本机内嵌"), Kind: "local", conn: rcA},
		{ID: "tls:b", Name: "10.9.9.9:7443", Addr: "10.9.9.9:7443", Kind: "tls", conn: rcB},
	}
	a.curServer = localServerID

	prev := remoteDo
	remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
		if req.Op != proto.OpOpsStatusGet {
			return proto.Response{OK: true}, nil
		}
		host := "a-host"
		if sess == rcB.sess {
			host = "b-host"
		}
		doc := opsStatusFile{
			Version: opsStatusVersion,
			Hosts:   map[string]opsHostStatus{host: {At: time.Now()}},
			Scenes:  map[string]map[string]opsSceneRun{},
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Errorf("marshal the status document: %v", err)
			return proto.Response{}, err
		}
		return proto.Response{OK: true, Data: data}, nil
	}
	t.Cleanup(func() { remoteDo = prev })

	stA := a.opsStore()
	if _, ok := stA.status("a-host"); !ok {
		t.Fatalf("the embedded server's status document did not land: %+v", stA.statuses)
	}
	if _, ok := stA.status("b-host"); ok {
		t.Fatalf("the embedded server's store took the other server's host: %+v", stA.statuses)
	}

	a.selectServer("tls:b")
	stB := a.opsStore()
	if stB == stA {
		t.Fatal("the two servers share one status store")
	}
	if _, ok := stB.status("b-host"); !ok {
		t.Fatalf("the other server's status document did not land: %+v", stB.statuses)
	}
	if _, ok := stB.status("a-host"); ok {
		t.Fatalf("the other server's store took the embedded server's host: %+v", stB.statuses)
	}

	// Coming back to the embedded server reuses the store it already loaded —
	// one document per server, not a reload per switch.
	a.selectServer(localServerID)
	if got := a.opsStore(); got != stA {
		t.Fatalf("the embedded server's status store was rebuilt on the way back: %p vs %p", got, stA)
	}
}

// ── 集群（cluster）按服务端 + 异步作业归属 ────────────────────────────────

// otherServerEntry is a second server entry of a cluster test: a placeholder
// connection, so switching to it dials nothing.
func otherServerEntry() serverEntry {
	return serverEntry{
		ID: "tls:10.9.9.9:7443", Name: "10.9.9.9:7443", Addr: "10.9.9.9:7443", Kind: "tls",
		conn: &placeholderConn{state: ConnConnected},
	}
}

// TestClusterStateIsPerServer: the cluster sections, the matrix and the run
// report belong to the server whose catalogue the clusters came from. Switching
// away does not show that matrix under the other server, and coming back finds
// it where it was (a.clusterSts).
func TestClusterStateIsPerServer(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	other := otherServerEntry()
	a.servers = append(a.servers, other)

	tt := clusterTester(t, a, "prod", 1100, 900)
	clusterWaitRead(t, a, tt, "prod", 2)
	stA := a.clusterSts[localServerID]
	if stA == nil || stA.sel != "prod" || stA.loadedFor != "prod" || len(stA.rows) != 2 {
		t.Fatalf("the embedded server's cluster state = %+v, want the prod matrix", stA)
	}

	// The other server has no matrix of its own yet: nothing of the embedded
	// server's state comes along.
	a.selectServer(other.ID)
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.sel != "" || len(stB.rows) != 0 || stB.loadedFor != "") {
		t.Fatalf("the other server inherited the embedded server's cluster state: %+v", stB)
	}
	if st := a.ensureCluster(); st.serverID != other.ID || st.sel != "" || len(st.rows) != 0 {
		t.Fatalf("the other server's cluster state is not fresh: %+v", st)
	}

	// Back on the embedded server: its section, its matrix, its rows.
	a.selectServer(localServerID)
	stA = a.clusterSts[localServerID]
	if stA == nil || stA.sel != "prod" || stA.loadedFor != "prod" || len(stA.rows) != 2 {
		t.Fatalf("the embedded server's cluster state came back as %+v", stA)
	}
	tt.Frame()
	for _, want := range []string{"监控矩阵 · prod", "web-1", "web-2"} {
		if !tt.HasText(want) {
			t.Fatalf("the matrix of the embedded server is not on screen after coming back (%q missing): %v", want, tt.Texts())
		}
	}
}

// TestClusterRunLandsOnItsOwnServer: a run started on one server keeps running
// after the window switches away, and its report lands in that server's state —
// the other server's state takes nothing — and coming back shows it as it was.
func TestClusterRunLandsOnItsOwnServer(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	other := otherServerEntry()
	a.servers = append(a.servers, other)

	started := make(chan struct{})
	release := make(chan struct{})
	fake := &clusterRunFake{reply: func(c clusterRunCall, _ context.Context) daemon.BatchReport {
		close(started)
		<-release
		return clusterRunReport(c.Targets,
			clusterRunRow("web-1", daemon.BatchOK, 0, "up", "", ""),
			clusterRunRow("web-2", daemon.BatchOK, 0, "up", "", ""),
		)
	}}
	a.clusterRun = fake.fn()
	tt := clusterTester(t, a, "prod", 1100, 900)
	clusterWaitRead(t, a, tt, "prod", 2)

	st := a.ensureCluster()
	st.runCmd = "uptime"
	a.startClusterRun("prod")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the run never started")
	}

	// The window moves to the other server while the run is in flight.
	a.selectServer(other.ID)
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.runHas || stB.runRunning || len(stB.runReport.Results) != 0) {
		t.Fatalf("the other server's state took the run of the embedded server: %+v", stB)
	}

	close(release)
	waitTrue(t, "the run report to land on its own server", func() bool {
		return !st.runRunning && st.runHas && len(st.runReport.Results) == 2
	})
	if r := st.runReport.Results; len(r) != 2 || r[0].Host != "web-1" || r[1].Host != "web-2" {
		t.Fatalf("the report that landed = %+v", st.runReport)
	}
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.runHas || len(stB.runReport.Results) != 0) {
		t.Fatalf("the report landed on the other server as well: %+v", stB)
	}

	// Back on the embedded server the matrix of the run is on screen as it
	// was.
	a.selectServer(localServerID)
	tt.Frame()
	if want := clusterRunSummaryLine(st.runReport); !tt.HasText(want) {
		t.Fatalf("the run report of the embedded server is not on screen after coming back (%q missing): %v", want, tt.Texts())
	}
}

// TestClusterRunUsesItsOwnServersClient: the requests of a run travel on the
// connection of the server the run was started on, not on whatever server is in
// front when each request goes out. The run's transport is the seam
// clusterCallOn; the test records which connection every request used.
func TestClusterRunUsesItsOwnServersClient(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, clusterTestFetch(t))
	rcA := a.serverClientFor(localServerID)
	if rcA == nil {
		t.Fatal("the embedded server has no connection")
	}
	rcB := newRemoteConnFor("tls:10.9.9.9:7443", "10.9.9.9:7443")
	rcB.set(ConnConnected, "", nil, "0.4.0", true)
	other := serverEntry{
		ID: "tls:10.9.9.9:7443", Name: "10.9.9.9:7443", Addr: "10.9.9.9:7443", Kind: "tls", conn: rcB,
	}
	a.servers = append(a.servers, other)
	t.Cleanup(func() { rcB.Close() })

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var used []*serverClient
	prev := clusterCallOn
	clusterCallOn = func(ctx context.Context, rc *serverClient, req proto.Request) proto.Response {
		mu.Lock()
		used = append(used, rc)
		mu.Unlock()
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		code := 0
		return proto.Response{OK: true, ExitCode: &code, Stdout: "up"}
	}
	t.Cleanup(func() { clusterCallOn = prev })

	// The matrix is read through the test's health seam, so only the run's own
	// requests go over clusterCallOn.
	tt := clusterTester(t, a, "prod", 1100, 900)
	clusterWaitRead(t, a, tt, "prod", 2)
	st := a.ensureCluster()
	st.runCmd = "uptime"
	a.startClusterRun("prod")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the run never sent a request")
	}

	// The window moves to the other server before the run's requests go out.
	a.selectServer(other.ID)
	if a.curServerID() != other.ID {
		t.Fatalf("the window did not switch: curServer = %q", a.curServerID())
	}
	close(release)
	waitTrue(t, "the run report on the embedded server", func() bool {
		return !st.runRunning && st.runHas && len(st.runReport.Results) == 2
	})

	mu.Lock()
	defer mu.Unlock()
	if len(used) == 0 {
		t.Fatal("the run sent no request")
	}
	for i, rc := range used {
		if rc != rcA {
			t.Fatalf("request %d went to connection %p, want the connection of the run's own server %p (not the server in front)", i, rc, rcA)
		}
	}
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.runHas || len(stB.runReport.Results) != 0) {
		t.Fatalf("the other server's state took the run report: %+v", stB)
	}
}

// TestClusterMonitorReadLandsInItsOwnState: a matrix read that was in flight
// when the window switched servers lands in the state of the server whose
// cluster was read, and never in the other one's.
func TestClusterMonitorReadLandsInItsOwnState(t *testing.T) {
	clusters := map[string]config.Cluster{"prod": {Members: []string{"web-1", "web-2"}}}
	entered := make(chan struct{}, 1)
	block := make(chan struct{})
	fetch := func(ctx context.Context, host string) (health.Snapshot, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-block
		return health.Snapshot{Host: host, TS: time.Now()}, nil
	}
	a := clusterTestApp(t, clusterTestHosts("web-1", "web-2"), clusters, fetch)
	other := otherServerEntry()
	a.servers = append(a.servers, other)

	a.selectCluster("prod")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the matrix read never started")
	}

	// The window switches while the read is still in flight.
	a.selectServer(other.ID)
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.loadedFor != "" || len(stB.rows) != 0) {
		t.Fatalf("an in-flight read of the embedded server landed on the other server: %+v", stB)
	}
	close(block)
	stA := a.clusterSts[localServerID]
	if stA == nil {
		t.Fatal("the embedded server's cluster state is gone")
	}
	waitTrue(t, "the matrix to land on its own server", func() bool {
		return stA.loadedFor == "prod" && len(stA.rows) == 2 && !stA.loading
	})
	if stB := a.clusterSts[other.ID]; stB != nil && (stB.loadedFor != "" || len(stB.rows) != 0) {
		t.Fatalf("the read landed on the other server as well: %+v", stB)
	}

	// Coming back shows the matrix the read landed in.
	a.selectServer(localServerID)
	tt := ui.NewTester(a.serversView, 1100, 900)
	tt.Frame()
	for _, want := range []string{"监控矩阵 · prod", "web-1", "web-2"} {
		if !tt.HasText(want) {
			t.Fatalf("the matrix of the embedded server is not on screen after coming back (%q missing): %v", want, tt.Texts())
		}
	}
}
