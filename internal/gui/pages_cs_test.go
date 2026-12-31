package gui

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// pairedServer is a paired server entry carrying the given capabilities.
func pairedServer(caps ...serverauth.Cap) serverEntry {
	return serverEntry{
		ID:   "tls:10.0.0.5:7443",
		Name: "10.0.0.5:7443",
		Addr: "10.0.0.5:7443",
		Kind: "tls",
		Caps: capStrings(caps),
		conn: &placeholderConn{state: ConnConnected},
	}
}

// withCurrentServer makes e the current server of a ready window.
func withCurrentServer(a *App, e serverEntry) *App {
	a.servers = []serverEntry{e}
	a.curServer = e.ID
	return a
}

// TestServerPageListsServersAndOpensRowUnderIt: the 服务端 page names itself
// and what it is for, lists every server one row each (state in a word, 当前
// on the one in front), and opens a row's own panel right under it with the
// details and the ways to make it current or unpair it (MEMORY #2).
func TestServerPageListsServersAndOpensRowUnderIt(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec, capApprove)
	remote.ServerID = "srv-abc"
	remote.DeviceID = "d-7f3a"
	remote.DeviceName = "alice-laptop"
	remote.PairedAt = time.Date(2027, 1, 2, 12, 30, 0, 0, time.UTC)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.activePage = pageServer
	tt := ui.NewTester(a.view, 1100, 800)

	for _, want := range []string{
		"服务端",
		"这台窗口连接的 hufu-ssh 服务端；切换会换掉页面与标签的数据",
		"添加服务端…", "本机内嵌", "10.0.0.5:7443", "当前",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the 服务端 page is missing %q: %v", want, tt.Texts())
		}
	}
	// The built-in server is one row of the same list, so the header no longer
	// offers a separate 「使用本机内嵌」 button: it is the first row, chosen like
	// every other row (设为当前服务端).
	if tt.HasText("使用本机内嵌") {
		t.Fatalf("the header still offers 使用本机内嵌 although the built-in server is a row: %v", tt.Texts())
	}
	// A closed row shows no details: the panel is only under an open row.
	if tt.HasText("服务端 ID") {
		t.Fatalf("a closed row drew its panel: %v", tt.Texts())
	}

	// The row is clicked: its panel opens under it, not somewhere else.
	if err := tt.Click("10.0.0.5:7443"); err != nil {
		t.Fatalf("clicking the server row: %v", err)
	}
	if a.srvOpen != remote.ID {
		t.Fatalf("srvOpen = %q, want %q", a.srvOpen, remote.ID)
	}
	for _, want := range []string{
		"地址", "类型", "TLS 远端", "服务端 ID", "srv-abc", "设备", "alice-laptop · d-7f3a",
		"配对时间", "本设备权能", "read / exec / approve", "待审批",
		"设为当前服务端", "解除配对",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the open row's panel is missing %q: %v", want, tt.Texts())
		}
	}
	// The row under it opened: making it current goes through selectServer.
	if err := tt.Click("设为当前服务端"); err != nil {
		t.Fatalf("clicking 设为当前服务端: %v", err)
	}
	if a.curServer != remote.ID {
		t.Fatalf("curServer = %q, want %q", a.curServer, remote.ID)
	}

	// One row open at a time: opening the other closes this one.
	a.srvOpen = local.ID
	tt.Frame()
	if !tt.HasText("本机 IPC 端点") {
		t.Fatalf("the embedded server's panel did not open: %v", tt.Texts())
	}
	if tt.HasText("srv-abc") {
		t.Fatalf("two rows open at once: %v", tt.Texts())
	}
	// The embedded server is not paired with anything: no 解除配对 on it.
	if tt.HasText("解除配对") {
		t.Fatalf("the embedded server offered 解除配对: %v", tt.Texts())
	}
}

