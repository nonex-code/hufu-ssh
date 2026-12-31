package gui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
)

// completerServerApp is readyApp attached to a fake mux server whose completer
// store answers what the test seeded, with the window's store built the way
// production builds it (a temporary cache in front of the server's store).
func completerServerApp(t *testing.T, f *fakeSessionMux, localDir string) (*App, *serverCompleterStore, *serverClient) {
	t.Helper()
	a := readyApp(demoHosts...)
	a.opts.Endpoint = f.ep
	st, err := a.newServerCompleterStore(localDir)
	if err != nil {
		t.Fatalf("newServerCompleterStore: %v", err)
	}
	a.complete = st
	t.Cleanup(func() { _ = st.Close() })
	rc := attachTestServer(t, a, f.ep)
	return a, st, rc
}

// TestCompleterStoreLoadsFromTheServer: the history lives on the server. The
// window's store reads the preferences and which hosts have history
// (completer_state) at start, and one host's records only when that host is
// needed (completer_records_get {"host": …}) — a window showing one session
// never pulls every host's whole history.
func TestCompleterStoreLoadsFromTheServer(t *testing.T) {
	now := time.Now().UnixMilli()
	f := startFakeSessionMux(t)
	f.completerStateJSON = `{"ok":true,"prefs":{"paused":false,"sanitize":true,"retentionDays":120,"maxRowsPerHost":100000,` +
		`"abbr":[{"k":"kl","v":"kubectl logs"}],"pinned":[],"hidden":[]},"abbr":[{"k":"kl","v":"kubectl logs"}],"hosts":{"prod":[{"key":"kubectl get","uses":2,"score":1}]}}`
	recs, _ := json.Marshal(map[string]any{"ok": true, "count": 2, "hosts": map[string]any{
		"prod": []completer.Record{
			{ID: "r1", T: now, Text: "kubectl get pods", K: "kubectl get", H: "prod"},
			{ID: "r2", T: now, Text: "kubectl get svc", K: "kubectl get", H: "prod"},
		},
		"local:bash": []completer.Record{
			{ID: "r3", T: now, Text: "systemctl status nginx", K: "systemctl status", H: "local:bash"},
		},
	}})
	f.completerRecordsJSON = string(recs)

	_, st, _ := completerServerApp(t, f, "")
	st.load()

	if _, ok := f.callFor("completer_state"); !ok {
		t.Fatal("the store did not read completer_state")
	}
	// Nothing else was pulled: no host's records were asked for at start.
	if c, ok := f.callFor("completer_records_get"); ok {
		t.Fatalf("the store pulled records it did not need: %+v", c.Args)
	}
	if got := st.Complete("prod", "kubectl get p"); len(got) != 0 {
		t.Fatalf("candidates before the host was read = %+v", got)
	}
	// The preferences came from the server (the abbreviation table and the
	// retention policy are the server's).
	p := st.Prefs()
	if len(p.Abbr) != 1 || p.Abbr[0].K != "kl" || p.Abbr[0].V != "kubectl logs" || p.RetentionDays != 120 {
		t.Fatalf("prefs = %+v, want the server's abbreviation table and retention", p)
	}

	// One host is read on demand, with its host in the arguments.
	if !st.fetchHost("prod") {
		t.Fatal("fetchHost(prod) failed")
	}
	c, ok := f.callFor("completer_records_get")
	if !ok || c.Args["host"] != "prod" {
		t.Fatalf("completer_records_get args = %v, want host prod", c.Args)
	}
	cands := st.Complete("prod", "kubectl get p")
	if len(cands) == 0 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("candidates for prod = %+v, want kubectl get pods", cands)
	}
	if keys := st.TopKeys("prod", 5); len(keys) != 1 || keys[0].Key != "kubectl get" || keys[0].Uses != 2 {
		t.Fatalf("top keys = %+v, want kubectl get x2", keys)
	}
	// The other host was NOT pulled along with it; it is its own read.
	if got := st.Complete("local:bash", "systemctl s"); len(got) != 0 {
		t.Fatalf("another host's records came along unasked: %+v", got)
	}
	if !st.fetchHost("local:bash") {
		t.Fatal("fetchHost(local:bash) failed")
	}
	if got := st.Complete("local:bash", "systemctl s"); len(got) == 0 || got[0].Text != "systemctl status nginx" {
		t.Fatalf("local:bash candidates = %+v", got)
	}
	// The cache is a temporary directory, not the user's store.
	if st.Dir() == "" || st.Dir() == filepath.Join(os.TempDir(), "complete") {
		t.Fatalf("cache dir = %q, want a temp directory of its own", st.Dir())
	}

	// A panel seeded before the load lands is reseeded from the server's prefs;
	// showing a host asks for that host's records.
	st.a.completerUI.loaded = false
	st2 := st
	st2.mu.Lock()
	delete(st2.hostsRead, "prod") // the panel's own read is what fills it now
	st2.mu.Unlock()
	tt := ui.NewTester(completerPanelWithTab(t, st.a, "prod"), 760, 800)
	waitTrue(t, "the panel's host read", func() bool {
		tt.Frame()
		return tt.HasText("kubectl get")
	})
	if !tt.HasText("kl → kubectl logs") {
		t.Fatalf("the panel does not show the server's abbreviation: %v", tt.Texts())
	}
}

