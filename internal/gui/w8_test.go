package gui

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// TestApprovalAnsweredOnTheServerItCameFrom (W8 UI-1): an approval is answered
// on the connection it came in on, not on the server in front — switching
// servers between the request and the answer must not send the decision to
// another daemon, and must not drop the row when nothing was sent.
func TestApprovalAnsweredOnTheServerItCameFrom(t *testing.T) {
	a := readyApp(demoHosts...)
	local := localServerEntry()
	rc := newRemoteConn("10.0.0.5:7443")
	rc.id = "tls:10.0.0.5:7443"
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capApprove}), "0.4.0", true)
	rc.sess = &ipc.MuxSession{}
	rc.asked["ap-x"] = true
	remote := serverEntry{ID: rc.id, Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls", conn: rc}
	a.servers = []serverEntry{local, remote}
	a.curServer = local.ID

	// The approval came in on the remote server while another one is in front.
	a.addPending(proto.Approval{ID: "ap-x", Op: proto.OpExec, Host: "prod", Command: "uptime", Source: proto.SourceAI}, rc.id)
	for _, ap := range a.snapshot().pending {
		if ap.ID == "ap-x" {
			t.Fatalf("an approval of another server is listed under the current one: %v", a.snapshot().pending)
		}
	}

	var gotID string
	prev := remoteDecide
	remoteDecide = func(ctx context.Context, sess *ipc.MuxSession, id string, allow bool) (proto.Response, error) {
		gotID = id
		return proto.Response{OK: true}, nil
	}
	t.Cleanup(func() { remoteDecide = prev })
	deciderCalled := false
	a.decider = func(proto.Decision) { deciderCalled = true }

	a.decide("ap-x", true)
	waitUntil(t, "the answer to reach its own server", func() bool { return gotID == "ap-x" })
	if deciderCalled {
		t.Fatal("the decision went to the local attach stream: the wrong daemon would have received it")
	}
	waitUntil(t, "the approval to leave the list", func() bool { return a.ownerOfApproval("ap-x") == "" })
}

// TestPeerAnswerIsNotedInTheInbox (W8 UI-6): an approval another client
// answered leaves the list, and the inbox says who answered it.
func TestPeerAnswerIsNotedInTheInbox(t *testing.T) {
	a := readyApp(demoHosts...)
	a.noteAnswered("dev-7f3a:alice-laptop", "deny")
	a.activePage = pageInbox
	tt := ui.NewTester(a.view, 1100, 800)
	if !tt.HasText("已被 dev-7f3a:alice-laptop 拒绝") {
		t.Fatalf("the inbox does not say who answered: %v", tt.Texts())
	}
}

// TestSwitchingServersKeepsPageTabs (W8 UI-5): a server whose capabilities
// hide a page does not delete that page from the window: coming back brings
// the tab back.
func TestSwitchingServersKeepsPageTabs(t *testing.T) {
	a := readyApp(demoHosts...)
	local := localServerEntry()
	noRead := pairedServer(capExec)
	a.servers = []serverEntry{local, noRead}
	a.curServer = local.ID
	a.openPage(pageServers)
	if !a.pageOpen(pageServers) {
		t.Fatal("the page did not open on the embedded server")
	}
	a.selectServer(noRead.ID)
	if len(a.pages) != 0 {
		t.Fatalf("a page the remote server may not open is still on the strip: %v", a.pages)
	}
	a.selectServer(local.ID)
	if !a.pageOpen(pageServers) {
		t.Fatalf("the page tab did not come back with its server: %v", a.pages)
	}
}

// TestPageTitlesFollowTheDesign (W8 UI-7): the two renamed pages carry the
// names the design gave them.
func TestPageTitlesFollowTheDesign(t *testing.T) {
	setLanguage("zh")
	if got := pageTitle(pageServers); got != "资产" {
		t.Fatalf("pageTitle(servers) = %q, want 资产", got)
	}
	if got := pageTitle(pageActivity); got != "审计" {
		t.Fatalf("pageTitle(activity) = %q, want 审计", got)
	}
}

// TestUnlockResubscribesApprovals (W8 A1): a locked vault had no approvals
// stream. Once the unlock succeeds the connection subscribes to the approvals
// topic again and pulls what is already waiting, without a reconnect.
func TestUnlockResubscribesApprovals(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.id = "tls:10.0.0.5:7443"
	rc.set(ConnLocked, "", capStrings([]serverauth.Cap{capRead, capAdmin}), "0.4.0", false)
	rc.sess = &ipc.MuxSession{}
	a.servers = []serverEntry{{
		ID: rc.id, Name: "10.0.0.5:7443", Addr: rc.addr, Kind: "tls",
		conn: rc,
	}}
	a.curServer = rc.id

	ch := make(chan ipc.Event)
	var topics []string
	var listed bool
	prevUnlock, prevSub, prevDo := remoteUnlockCall, remoteSubscribe, remoteDo
	remoteUnlockCall = func(ctx context.Context, sess *ipc.MuxSession, passphrase string) (proto.Response, error) {
		return proto.Response{OK: true}, nil
	}
	remoteSubscribe = func(ctx context.Context, sess *ipc.MuxSession, ts []string) (*ipc.Subscription, error) {
		topics = ts
		return &ipc.Subscription{Events: ch}, nil
	}
	remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
		if req.Op == "approval_list" {
			listed = true
			return proto.Response{OK: true, Approvals: []proto.Approval{{ID: "ap-w", Host: "web-1", Op: proto.OpExec}}}, nil
		}
		return proto.Response{OK: true}, nil
	}
	t.Cleanup(func() {
		remoteUnlockCall, remoteSubscribe, remoteDo = prevUnlock, prevSub, prevDo
		rc.mu.Lock()
		rc.closed = true
		rc.mu.Unlock()
		close(ch)
	})

	a.unlockPrompt = true
	a.unlockPass = "s3cret"
	a.remoteUnlock()
	waitUntil(t, "the approvals topic to be opened again", func() bool {
		return len(topics) == 1 && topics[0] == wire.TopicApprovals && listed
	})
	waitUntil(t, "the waiting approval to land in the inbox", func() bool {
		for _, ap := range a.pendingOfServer(rc.id) {
			if ap.ID == "ap-w" {
				return true
			}
		}
		return false
	})
	if rc.State() != ConnConnected {
		t.Fatalf("state after the unlock = %d, want ConnConnected", rc.State())
	}
}