// TestServerPageIsTheEntranceWithNoServer: the 服务端 page is client-local, so
// it opens with no server at all, offline, and with the vault locked — it is
// the one entrance to a server (connstate.go: pageClientLocal).
func TestServerPageIsTheEntranceWithNoServer(t *testing.T) {
	setLanguage("zh")
	if !pageClientLocal(pageServer) {
		t.Fatal("the 服务端 page manages servers.json and must be client-local")
	}
	for _, st := range allStates() {
		if ok, note := pageUsable(pageServer, st); !ok || note != "" {
			t.Fatalf("pageServer in state %d: ok=%v note=%q, want it open with no note", st, ok, note)
		}
	}
	a := readyApp()
	a.servers = []serverEntry{}
	if !a.pageAllowed(pageServer) {
		t.Fatal("the 服务端 page is not allowed with no server")
	}
	a.openPage(pageServer)
	if a.activePage != pageServer || !a.pageOpen(pageServer) {
		t.Fatalf("the 服务端 page did not open with no server: active=%q pages=%v", a.activePage, a.pages)
	}
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"服务端", "使用本机内嵌", "添加服务端…"} {
		if !tt.HasText(want) {
			t.Fatalf("the empty 服务端 page is missing %q: %v", want, tt.Texts())
		}
	}
	// The page's own empty-state sentence names only 添加服务端…: the built-in
	// server is always a row of the list (loadServers puts it first), so the
	// only way to add a server is pairing one. (The band above still offers
	// 使用本机内嵌 for this emptied, defensive registry.)
	if !tt.HasText("这台窗口还没有服务端：点上面的「添加服务端…」配对一台。") {
		t.Fatalf("the empty-state sentence of the 服务端 page is missing: %v", tt.Texts())
	}
	// A server that is offline or locked does not close it either.
	b := readyApp()
	e := pairedServer(capRead)
	e.conn = &placeholderConn{state: ConnOffline, reason: "connection refused"}
	withCurrentServer(b, e)
	b.openPage(pageServer)
	if b.activePage != pageServer || !b.pageOpen(pageServer) {
		t.Fatalf("the 服务端 page did not open with an offline server: active=%q pages=%v", b.activePage, b.pages)
	}
}

// TestServerPagePairFormPairsUnderTheButtons: 添加服务端… unfolds the pairing
// form right under the header row (MEMORY #1), an empty or refused pairing
// writes the error into the form, and a successful one reads servers.json
// again, switches to the new server and folds the form up with a note.
func TestServerPagePairFormPairsUnderTheButtons(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a := readyApp(demoHosts...)
	a.activePage = pageServer
	tt := ui.NewTester(a.view, 1100, 800)

	if err := tt.Click("添加服务端…"); err != nil {
		t.Fatalf("clicking 添加服务端…: %v", err)
	}
	tt.Frame()
	if !a.srvAdd {
		t.Fatal("添加服务端… did not open the pairing form")
	}
	for _, want := range []string{"配对", "取消"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the pairing form is missing %q: %v", want, tt.Texts())
		}
	}

	// An empty URL is refused in the form itself, with the form still open.
	if err := tt.Click("配对"); err != nil {
		t.Fatalf("clicking 配对 with an empty URL: %v", err)
	}
	tt.Frame()
	if !a.srvNoteErr || !tt.HasText("先粘贴服务端给的配对链接") {
		t.Fatalf("an empty pairing URL left no note in the form: err=%v note=%q texts=%v", a.srvNoteErr, a.srvNote, tt.Texts())
	}

	// A server that refuses says so in the form's own words, form still open.
	a.srvURL = "hufu-pair://10.0.0.9:7443#ABC"
	a.srvPair = func(dir, rawURL, deviceName string, now time.Time) (pairing.Server, error) {
		return pairing.Server{}, &pairing.Error{Code: proto.ErrAuth, Message: "pairing secret is not valid or has expired"}
	}
	tt.Frame()
	if err := tt.Click("配对"); err != nil {
		t.Fatalf("clicking 配对: %v", err)
	}
	waitUntil(t, "the refusal to land in the form", func() bool { return !a.srvPairing && a.srvNoteErr })
	tt.Frame()
	if !a.srvAdd {
		t.Fatal("a refused pairing folded the form away")
	}
	if !tt.HasText("pairing secret is not valid or has expired") {
		t.Fatalf("the server's refusal is not in the form: %v", tt.Texts())
	}

	// A pairing that succeeds writes servers.json, reloads the list, switches
	// to the new server, folds the form up and says so.
	_, key, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	ident, err := serverauth.NewIdentity(key, "srv-9", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const addr = "127.0.0.1:1" // nothing listens there: the switch dials and fails fast
	a.srvName = "alice-laptop"
	a.srvPair = func(dir, rawURL, deviceName string, now time.Time) (pairing.Server, error) {
		srv := pairing.Server{
			Addr: addr, Pin: ident.Fingerprint(), ServerID: "srv-9",
			DeviceID: "d-9", DeviceName: deviceName, Kind: "cli",
			Caps: []string{string(capRead), string(capExec)},
		}
		if err := pairing.UpsertServer(dir, srv); err != nil {
			return pairing.Server{}, err
		}
		return srv, nil
	}
	tt.Frame()
	if err := tt.Click("配对"); err != nil {
		t.Fatalf("clicking 配对: %v", err)
	}
	waitUntil(t, "the new server to be current", func() bool { return !a.srvPairing && a.curServer == "srv:srv-9" })
	if a.srvAdd {
		t.Fatal("a successful pairing left the form open")
	}
	if a.srvURL != "" || a.srvName != "" {
		t.Fatalf("the form kept its fields after pairing: url=%q name=%q", a.srvURL, a.srvName)
	}
	if a.srvNoteErr || !strings.Contains(a.srvNote, "已配对并切换到") {
		t.Fatalf("the success note = %q (err=%v)", a.srvNote, a.srvNoteErr)
	}
	i := a.serverIndex("srv:srv-9")
	if i < 0 {
		t.Fatalf("the paired server is not in the list: %v", a.servers)
	}
	if a.activePage != pageServer {
		t.Fatalf("switching from the 服务端 page left it: active=%q", a.activePage)
	}
	t.Cleanup(func() {
		if rc, ok := a.servers[i].conn.(*serverClient); ok {
			rc.resetRetry()
			rc.Close()
		}
	})
	tt.Frame()
	if !tt.HasText("已配对并切换到") || !tt.HasText(addr) {
		t.Fatalf("the page does not show the pairing result: %v", tt.Texts())
	}
}

