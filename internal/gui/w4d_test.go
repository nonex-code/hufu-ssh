package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// TestPagesOpenFromTheNewTabMenuNotTheMenuRow: the page buttons left the menu
// row (design #109 D2: that row is the window's title bar). A page is opened
// from the new-tab menu's 页面 submenu, and it still becomes a tab of the main
// window.
func TestPagesOpenFromTheNewTabMenuNotTheMenuRow(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	for _, gone := range []string{"审计", "命令补全", "脚本库", "命令策略"} {
		for _, txt := range tt.Texts() {
			if txt == gone {
				t.Fatalf("%q is still a button on the menu row: %v", gone, tt.Texts())
			}
		}
	}
	if err := tt.Click(tr("新建标签")); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(tr("页面"), tr("审计")); err != nil {
		t.Fatalf("choose 页面 → 活动日志: %v", err)
	}
	if a.activePage != pageActivity || !a.pageOpen(pageActivity) {
		t.Fatalf("the audit page did not open as a tab: active=%q pages=%v", a.activePage, a.pages)
	}
}

// TestWorkspacePerServer: every server keeps its own place — the page in front,
// the row open in the overview — and the strip shows only the current server's
// sessions. Switching away and back lands where you left.
func TestWorkspacePerServer(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec) // placeholder conn: no dial in a test
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.tabs = []*terminalTab{{id: 1, host: "prod", forwardPane: newForwardPane()}}
	a.activeTab = 0
	a.openPage(pageActivity)
	a.overviewOpen = "row-1"

	// Switch to the remote server: its workspace is empty, its strip has none
	// of the embedded server's sessions.
	a.selectServer(remote.ID)
	if a.activePage != "" {
		t.Fatalf("a server never visited opened a page of its own: %q", a.activePage)
	}
	if a.activeTab != -1 {
		t.Fatalf("a server never visited took another server's tab: activeTab=%d", a.activeTab)
	}
	if got := a.visibleTabs(); len(got) != 0 {
		t.Fatalf("the remote server's strip shows the embedded server's tabs: %v", got)
	}
	if a.overviewOpen != "" {
		t.Fatalf("the overview row of the embedded server came along: %q", a.overviewOpen)
	}
	tt := ui.NewTester(a.view, 1000, 700)
	if tt.HasText("切换到 prod") {
		t.Fatalf("the other server's session tab is drawn on the strip: %v", tt.Texts())
	}

	// Back to the embedded server: the page, the tab and the open row are
	// where they were.
	a.selectServer(local.ID)
	if a.activePage != pageActivity {
		t.Fatalf("the page in front was not restored: %q", a.activePage)
	}
	if a.activeTab != 0 {
		t.Fatalf("the tab in front was not restored: %d", a.activeTab)
	}
	if a.overviewOpen != "row-1" {
		t.Fatalf("the open overview row was not restored: %q", a.overviewOpen)
	}
	tt.Frame()
	if !tt.HasText("切换到 prod") {
		t.Fatalf("the session tab did not come back on the strip: %v", tt.Texts())
	}
}

// TestAllTabsMenuNamesTheOtherServers: the sessions of the other servers stay
// open and are reachable from the all-tabs menu, named with their server; a
// jump switches the server as well.
func TestAllTabsMenuNamesTheOtherServers(t *testing.T) {
	a := readyApp(demoHosts...)
	local := a.localServerEntry()
	remote := pairedServer(capRead, capExec)
	remote.Name = "ops-prod"
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID
	a.tabs = []*terminalTab{
		{id: 1, host: "prod", forwardPane: newForwardPane(), serverID: local.ID},
		{id: 2, host: "web-01", forwardPane: newForwardPane(), serverID: remote.ID},
	}
	a.activeTab = 0
	if got := a.visibleTabs(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("visibleTabs = %v, want only the embedded server's tab", got)
	}
	a.jumpToTab(1)
	if a.curServer != remote.ID {
		t.Fatalf("jumpToTab did not switch to the tab's server: %q", a.curServer)
	}
	if a.activeTab != 1 {
		t.Fatalf("jumpToTab did not bring the tab forward: activeTab=%d", a.activeTab)
	}
	if a.activePage != "" {
		t.Fatalf("jumpToTab left a page in front: %q", a.activePage)
	}
}

