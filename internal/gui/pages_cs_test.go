package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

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

// TestOverviewPageShowsTheCurrentServerAndEveryServer: the 总览 page names the
// server the window is talking to, lists the others one row each, and opens a
// row's own panel under it with the way to make it current (MEMORY #2).
func TestOverviewPageShowsTheCurrentServerAndEveryServer(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec, capApprove)
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.activePage = pageOverview
	tt := ui.NewTester(a.view, 1100, 800)

	for _, want := range []string{"当前服务端", "全部服务端", "本机内嵌", "10.0.0.5:7443"} {
		if !tt.HasText(want) {
			t.Fatalf("overview missing %q: %v", want, tt.Texts())
		}
	}
	if !tt.HasText("主机 2 台 · 待审批 0 条") {
		t.Fatalf("the summary does not count this server's hosts: %v", tt.Texts())
	}

	// The row is clicked: its panel opens under it, not somewhere else.
	if err := tt.Click("10.0.0.5:7443"); err != nil {
		t.Fatalf("clicking the server row: %v", err)
	}
	if a.overviewOpen != remote.ID {
		t.Fatalf("overviewOpen = %q, want %q", a.overviewOpen, remote.ID)
	}
	for _, want := range []string{"10.0.0.5:7443", "设为当前服务端"} {
		if !tt.HasText(want) {
			t.Fatalf("the open row's panel is missing %q: %v", want, tt.Texts())
		}
	}
	// One row open at a time: opening the other closes this one.
	a.overviewOpen = local.ID
	tt.Frame()
	if !tt.HasText("本机 IPC 端点") {
		t.Fatalf("the embedded server's panel did not open: %v", tt.Texts())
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
	for _, id := range []string{pageServers, pageOps, pagePolicy, pageActivity, pageCopilot, pageOverview, pageInbox, pageMonitor} {
		if a.pageAllowed(id) {
			t.Fatalf("%s must not be allowed without read", id)
		}
		a.openPage(id)
		if a.pageOpen(id) {
			t.Fatalf("%s opened a tab without read: pages=%v", id, a.pages)
		}
	}
	for _, id := range []string{pageSettings, pageCompleter, pageHelp} {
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