// TestServerPageUnpairAsksTwice: 解除配对 is a danger action that asks once
// more in place; the second click drops the entry from servers.json and the
// list reads again.
func TestServerPageUnpairAsksTwice(t *testing.T) {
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
	remoteID := serverKey(srv)
	if a.serverIndex(remoteID) < 0 {
		t.Fatalf("loadServers did not read the paired server: %v", a.servers)
	}
	a.curServer = remoteID
	a.activePage = pageServer
	a.srvOpen = remoteID
	tt := ui.NewTester(a.view, 1100, 800)
	tt.Frame()

	if err := tt.Click("解除配对"); err != nil {
		t.Fatalf("clicking 解除配对: %v", err)
	}
	tt.Frame()
	if a.srvUnpair != remoteID {
		t.Fatalf("the first click did not arm the confirmation: srvUnpair=%q", a.srvUnpair)
	}
	if _, ok := tt.Find("确认解除配对"); !ok {
		t.Fatalf("the second click was not offered in place: %v", tt.Texts())
	}
	if a.serverIndex(remoteID) < 0 {
		t.Fatal("the first click already dropped the server")
	}

	if err := tt.Click("确认解除配对"); err != nil {
		t.Fatalf("clicking 确认解除配对: %v", err)
	}
	if a.serverIndex(remoteID) >= 0 {
		t.Fatalf("the server is still listed after unpairing: %v", a.servers)
	}
	sf, err := pairing.LoadServers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Servers) != 0 {
		t.Fatalf("servers.json still holds the unpaired server: %+v", sf.Servers)
	}
	if a.srvUnpair != "" || a.srvOpen == remoteID {
		t.Fatalf("the unpairing left stale page state: unpair=%q open=%q", a.srvUnpair, a.srvOpen)
	}
	// The list fell back to the embedded server, which is now in front.
	if a.curServer != localServerID {
		t.Fatalf("curServer after unpairing = %q, want the embedded server", a.curServer)
	}
	tt.Frame()
	if !tt.HasText("已解除配对：") {
		t.Fatalf("the page did not say what it did: %v", tt.Texts())
	}
}