// TestCompleterRecordsAreFetchedPerHostOnDemand: the window's own triggers ask
// for a host's records — an open tab's host (ensureOpenTabHosts) and the 命令补全
// page's host — each once, and never for a host nobody looks at.
func TestCompleterRecordsAreFetchedPerHostOnDemand(t *testing.T) {
	now := time.Now().UnixMilli()
	f := startFakeSessionMux(t)
	recs, _ := json.Marshal(map[string]any{"ok": true, "count": 2, "hosts": map[string]any{
		"prod":    []completer.Record{{ID: "r1", T: now, Text: "kubectl get pods", K: "kubectl get", H: "prod"}},
		"staging": []completer.Record{{ID: "r2", T: now, Text: "docker ps", K: "docker ps", H: "staging"}},
	}})
	f.completerRecordsJSON = string(recs)

	a, st, _ := completerServerApp(t, f, "")
	st.load()
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	a.activeTab = 0
	a.ensureOpenTabHosts()

	waitTrue(t, "the tab's host read", func() bool {
		c, ok := f.callFor("completer_records_get")
		return ok && c.Args["host"] == "prod"
	})
	waitTrue(t, "the tab's host in the cache", func() bool {
		return len(st.Complete("prod", "kubectl get p")) > 0
	})
	// The host nobody looked at was not asked for.
	if c, ok := f.callFor("completer_records_get"); !ok || c.Args["host"] != "prod" {
		t.Fatalf("completer_records_get = %v, want only prod", c.Args)
	}
	for _, call := range f.calls {
		if call.Op == "completer_records_get" && call.Args["host"] == "staging" {
			t.Fatal("staging's records were pulled although nobody looked at that host")
		}
	}
	if got := st.Complete("staging", "docker p"); len(got) != 0 {
		t.Fatalf("staging candidates = %+v, want none yet", got)
	}
	// Asking again for a host already read sends nothing.
	before := 0
	for _, call := range f.calls {
		if call.Op == "completer_records_get" {
			before++
		}
	}
	st.ensureHost("prod")
	time.Sleep(50 * time.Millisecond)
	after := 0
	f.mu.Lock()
	for _, call := range f.calls {
		if call.Op == "completer_records_get" {
			after++
		}
	}
	f.mu.Unlock()
	if after != before {
		t.Fatalf("a host already in the cache was asked for again (%d -> %d)", before, after)
	}
}

// completerPanelWithTab renders the 命令补全 page with one session tab open so
// the page has a host to show.
func completerPanelWithTab(t *testing.T, a *App, host string) func(*ui.Context) {
	t.Helper()
	a.tabs = []*terminalTab{{id: 1, host: host, forwardPane: newForwardPane()}}
	a.activeTab = 0
	a.completerUI.loaded = false
	return a.completerPanelView
}