// TestLockedBandOffersUnlockOnlyWithAdmin: a locked vault is unlocked from the
// band only by a device that carries admin; everybody else gets the sentence
// that says where the vault is unlocked, and no button.
func TestLockedBandOffersUnlockOnlyWithAdmin(t *testing.T) {
	locked := func(caps ...serverauth.Cap) *App {
		a := readyApp(demoHosts...)
		e := pairedServer(caps...)
		e.conn = &placeholderConn{state: ConnLocked}
		a.servers = []serverEntry{e}
		a.curServer = e.ID
		return a
	}
	withAdmin := locked(capRead, capAudit, capAdmin)
	tt := ui.NewTester(withAdmin.view, 1000, 700)
	if !tt.HasText("vault 已锁") || !tt.HasText("在服务端解锁") {
		t.Fatalf("a device with admin did not get the unlock button: %v", tt.Texts())
	}

	without := locked(capRead, capAudit)
	tw := ui.NewTester(without.view, 1000, 700)
	if tw.HasText("在服务端解锁") {
		t.Fatalf("a device without admin was offered the unlock button: %v", tw.Texts())
	}
	if !tw.HasText("服务端的 vault 已锁：只能读状态，写操作要等服务端解锁。") {
		t.Fatalf("the locked guidance is missing: %v", tw.Texts())
	}
}

// TestVaultLockAsksTheServer: 锁定服务端 vault is a plain request, so it goes
// out through the mux session and the band takes the locked state.
func TestVaultLockAsksTheServer(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", true)
	rc.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID

	var gotOp string
	prev := remoteDo
	remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
		gotOp = req.Op
		return proto.Response{OK: true}, nil
	}
	t.Cleanup(func() { remoteDo = prev })

	a.remoteLockVault()
	if gotOp != "vault_lock" {
		t.Fatalf("the request sent was %q, want vault_lock", gotOp)
	}
	if rc.State() != ConnLocked {
		t.Fatalf("state after vault_lock = %d, want ConnLocked", rc.State())
	}
	if a.unlockNote != "" {
		t.Fatalf("a successful vault_lock left a note: %q", a.unlockNote)
	}
}

// TestUnlockPromptOpensFromTheBand: 在服务端解锁 asks for the passphrase right
// under the sentence that says the vault is locked — one row, a masked field
// and the two buttons — and nothing is sent until 确认解锁.
func TestUnlockPromptOpensFromTheBand(t *testing.T) {
	a := readyApp(demoHosts...)
	e := pairedServer(capRead, capAudit, capAdmin)
	e.conn = &placeholderConn{state: ConnLocked}
	a.servers = []serverEntry{e}
	a.curServer = e.ID
	tt := ui.NewTester(a.view, 1000, 700)
	if tt.HasText("确认解锁") {
		t.Fatalf("the prompt is open before anyone asked for it: %v", tt.Texts())
	}
	if err := tt.Click("在服务端解锁"); err != nil {
		t.Fatalf("click 在服务端解锁: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"确认解锁", "取消"} {
		if !tt.HasText(want) {
			t.Fatalf("the unlock prompt is missing %q: %v", want, tt.Texts())
		}
	}
	if !a.unlockPrompt || a.unlockPass != "" {
		t.Fatalf("prompt=%v pass=%q, want an empty prompt", a.unlockPrompt, a.unlockPass)
	}
}

// TestUnlockSendsThePassphrase: 确认解锁 puts the passphrase on the connection
// through MuxSession.Unlock, clears the field at once, and the connection reads
// as connected again once the server says so.
func TestUnlockSendsThePassphrase(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnLocked, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", false)
	rc.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID

	var got string
	prev := remoteUnlockCall
	remoteUnlockCall = func(ctx context.Context, sess *ipc.MuxSession, passphrase string) (proto.Response, error) {
		got = passphrase
		return proto.Response{OK: true}, nil
	}
	t.Cleanup(func() { remoteUnlockCall = prev })
	// Unlocking subscribes the approvals topic again (W8 A1): the test gives
	// the subscription a seam instead of the zero-value session, so nothing
	// reaches the real MuxSession (whose maps a test never builds).
	ch := make(chan ipc.Event)
	prevSub, prevDo := remoteSubscribe, remoteDo
	remoteSubscribe = func(ctx context.Context, sess *ipc.MuxSession, ts []string) (*ipc.Subscription, error) {
		return &ipc.Subscription{Events: ch}, nil
	}
	remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
		return proto.Response{OK: true}, nil
	}
	t.Cleanup(func() {
		remoteSubscribe, remoteDo = prevSub, prevDo
		rc.mu.Lock()
		rc.closed = true
		rc.mu.Unlock()
		close(ch)
	})

	a.unlockPrompt = true
	a.unlockPass = "s3cret"
	a.remoteUnlock()
	if a.unlockPass != "" || a.unlockPrompt {
		t.Fatalf("the passphrase was kept: pass=%q prompt=%v", a.unlockPass, a.unlockPrompt)
	}
	waitUntil(t, "the vault to unlock", func() bool { return rc.State() == ConnConnected })
	if got != "s3cret" {
		t.Fatalf("the server was sent %q, want the typed passphrase", got)
	}
	if a.unlockNote != "" {
		t.Fatalf("a successful unlock left a note: %q", a.unlockNote)
	}
}