// TestServerPickerMenu: the logo's server menu opens with what this window
// holds on the current server as two information rows (no click does
// anything), then one row per server, then the way into the 服务端 page: 管理
// 打开页面，添加展开配对表单。
func TestServerPickerMenu(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	remote.Name = "ops-prod"
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	tt := ui.NewTester(a.view, 1100, 700)

	if err := tt.Click("切换服务端：本机内嵌"); err != nil {
		t.Fatalf("opening the server picker: %v", err)
	}
	tt.Frame()
	items := tt.Menu()
	for _, want := range []string{
		"本设备权能：read / exec / session / forward / approve / audit / admin",
		"连接：已连接 · 主机 2 台 · 待审批 0",
		"已连接 · 本机内嵌",
		"已连接 · ops-prod",
		"管理服务端…", "添加服务端…",
	} {
		found := false
		for _, it := range items {
			if it == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("the server menu is missing %q: %v", want, items)
		}
	}
	// The two information rows are disabled: choosing one is refused.
	// 管理服务端… opens the 服务端 page.
	if err := tt.ChooseMenuItem(tr("管理服务端…")); err != nil {
		t.Fatalf("choosing 管理服务端…: %v", err)
	}
	tt.Frame()
	if a.activePage != pageServer || !a.pageOpen(pageServer) {
		t.Fatalf("管理服务端… did not open the 服务端 page: active=%q pages=%v", a.activePage, a.pages)
	}
	if a.srvAdd {
		t.Fatal("管理服务端… unfolded the pairing form")
	}

	// One row per server switches: 已连接 · ops-prod makes the remote current;
	// the embedded server is one row of the same list, so 已连接 · 本机内嵌
	// brings it back — there is no separate 使用本机内嵌 item any more.
	if err := tt.Click("切换服务端：本机内嵌"); err != nil {
		t.Fatalf("reopening the server picker: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("已连接 · ops-prod"); err != nil {
		t.Fatalf("choosing the remote server: %v", err)
	}
	if a.curServer != remote.ID {
		t.Fatalf("curServer = %q, want %q", a.curServer, remote.ID)
	}
	a.activePage = ""
	tt.Frame()
	if err := tt.Click("切换服务端：ops-prod"); err != nil {
		t.Fatalf("opening the server picker on the remote: %v", err)
	}
	tt.Frame()
	for _, it := range tt.Menu() {
		if it == tr("使用本机内嵌") {
			t.Fatalf("the server menu still offers 使用本机内嵌: %v", tt.Menu())
		}
	}
	if err := tt.ChooseMenuItem("已连接 · 本机内嵌"); err != nil {
		t.Fatalf("choosing the embedded server's row: %v", err)
	}
	if a.curServer != localServerID {
		t.Fatalf("choosing 已连接 · 本机内嵌 left curServer = %q", a.curServer)
	}

	// 添加服务端… opens the page with the pairing form already unfolded.
	a.activePage = ""
	a.closePage(pageServer)
	tt.Frame()
	if err := tt.Click("切换服务端：本机内嵌"); err != nil {
		t.Fatalf("reopening the server picker: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(tr("添加服务端…")); err != nil {
		t.Fatalf("choosing 添加服务端…: %v", err)
	}
	tt.Frame()
	if a.activePage != pageServer || !a.srvAdd {
		t.Fatalf("添加服务端… did not open the page with its form: active=%q srvAdd=%v", a.activePage, a.srvAdd)
	}

	// The two information rows are information, not actions: choosing one is
	// refused (it is a disabled item).
	if err := tt.Click("切换服务端：本机内嵌"); err != nil {
		t.Fatalf("reopening the server picker: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("本设备权能：read / exec / session / forward / approve / audit / admin"); err == nil {
		t.Fatal("the capabilities row was a clickable item")
	}
	if err := tt.ChooseMenuItem("连接：已连接 · 主机 2 台 · 待审批 0"); err == nil {
		t.Fatal("the connection row was a clickable item")
	}
}

// TestInboxRowOpensItsAnswersUnderIt: an approval is one row; a click opens
// the whole command and the three answers right under that row, and answering
// takes the approval off the list (the same a.decide the popup uses).
func TestInboxRowOpensItsAnswersUnderIt(t *testing.T) {
	a := readyApp(demoHosts...)
	a.mu.Lock()
	a.pending = []proto.Approval{
		{ID: "ap-1", Op: proto.OpExec, Host: "prod", Command: "systemctl restart nginx",
			Reason: "命令命中审阅规则", Source: proto.SourceAI, TimeoutS: 120},
		{ID: "ap-2", Op: proto.OpExec, Host: "staging", Command: "rm -f /tmp/x",
			Reason: "危险命令", Source: proto.SourceCLI, TimeoutS: 120},
	}
	a.mu.Unlock()
	a.activePage = pageInbox
	// The approvals came in on the local server's connection, which answers
	// them (the answer travels on that connection off the main thread).
	a.servers = []serverEntry{{ID: localServerID, Name: tr("本机内嵌"), Kind: "local",
		conn: &decisionRecorder{placeholderConn: placeholderConn{state: ConnConnected},
			owns: map[string]bool{"ap-1": true, "ap-2": true}}}}
	a.curServer = localServerID
	tt := ui.NewTester(a.view, 1100, 800)

	if !tt.HasText("审批收件箱 · 2") {
		t.Fatalf("the inbox does not count the waiting approvals: %v", tt.Texts())
	}
	if tt.HasText("systemctl restart nginx") {
		t.Fatalf("the command leaked into the list without opening the row: %v", tt.Texts())
	}

	// Click the row: the panel and its answers appear under it.
	if err := tt.Click("prod · 执行命令"); err != nil {
		t.Fatalf("clicking the approval row: %v", err)
	}
	if a.inboxOpen != "ap-1" {
		t.Fatalf("inboxOpen = %q, want ap-1", a.inboxOpen)
	}
	for _, want := range []string{"systemctl restart nginx", "为什么需要审批", "命令命中审阅规则", "批准", "拒绝", "只做预检"} {
		if !tt.HasText(want) {
			t.Fatalf("the open row's panel is missing %q: %v", want, tt.Texts())
		}
	}
	// Only one row is open: the second row's command is not on screen.
	if tt.HasText("rm -f /tmp/x") {
		t.Fatalf("two rows open at once: %v", tt.Texts())
	}

	// Answering goes through a.decide and drops the approval.
	if err := tt.Click("批准"); err != nil {
		t.Fatalf("clicking 批准: %v", err)
	}
	waitGone(t, "the approval to leave the list", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.pending) == 1
	})
	a.mu.Lock()
	left := len(a.pending)
	first := a.pending[0].ID
	a.mu.Unlock()
	if left != 1 {
		t.Fatalf("pending after answering = %d, want 1", left)
	}
	if first != "ap-2" {
		t.Fatalf("the wrong approval left: %s", first)
	}
	tt.Frame()
	if !tt.HasText("审批收件箱 · 1") {
		t.Fatalf("the inbox did not re-count after the answer: %v", tt.Texts())
	}
}

// TestInboxSaysWhenNothingIsWaiting: an empty inbox is a sentence, not a blank
// page.
func TestInboxSaysWhenNothingIsWaiting(t *testing.T) {
	a := readyApp(demoHosts...)
	a.activePage = pageInbox
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("没有等待回答的审批。") {
		t.Fatalf("an empty inbox drew nothing: %v", tt.Texts())
	}
}

// TestMonitorPageListsHostsAndSaysTheNumbersAreMissing: the cross-host page
// lists this server's hosts and says plainly that the samples are not wired
// yet — it does not invent numbers.
func TestMonitorPageListsHostsAndSaysTheNumbersAreMissing(t *testing.T) {
	a := readyApp(demoHosts...)
	a.activePage = pageMonitor
	tt := ui.NewTester(a.view, 1100, 800)
	for _, want := range []string{"监控", "跨主机采样要服务端的常驻采集（尚未接入）", "CPU%", "prod", "staging", "未采集"} {
		if !tt.HasText(want) {
			t.Fatalf("monitor page missing %q: %v", want, tt.Texts())
		}
	}
}

// TestMissingReadCapHidesTheServerPages: a device without read opens none of
// the server-backed pages — no tab appears for a page that could only refuse.
// The client-local pages stay.
func TestMissingReadCapHidesTheServerPages(t *testing.T) {
	a := readyApp(demoHosts...)
	withCurrentServer(a, pairedServer(capExec))
	for _, id := range []string{pageServers, pageOps, pagePolicy, pageActivity, pageCopilot, pageInbox, pageMonitor} {
		if a.pageAllowed(id) {
			t.Fatalf("%s must not be allowed without read", id)
		}
		a.openPage(id)
		if a.pageOpen(id) {
			t.Fatalf("%s opened a tab without read: pages=%v", id, a.pages)
		}
	}
	for _, id := range []string{pageSettings, pageServer, pageCompleter, pageHelp} {
		if !a.pageAllowed(id) {
			t.Fatalf("%s is client-local and must always be allowed", id)
		}
	}
	if len(a.pages) != 0 {
		t.Fatalf("forbidden pages left tabs behind: %v", a.pages)
	}
}

// open without audit and say what is missing — not an empty list. The Copilot
// page is this window's own engine and transcripts (W8 UI-3), so it is not
// gated on the server's audit capability.
func TestMissingAuditCapNamesTheCapability(t *testing.T) {
	a := readyApp(demoHosts...)
	withCurrentServer(a, pairedServer(capRead, capExec))
	a.openPage(pageActivity)
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("本设备未授予 audit 权能：审计记录读不了。") {
		t.Fatalf("the audit page without audit: %v", tt.Texts())
	}
	// The Copilot page opens: it reads nothing from the server.
	a.openPage(pageCopilot)
	tt.Frame()
	if tt.HasText("本设备未授予 audit 权能") {
		t.Fatalf("the Copilot page was gated on the server audit capability: %v", tt.Texts())
	}
}

// TestMissingApproveCapHidesTheBellAndInboxSaysWhy: the pending count is the
// approval bell, so a device that may not answer shows none; the inbox page
// names the capability.
func TestMissingApproveCapHidesTheBellAndInboxSaysWhy(t *testing.T) {
	a := readyApp(demoHosts...)
	e := pairedServer(capRead, capAudit)
	e.conn = &placeholderConn{state: ConnConnected, pending: 3}
	withCurrentServer(a, e)
	countShown := func(tt *ui.Tester) bool {
		for _, s := range tt.Texts() {
			if s == "3" {
				return true
			}
		}
		return false
	}
	tt := ui.NewTester(a.view, 1000, 700)
	if countShown(tt) {
		t.Fatalf("the pending count showed without the approve capability: %v", tt.Texts())
	}
	// Positive control: with approve the same count is the bell.
	b := readyApp(demoHosts...)
	eb := pairedServer(capRead, capApprove)
	eb.conn = &placeholderConn{state: ConnConnected, pending: 3}
	withCurrentServer(b, eb)
	if !countShown(ui.NewTester(b.view, 1000, 700)) {
		t.Fatalf("the pending count did not show with approve: %v", b.pending)
	}
	a.openPage(pageInbox)
	tt.Frame()
	if !tt.HasText("本设备未授予 approve 权能：不能作答审批。") {
		t.Fatalf("the inbox did not name the missing capability: %v", tt.Texts())
	}
}

// TestInboxIsNotAClientLocalPage: the inbox needs the server, so the state
// table must gate it (reviewer-1 #468).
func TestInboxIsNotAClientLocalPage(t *testing.T) {
	setLanguage("zh")
	if pageClientLocal(pageInbox) {
		t.Fatal("the inbox is a server-backed page")
	}
	if ok, note := pageUsable(pageInbox, ConnNoServer); ok || note == "" {
		t.Fatalf("inbox in ConnNoServer: ok=%v note=%q", ok, note)
	}
}

// TestCapsSummaryTellsTheTruth: the overview says which capabilities the
// device carries, or that they are not known yet.
func TestCapsSummaryTellsTheTruth(t *testing.T) {
	a := readyApp()
	withCurrentServer(a, pairedServer(capRead, capExec))
	if got := a.capsSummary(); got != "本设备权能：read / exec" {
		t.Fatalf("capsSummary = %q", got)
	}
	if !a.hasCap(capExec) || a.hasCap(capAdmin) {
		t.Fatalf("hasCap disagrees with the caps: exec=%v admin=%v", a.hasCap(capExec), a.hasCap(capAdmin))
	}
	b := readyApp()
	withCurrentServer(b, pairedServer()) // no caps recorded yet
	if got := b.capsSummary(); got != "权能未知（等服务端握手）" {
		t.Fatalf("unknown caps must say so: %q", got)
	}
	if !b.hasCap(capAdmin) {
		t.Fatal("unknown caps must not degrade anything yet")
	}
}

// TestServerListReadErrorShowsInTheBand: when servers.json cannot be read the
// window falls back to the embedded server (it stays usable), and it says so
// in the band instead of losing the paired servers silently.
func TestServerListReadErrorShowsInTheBand(t *testing.T) {
	a := readyApp(demoHosts...)
	a.serversErr = "/home/alice/.hufu-ssh/servers.json: unexpected end of JSON input"
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"服务端列表读取失败", "unexpected end of JSON input"} {
		if !tt.HasText(want) {
			t.Fatalf("the band does not carry the read error (%q missing): %v", want, tt.Texts())
		}
	}
}