// TestCompleterRecordAppendGoesToTheServer: a line the completer records goes
// into the cache (so the next keystroke completes from it) and to the server
// (completer_record_add) — the window writes no history file of its own.
func TestCompleterRecordAppendGoesToTheServer(t *testing.T) {
	f := startFakeSessionMux(t)
	_, st, _ := completerServerApp(t, f, "")
	st.load()

	rec := completer.Record{
		ID: "r9", T: time.Now().UnixMilli(),
		Text: "docker compose up", K: "docker compose", H: "prod",
	}
	if err := st.Append(rec); err != nil {
		t.Fatalf("Append: %v", err)
	}
	// The cache completes from it at once.
	if got := st.Complete("prod", "docker comp"); len(got) == 0 || got[0].Text != "docker compose up" {
		t.Fatalf("candidates after the append = %+v", got)
	}
	// And the server was told.
	waitTrue(t, "completer_record_add", func() bool {
		_, ok := f.callFor("completer_record_add")
		return ok
	})
	c, _ := f.callFor("completer_record_add")
	list, _ := c.Args["records"].([]any)
	if len(list) != 1 {
		t.Fatalf("completer_record_add records = %v", c.Args["records"])
	}
	one, _ := list[0].(map[string]any)
	if one["text"] != "docker compose up" || one["h"] != "prod" || one["k"] != "docker compose" || one["id"] != "r9" {
		t.Fatalf("record sent = %v", one)
	}
	// A paused store records nothing and tells the server nothing.
	if err := st.SetPrefs(completer.Prefs{Paused: true, Sanitize: true, RetentionDays: 90, MaxRowsPerHost: 100000}); err != nil {
		t.Fatalf("SetPrefs paused: %v", err)
	}
	calls := len(f.calls)
	if err := st.Append(completer.Record{ID: "r10", Text: "while paused", K: "while", H: "prod", T: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	after := len(f.calls)
	f.mu.Unlock()
	if after != calls {
		t.Fatalf("a paused store still called the server: %+v", f.calls[calls:])
	}
}

// TestCompleterStoreWritesGoToTheServer: the panel's edits are the server's
// writes — the preferences through completer_import, one host's history
// through completer_clear_host — and a device without admin can do neither.
func TestCompleterStoreWritesGoToTheServer(t *testing.T) {
	f := startFakeSessionMux(t)
	_, st, _ := completerServerApp(t, f, "")
	st.load()

	want := completer.Prefs{
		Sanitize: true, RetentionDays: 30, MaxRowsPerHost: 100000,
		Abbr:   []completer.Abbr{{K: "g", V: "git status"}},
		Pinned: []string{}, Hidden: []string{},
	}
	if err := st.SetPrefs(want); err != nil {
		t.Fatalf("SetPrefs: %v", err)
	}
	c, ok := f.callFor("completer_import")
	if !ok {
		t.Fatal("SetPrefs did not call completer_import")
	}
	prefs, _ := c.Args["prefs"].(map[string]any)
	if prefs == nil || prefs["retentionDays"] != float64(30) {
		t.Fatalf("completer_import args = %v", c.Args)
	}
	abbr, _ := prefs["abbr"].([]any)
	if len(abbr) != 1 {
		t.Fatalf("completer_import abbr = %v", prefs["abbr"])
	}
	// The cache follows the server's answer.
	if got := st.Prefs(); got.RetentionDays != 30 || len(got.Abbr) != 1 || got.Abbr[0].K != "g" {
		t.Fatalf("prefs after the save = %+v", got)
	}

	// 清空 one host is completer_clear_host, a confirmed write.
	if err := st.Append(completer.Record{ID: "r1", Text: "ls -la", K: "ls", H: "prod", T: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearHost("prod"); err != nil {
		t.Fatalf("ClearHost: %v", err)
	}
	cc, ok := f.callFor("completer_clear_host")
	if !ok {
		t.Fatal("ClearHost did not call completer_clear_host")
	}
	if cc.Args["host"] != "prod" || cc.Args["confirm"] != true || cc.Args["dry_run"] != false {
		t.Fatalf("completer_clear_host args = %v", cc.Args)
	}
	if got := st.TopKeys("prod", 5); len(got) != 0 {
		t.Fatalf("the cache still holds the cleared host: %+v", got)
	}
}

// TestCompleterReadOnlyWithoutAdmin: the completer writes are admin ops. A
// device that was not granted admin sees the page read-only, with the reason
// on it, and the buttons change nothing.
func TestCompleterReadOnlyWithoutAdmin(t *testing.T) {
	f := startFakeSessionMux(t)
	f.caps = []string{"read", "exec", "session", "forward", "approve", "audit"}
	a, st, _ := completerServerApp(t, f, "")
	st.load()

	if note := st.readOnlyNote(); note != "本设备未授予 admin 权能：补全历史只读" {
		t.Fatalf("readOnlyNote = %q", note)
	}
	if err := st.SetPrefs(completer.Prefs{Sanitize: true, RetentionDays: 90, MaxRowsPerHost: 100000}); err == nil {
		t.Fatal("SetPrefs succeeded on a device without admin")
	}
	if err := st.ClearHost("prod"); err == nil {
		t.Fatal("ClearHost succeeded on a device without admin")
	}
	for _, op := range []string{"completer_import", "completer_clear_host"} {
		if _, ok := f.callFor(op); ok {
			t.Fatalf("a read-only device sent %s", op)
		}
	}
	tt := ui.NewTester(completerPanelWithTab(t, a, "prod"), 760, 800)
	if !tt.HasText("本设备未授予 admin 权能：补全历史只读") {
		t.Fatalf("the page does not say it is read-only: %v", tt.Texts())
	}
}

// TestCompleterLocalDirIsImportedOnce: an older install's ~/.hufu-ssh/complete
// is imported once when the server has nothing yet (records through
// completer_record_add, preferences through completer_import), and renamed to
// complete.imported so it never happens twice.
func TestCompleterLocalDirIsImportedOnce(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), "complete")
	old, err := completer.Open(localDir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for _, rec := range []completer.Record{
		{ID: "old1", T: now, Text: "docker ps -a", K: "docker ps", H: "prod"},
		{ID: "old2", T: now, Text: "uptime", K: "uptime", H: "prod"},
	} {
		if err := old.Append(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.SetPrefs(completer.Prefs{
		Sanitize: true, RetentionDays: 45, MaxRowsPerHost: 100000,
		Abbr: []completer.Abbr{{K: "dp", V: "docker ps"}}, Pinned: []string{}, Hidden: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	f := startFakeSessionMux(t) // the server holds nothing yet
	_, st, _ := completerServerApp(t, f, localDir)
	st.load()

	c, ok := f.callFor("completer_record_add")
	if !ok {
		t.Fatal("the local history was not imported")
	}
	list, _ := c.Args["records"].([]any)
	if len(list) != 2 {
		t.Fatalf("imported records = %v, want 2", c.Args["records"])
	}
	texts := map[string]bool{}
	for _, it := range list {
		one, _ := it.(map[string]any)
		if s, _ := one["text"].(string); s != "" {
			texts[s] = true
		}
	}
	if !texts["docker ps -a"] || !texts["uptime"] {
		t.Fatalf("imported records = %v", c.Args["records"])
	}
	imp, ok := f.callFor("completer_import")
	if !ok {
		t.Fatal("the local preferences were not imported")
	}
	prefs, _ := imp.Args["prefs"].(map[string]any)
	if prefs == nil || prefs["retentionDays"] != float64(45) {
		t.Fatalf("completer_import args = %v", imp.Args)
	}
	// The directory is renamed so the import happens once.
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatalf("the local directory is still there after the import: %v", err)
	}
	if _, err := os.Stat(localDir + ".imported"); err != nil {
		t.Fatalf("the import left no marker directory: %v", err)
	}
	// The window completes from what it imported right away.
	if got := st.Complete("prod", "docker p"); len(got) == 0 || got[0].Text != "docker ps -a" {
		t.Fatalf("candidates after the import = %+v", got)
	}
	if got := st.Prefs(); got.RetentionDays != 45 || len(got.Abbr) != 1 || got.Abbr[0].K != "dp" {
		t.Fatalf("prefs after the import = %+v", got)
	}
}

// TestCompleterImportSkippedWhenServerHasRecords: the import happens only when
// the server has nothing. With records on the server the local directory is
// left exactly as it is (not renamed, nothing sent).
func TestCompleterImportSkippedWhenServerHasRecords(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), "complete")
	old, err := completer.Open(localDir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if err := old.Append(completer.Record{ID: "old1", T: now, Text: "local only", K: "local", H: "prod"}); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	f := startFakeSessionMux(t)
	// The server already has history: completer_state names a host with top
	// keys (that is what says "not empty" — no record is pulled to find out).
	f.completerStateJSON = `{"ok":true,"prefs":{"paused":false,"sanitize":true,"retentionDays":90,"maxRowsPerHost":100000,"abbr":[],"pinned":[],"hidden":[]},"abbr":[],"hosts":{"prod":[{"key":"server","uses":1,"score":1}]}}`
	recs, _ := json.Marshal(map[string]any{"ok": true, "count": 1, "hosts": map[string]any{
		"prod": []completer.Record{{ID: "srv1", T: now, Text: "server has this", K: "server", H: "prod"}},
	}})
	f.completerRecordsJSON = string(recs)
	_, st, _ := completerServerApp(t, f, localDir)
	st.load()

	if _, ok := f.callFor("completer_record_add"); ok {
		t.Fatal("the local history was imported although the server has records")
	}
	if _, ok := f.callFor("completer_import"); ok {
		t.Fatal("the local preferences were imported although the server has records")
	}
	if _, err := os.Stat(localDir); err != nil {
		t.Fatalf("the local directory was touched: %v", err)
	}
	if _, err := os.Stat(localDir + ".imported"); !os.IsNotExist(err) {
		t.Fatal("the local directory was renamed although nothing was imported")
	}
	// The host's records are the server's (and only read when asked for).
	if !st.fetchHost("prod") {
		t.Fatal("fetchHost(prod) failed")
	}
	if got := st.Complete("prod", "server has"); len(got) == 0 || got[0].Text != "server has this" {
		t.Fatalf("candidates = %+v, want the server's", got)
	}
	if got := st.Complete("prod", "local only"); len(got) != 0 {
		t.Fatalf("the local line leaked into the cache: %+v", got)
	}
}

// TestCompleterStoreFollowsTheServerInFront: the history and the preferences
// are the server's, so the cache belongs to the connection in front. Switching
// to another server — even one with a host of the same alias — drops the
// previous server's records, abbreviation table and retention, and reads the
// new server's.
func TestCompleterStoreFollowsTheServerInFront(t *testing.T) {
	now := time.Now().UnixMilli()
	recs := func(text string) string {
		b, _ := json.Marshal(map[string]any{"ok": true, "count": 1, "hosts": map[string]any{
			"prod": []completer.Record{{ID: "r-" + text, T: now, Text: text, K: "k", H: "prod"}},
		}})
		return string(b)
	}
	state := func(abbrKey, abbrVal string, days int) string {
		b, _ := json.Marshal(map[string]any{"ok": true,
			"prefs": map[string]any{"paused": false, "sanitize": true, "retentionDays": days, "maxRowsPerHost": 100000,
				"abbr": []completer.Abbr{{K: abbrKey, V: abbrVal}}, "pinned": []string{}, "hidden": []string{}},
			"abbr":  []completer.Abbr{{K: abbrKey, V: abbrVal}},
			"hosts": map[string]any{"prod": []map[string]any{{"key": "k", "uses": 1, "score": 1}}},
		})
		return string(b)
	}

	fA := startFakeSessionMux(t)
	fA.completerStateJSON = state("a1", "alpha", 90)
	fA.completerRecordsJSON = recs("alpha command")
	fB := startFakeSessionMux(t)
	fB.completerStateJSON = state("b1", "beta", 30)
	fB.completerRecordsJSON = recs("beta command")

	a := readyApp(demoHosts...)
	a.opts.Endpoint = fA.ep
	rcA := a.localClient()
	a.servers = []serverEntry{a.localServerEntry()}
	a.curServer = localServerID
	if err := rcA.Connect(context.Background(), a); err != nil {
		t.Fatalf("connect server A: %v", err)
	}
	t.Cleanup(func() { rcA.Close() })
	st, err := a.newServerCompleterStore("")
	if err != nil {
		t.Fatal(err)
	}
	a.complete = st
	t.Cleanup(func() { _ = st.Close() })

	st.load()
	if !st.fetchHost("prod") {
		t.Fatal("fetchHost(prod) on server A failed")
	}
	if got := st.Complete("prod", "alpha"); len(got) == 0 || got[0].Text != "alpha command" {
		t.Fatalf("server A candidates = %+v", got)
	}
	if got := st.Prefs(); got.RetentionDays != 90 || len(got.Abbr) != 1 || got.Abbr[0].K != "a1" {
		t.Fatalf("server A prefs = %+v", got)
	}

	// The window switches to server B: another connection, its own store.
	rcB := &serverClient{id: "srvB", kind: "local", ep: fB.ep, state: ConnOffline, asked: map[string]bool{}}
	if err := rcB.Connect(context.Background(), a); err != nil {
		t.Fatalf("connect server B: %v", err)
	}
	t.Cleanup(func() { rcB.Close() })
	a.servers = append(a.servers, serverEntry{ID: "srvB", Name: "B", Kind: "local", conn: rcB})
	a.curServer = "srvB"

	st.load()
	if _, ok := fB.callFor("completer_state"); !ok {
		t.Fatal("server B's completer_state was not read after the switch")
	}
	// A's records and preferences are gone: nothing of A is offered under B's
	// host of the same name.
	if got := st.Complete("prod", "alpha"); len(got) != 0 {
		t.Fatalf("server A's records survived the switch: %+v", got)
	}
	if got := st.Prefs(); got.RetentionDays != 30 || len(got.Abbr) != 1 || got.Abbr[0].K != "b1" {
		t.Fatalf("prefs after the switch = %+v, want server B's", got)
	}
	// B's own host reads on demand, as before.
	if !st.fetchHost("prod") {
		t.Fatal("fetchHost(prod) on server B failed")
	}
	if got := st.Complete("prod", "beta"); len(got) == 0 || got[0].Text != "beta command" {
		t.Fatalf("server B candidates = %+v", got)
	}
	if got := st.Complete("prod", "alpha"); len(got) != 0 {
		t.Fatalf("server A's record came back after the switch: %+v", got)
	}
}

// TestCompleterImportNeedsAdmin: without admin the local directory is imported
// by nobody — the server refuses the write, so nothing is renamed either.
func TestCompleterImportNeedsAdmin(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), "complete")
	old, err := completer.Open(localDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Append(completer.Record{ID: "old1", T: time.Now().UnixMilli(), Text: "docker ps", K: "docker", H: "prod"}); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	f := startFakeSessionMux(t)
	f.caps = []string{"read", "exec", "session", "forward", "approve", "audit"}
	// The server refuses the write the way a real one does (opcap: admin only).
	f.completerDenied = true
	_, st, _ := completerServerApp(t, f, localDir)
	st.load()
	if _, err := os.Stat(localDir); err != nil {
		t.Fatalf("the local directory was touched although the import failed: %v", err)
	}
	if _, err := os.Stat(localDir + ".imported"); !os.IsNotExist(err) {
		t.Fatal("the local directory was renamed although the import failed")
	}
}

// TestCompleterPanelTextSaysServer: the page no longer claims the history is a
// local file. (The «仅本机» sentence is gone.)
func TestCompleterPanelTextSaysServer(t *testing.T) {
	a := completerTestApp(t)
	tt := ui.NewTester(a.completerPanelView, 760, 800)
	if tt.HasText("历史保存在 ~/.hufu-ssh/complete/，仅本机；删除文件即清空全部记录。") {
		t.Fatalf("the panel still claims the history is a local file: %v", tt.Texts())
	}
	for _, want := range []string{
		"历史保存在服务端（completer_record_add 追加，completer_records_get 读取）；窗口只显示与操作，不再写本机文件。",
		"来自服务端的历史记录，零预置；Ctrl+1…8 或点击接受，回车永远交给 shell",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the panel is missing %q: %v", want, tt.Texts())
		}
	}
}