// TestUnlockRefusalIsNoted: a server that refuses (allow_remote_unlock off, a
// non-human device, a wrong passphrase) keeps the vault locked and its own
// words land in the band.
func TestUnlockRefusalIsNoted(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnLocked, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", false)
	rc.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	prev := remoteUnlockCall
	remoteUnlockCall = func(ctx context.Context, sess *ipc.MuxSession, passphrase string) (proto.Response, error) {
		return proto.Response{Error: &proto.Error{Code: proto.ErrBlocked, Message: "remote unlock is off"}}, nil
	}
	t.Cleanup(func() { remoteUnlockCall = prev })

	a.unlockPass = "wrong"
	a.remoteUnlock()
	waitUntil(t, "the refusal to be noted", func() bool { return a.unlockNote != "" })
	if !strings.Contains(a.unlockNote, proto.ErrBlocked) {
		t.Fatalf("the note does not carry the server's error code: %q", a.unlockNote)
	}
	if rc.State() != ConnLocked {
		t.Fatalf("a refused unlock changed the state to %d", rc.State())
	}
}

// TestUnlockWithNoPassphraseSendsNothing: an empty field says so and never puts
// an empty passphrase on the wire.
func TestUnlockWithNoPassphraseSendsNothing(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnLocked, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", false)
	rc.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	prev := remoteUnlockCall
	remoteUnlockCall = func(ctx context.Context, sess *ipc.MuxSession, passphrase string) (proto.Response, error) {
		t.Fatal("an empty passphrase must not be sent")
		return proto.Response{}, nil
	}
	t.Cleanup(func() { remoteUnlockCall = prev })

	a.unlockPrompt = true
	a.remoteUnlock()
	if a.unlockNote == "" {
		t.Fatal("an empty passphrase left no note")
	}
	if rc.State() != ConnLocked {
		t.Fatalf("state = %d, want ConnLocked", rc.State())
	}
}

// TestBackoffFor: 2s, 5s, then 15s for as long as the server stays offline.
func TestBackoffFor(t *testing.T) {
	for n, want := range map[int]time.Duration{0: 2 * time.Second, 1: 5 * time.Second, 2: 15 * time.Second, 9: 15 * time.Second} {
		if got := backoffFor(n); got != want {
			t.Errorf("backoffFor(%d) = %v, want %v", n, got, want)
		}
	}
}

// TestStreamEndPutsTheConnectionOffline (#521): when the approvals stream ends
// without the window asking, the connection goes back to offline — the band
// says so (with its reason), offers 重连, and that button dials at once instead
// of waiting for the backoff.
func TestStreamEndPutsTheConnectionOffline(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("127.0.0.1:1") // nothing listens there: a dead address
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capApprove}), "0.4.0", true)
	a.servers = []serverEntry{{
		ID: "tls:127.0.0.1:1", Name: "127.0.0.1:1", Addr: "127.0.0.1:1", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	t.Cleanup(func() { rc.resetRetry(); rc.Close() })

	ch := make(chan ipc.Event)
	sub := &ipc.Subscription{Events: ch}
	done := make(chan struct{})
	go func() { rc.drain(a, sub); close(done) }()
	close(ch) // the server went away: the stream ends
	<-done

	if got := rc.State(); got != ConnOffline {
		t.Fatalf("state after the stream ended = %d, want ConnOffline", got)
	}
	streamReason := rc.Reason()
	if streamReason == "" {
		t.Fatal("the offline state after the stream ended has no reason")
	}
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"离线", "重连"} {
		if !tt.HasText(want) {
			t.Fatalf("the band after the stream ended is missing %q: %v", want, tt.Texts())
		}
	}

	// 重连 dials at once: the state moves to 重连中, or the dial fails and the
	// reason changes from the stream's to the dial's own words.
	if err := tt.Click("重连"); err != nil {
		t.Fatalf("click 重连: %v", err)
	}
	waitUntil(t, "the redial to be attempted", func() bool {
		st, reason := rc.State(), rc.Reason()
		return st == ConnReconnecting || reason != streamReason
	})
}

// TestLocallyClosedStreamKeepsTheState: a stream the window closed itself (a
// server switch, a teardown) is not the server going away, so the state is not
// flipped to offline behind the window's back.
func TestLocallyClosedStreamKeepsTheState(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead}), "0.4.0", true)
	rc.closed = true // what Close() sets before the channel ends

	ch := make(chan ipc.Event)
	sub := &ipc.Subscription{Events: ch}
	done := make(chan struct{})
	go func() { rc.drain(a, sub); close(done) }()
	close(ch)
	<-done

	if got := rc.State(); got != ConnConnected {
		t.Fatalf("state after our own close = %d, want ConnConnected (nothing to report)", got)
	}
}