// TestReconnectIsNotOfferedForALockedVault: a locked vault is a live
// connection — the server answers, it only refuses writes — so dialing again
// would change nothing (connectRemote returns on ConnLocked too). 重连 must not
// be drawn for it: the band offers 解锁 instead, and a button that does nothing
// is worse than no button (MEMORY #8).
func TestReconnectIsNotOfferedForALockedVault(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConnFor("srv:x", "a:1")
	rc.set(ConnLocked, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", false)
	a.servers = []serverEntry{{ID: "srv:x", Name: "a:1", Addr: "a:1", Kind: "tls", conn: rc}}
	a.curServer = "srv:x"
	if a.canReconnect() {
		t.Fatal("canReconnect() is true for a locked vault: 重连 would be a dead button")
	}
	if a.canReconnectEntry(a.servers[0]) {
		t.Fatal("canReconnectEntry() is true for a locked vault")
	}
	a.activePage = pageServer
	tt := ui.NewTester(a.view, 1100, 800)
	if _, ok := tt.Find("重连"); ok {
		t.Fatalf("重连 is drawn for a locked vault: %v", tt.Texts())
	}
	// Positive control: an offline server does offer it.
	rc.set(ConnOffline, "dial tcp a:1: connection refused", capStrings([]serverauth.Cap{capRead}), "0.4.0", false)
	tt.Frame()
	if _, ok := tt.Find("重连"); !ok {
		t.Fatalf("an offline server offers no 重连: %v", tt.Texts())
	}
}

// TestServerPageReconnectsANonCurrentRow: the open row of a server that is not
// in front offers 重连 too (the brief's [设为当前服务端][重连][解除配对]); the
// click dials that server again through a.connectRemote(e), so a human does not
// have to switch to it first — which would swap every page and tab — just to
// retry the dial.
func TestServerPageReconnectsANonCurrentRow(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	rc := newRemoteConnFor("tls:127.0.0.1:1", "127.0.0.1:1")
	rc.set(ConnOffline, "dial failed", capStrings([]serverauth.Cap{capRead}), "0.4.0", false)
	remote := serverEntry{
		ID: "tls:127.0.0.1:1", Name: "127.0.0.1:1", Addr: "127.0.0.1:1", Kind: "tls", conn: rc,
	}
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.activePage = pageServer
	a.srvOpen = remote.ID
	t.Cleanup(func() { rc.resetRetry(); rc.Close() })
	tt := ui.NewTester(a.view, 1100, 800)

	if _, ok := tt.Find("重连"); !ok {
		t.Fatalf("the open row of an offline, non-current server offers no 重连: %v", tt.Texts())
	}
	if err := tt.Click("重连"); err != nil {
		t.Fatalf("clicking 重连: %v", err)
	}
	waitUntil(t, "the redial of the row's server to be attempted", func() bool {
		st, reason := rc.State(), rc.Reason()
		return st != ConnOffline || reason != "dial failed"
	})
	if a.curServer != local.ID {
		t.Fatalf("重连 in a non-current row switched the current server to %q", a.curServer)
	}
}

// TestUnpairingClosesTheDroppedConnection: 解除配对 closes the *serverClient it
// drops. Left open, the old session and its event reader would stay alive and
// the unpaired server's approvals would still reach this window.
func TestUnpairingClosesTheDroppedConnection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, err := appdir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	srv := pairing.Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1", PairedAt: time.Now().UTC()}
	if err := pairing.UpsertServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	a := readyApp(demoHosts...)
	a.loadServers()
	id := serverKey(srv)
	i := a.serverIndex(id)
	if i < 0 {
		t.Fatalf("loadServers did not read the paired server: %v", a.servers)
	}
	rc, ok := a.servers[i].conn.(*serverClient)
	if !ok {
		t.Fatalf("a paired server's conn = %T, want *serverClient", a.servers[i].conn)
	}
	a.curServer = id
	a.activePage = pageServer
	a.unpairServer(a.servers[i])

	rc.mu.Lock()
	closed := rc.closed
	rc.mu.Unlock()
	if !closed {
		t.Fatal("解除配对 dropped the connection without closing it (rc.closed is false)")
	}
	if a.serverIndex(id) >= 0 {
		t.Fatalf("the server is still listed after unpairing: %v", a.servers)
	}
}

// TestLoadServersRepairedServerGetsAFreshConnection: a server paired again at
// the same address (new DeviceID / PairedAt, new device key) does not inherit
// the old connection — the old session still holds the old device identity.
// A server whose pairing record did not change keeps its connection, so a
// reload does not drop the server in front.
func TestLoadServersRepairedServerGetsAFreshConnection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, err := appdir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	srv := pairing.Server{Addr: "10.0.0.5:7443", Pin: "SHA256:aaa", DeviceID: "d-1", PairedAt: t0}
	if err := pairing.UpsertServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	a := readyApp(demoHosts...)
	a.loadServers()
	i := a.serverIndex(serverKey(srv))
	if i < 0 {
		t.Fatalf("loadServers did not read the paired server: %v", a.servers)
	}
	c1 := a.servers[i].conn

	// The same address, paired again: a new device id and a new pairing time.
	srv.DeviceID = "d-2"
	srv.PairedAt = t0.Add(time.Minute)
	if err := pairing.UpsertServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	a.loadServers()
	j := a.serverIndex(serverKey(srv))
	if j < 0 {
		t.Fatalf("loadServers lost the re-paired server: %v", a.servers)
	}
	c2 := a.servers[j].conn
	if c1 == c2 {
		t.Fatal("a re-paired server kept the old connection: the old session still holds the old device identity")
	}
	// An unchanged record keeps its connection across a reload.
	a.loadServers()
	if c3 := a.servers[a.serverIndex(serverKey(srv))].conn; c3 != c2 {
		t.Fatal("an unchanged server was redialed on reload")
	}
}

// TestLoadServersAlwaysListsTheBuiltInServerFirst: the embedded server is the
// registry's first entry whether or not this device has paired a remote one —
// it is the built-in server of the same list, not a fallback that disappears
// as soon as a remote server exists (servers_store.go: loadServers). A reload
// keeps its connection.
func TestLoadServersAlwaysListsTheBuiltInServerFirst(t *testing.T) {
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
	if len(a.servers) != 2 {
		t.Fatalf("registry = %d entries, want the built-in server plus the paired one: %v", len(a.servers), a.servers)
	}
	if a.servers[0].ID != localServerID || a.servers[0].Name != tr("本机内嵌") || a.servers[0].Kind != "local" {
		t.Fatalf("first entry = %+v, want the built-in server", a.servers[0])
	}
	if a.servers[1].ID != serverKey(srv) {
		t.Fatalf("second entry = %q, want the paired server %q", a.servers[1].ID, serverKey(srv))
	}
	// A window that has not chosen another server yet is on the built-in one.
	if a.curServer != localServerID {
		t.Fatalf("curServer = %q, want the built-in server", a.curServer)
	}
	// A reload keeps the built-in entry's connection: same id, no re-dial.
	c1 := a.servers[0].conn
	a.loadServers()
	if c2 := a.servers[a.serverIndex(localServerID)].conn; c2 != c1 {
		t.Fatal("a reload dropped the built-in server's connection")
	}
}

// TestServerPageLangCoversEveryTrInSource: every tr("...") literal in
// serverpage.go and serverpicker.go has an English entry, so a new string
// cannot ship without one.
func TestServerPageLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	total := 0
	for _, name := range []string{"serverpage.go", "serverpicker.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		keys := re.FindAllStringSubmatch(string(src), -1)
		if len(keys) == 0 {
			t.Fatalf("no tr() literal found in %s; the scan is broken", name)
		}
		total += len(keys)
		for _, m := range keys {
			if enCatalog[m[1]] == "" {
				t.Errorf("%s: missing English text for tr(%q)", name, m[1])
			}
		}
	}
	if total < 30 {
		t.Fatalf("only %d tr() literals scanned across serverpage.go and serverpicker.go; the scan is broken", total)
	}
}
