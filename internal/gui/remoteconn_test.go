package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// TestConnStateFromDialError pins the mapping a failed dial lands in: refused
// is not the same as unreachable, and a protocol that cannot meet is its own
// state — never one flat "connection failed".
func TestConnStateFromDialError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want ConnState
	}{
		{"no error", nil, ConnConnected},
		{"refused device", fmt.Errorf("%w: pin mismatch", ipc.ErrAuthFailed), ConnUnauth},
		{"nothing listening", fmt.Errorf("%w: connection refused", ipc.ErrNoDaemon), ConnOffline},
		{"versions cannot meet", errors.New(proto.ErrUnsupported + ": server needs proto >= 3"), ConnVersionMismatch},
		{"anything else", errors.New("dial tcp: i/o timeout"), ConnOffline},
	}
	for _, tc := range cases {
		got, reason := connStateFromDialError(tc.err)
		if got != tc.want {
			t.Errorf("%s: state = %d, want %d", tc.name, got, tc.want)
		}
		if tc.err == nil && reason != "" {
			t.Errorf("%s: a connected dial has no reason, got %q", tc.name, reason)
		}
		if tc.err != nil && reason != tc.err.Error() {
			t.Errorf("%s: reason = %q, want the error's own words %q", tc.name, reason, tc.err.Error())
		}
	}
}

// TestConnStateFromHello: a locked vault is a state of its own, not a failure.
func TestConnStateFromHello(t *testing.T) {
	if got := connStateFromHello(wire.ServerInfo{Unlocked: false}); got != ConnLocked {
		t.Fatalf("locked server = %d, want ConnLocked", got)
	}
	if got := connStateFromHello(wire.ServerInfo{Unlocked: true}); got != ConnConnected {
		t.Fatalf("unlocked server = %d, want ConnConnected", got)
	}
}

// TestRemoteCapsComeFromHelloAndGatePages: the capabilities the window gates
// pages on are the ones the server's hello granted, not the ones servers.json
// remembered at pairing time.
func TestRemoteCapsComeFromHelloAndGatePages(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	// servers.json said all seven; the hello says read + approve only.
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capApprove}), "0.4.0", true)
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		Caps: allCaps, conn: rc,
	}}
	a.curServer = a.servers[0].ID

	if got := strings.Join(a.serverCaps(), "/"); got != "read/approve" {
		t.Fatalf("serverCaps = %q, want the hello's read/approve", got)
	}
	if a.hasCap(capAudit) || a.hasCap(capAdmin) {
		t.Fatal("the hello did not grant audit/admin; the gates still say yes")
	}
	if !a.pageAllowed(pageServers) {
		t.Fatal("read is granted; the servers page must be allowed")
	}

	// The audit page opens on the missing capability's sentence.
	a.openPage(pageActivity)
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("本设备未授予 audit 权能：审计记录读不了。") {
		t.Fatalf("the audit page did not name the missing capability: %v", tt.Texts())
	}
}

// TestRemoteConnectedHidesTheBandAndLockedShowsIt: a connected remote server
// draws no band; a locked one does, and says so — but it offers no 重连: the
// vault being locked is a live connection (the server answers, it only refuses
// writes), so dialing again would change nothing and the button would be dead
// (connectRemote returns on ConnLocked too). The band offers 解锁 for a device
// with admin, and the sentence above for everybody else.
func TestRemoteConnectedHidesTheBandAndLockedShowsIt(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capExec, capApprove}), "0.4.0", true)
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	tt := ui.NewTester(a.view, 1000, 700)
	if tt.HasText("连接状态带") {
		t.Fatalf("a connected remote server must draw no band: %v", tt.Texts())
	}

	// The server's vault locks (a new hello without unlocked): the band says
	// so and offers no dead 重连.
	rc.set(ConnLocked, "", nil, "0.4.0", false)
	tt.Frame()
	if !tt.HasText("vault 已锁") {
		t.Fatalf("the locked band is missing 状态: %v", tt.Texts())
	}
	if _, ok := tt.Find("重连"); ok {
		t.Fatalf("the locked band offered 重连, a button that dials nothing: %v", tt.Texts())
	}
	if a.canReconnect() {
		t.Fatal("a locked vault is a live connection: it must not offer a reconnect")
	}
}

// TestRemoteOfflineShowsTheServersOwnWords: "connection refused" and a pin
// mismatch are different states, and the band carries the error's own words.
func TestRemoteOfflineShowsTheServersOwnWords(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnOffline, "dial tcp 10.0.0.5:7443: connect: connection refused", nil, "", false)
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"离线", "connection refused", "重连"} {
		if !tt.HasText(want) {
			t.Fatalf("the offline band is missing %q: %v", want, tt.Texts())
		}
	}

	rc.set(ConnUnauth, "server refused this device: pin mismatch", nil, "", false)
	tt.Frame()
	if !tt.HasText("未认证") || !tt.HasText("pin mismatch") {
		t.Fatalf("the refused device is not shown as 未认证 with its reason: %v", tt.Texts())
	}
}

// pendingLen is the number of approvals the window is holding.
func pendingLen(a *App) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// waitFor polls until cond holds: the answer travels on a goroutine, so the
// test waits for it instead of sleeping a fixed time.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// remoteAnswerApp is a window on a connected remote server that brought in one
// approval, with the decide call stubbed so no server is needed.
func remoteAnswerApp(t *testing.T, answer func(context.Context, *ipc.MuxSession, string, bool) (proto.Response, error)) (*App, *serverClient) {
	t.Helper()
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capApprove}), "0.4.0", true)
	rc.sess = &ipc.MuxSession{}
	rc.asked["ap-9"] = true
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	a.addPending(proto.Approval{ID: "ap-9", Op: proto.OpExec, Host: "prod", Command: "uptime", Source: proto.SourceAI}, rc.ownerID())
	prev := remoteDecide
	remoteDecide = answer
	t.Cleanup(func() { remoteDecide = prev })
	return a, rc
}

// TestRemoteApprovalAnswerGoesOnTheWire: answering a remote approval sends the
// decision through the mux session (MuxSession.Decide, #501) with the id and
// the answer the human chose — deny included — and takes the approval off the
// list once the server says ok.
func TestRemoteApprovalAnswerGoesOnTheWire(t *testing.T) {
	var mu sync.Mutex
	var gotID string
	var gotAllow bool
	calls := 0
	a, _ := remoteAnswerApp(t, func(ctx context.Context, sess *ipc.MuxSession, id string, allow bool) (proto.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		gotID, gotAllow = id, allow
		return proto.Response{OK: true}, nil
	})
	a.decide("ap-9", false)
	waitUntil(t, "the approval to leave the list", func() bool { return pendingLen(a) == 0 })

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 || gotID != "ap-9" || gotAllow {
		t.Fatalf("decide went out as id=%q allow=%v (calls=%d), want ap-9 / false / 1", gotID, gotAllow, calls)
	}
	if a.inboxNote != "" {
		t.Fatalf("a successful answer left a note behind: %q", a.inboxNote)
	}
}

// TestRemoteApprovalAnswerRefusalKeepsTheApproval: when the server refuses the
// answer (another client won the race), the approval stays on the list and the
// page says the server's own error code.
func TestRemoteApprovalAnswerRefusalKeepsTheApproval(t *testing.T) {
	a, _ := remoteAnswerApp(t, func(ctx context.Context, sess *ipc.MuxSession, id string, allow bool) (proto.Response, error) {
		return proto.Response{Error: &proto.Error{Code: proto.ErrAlreadyDecided, Message: "already answered"}}, nil
	})
	a.decide("ap-9", true)
	waitUntil(t, "the refusal to be noted", func() bool { return a.inboxNote != "" })
	if !strings.Contains(a.inboxNote, proto.ErrAlreadyDecided) {
		t.Fatalf("the note does not carry the server's error code: %q", a.inboxNote)
	}
	if pendingLen(a) != 1 {
		t.Fatalf("a refused answer dropped the approval: pending = %d, want 1", pendingLen(a))
	}
}

// TestRemoteApprovalAnswerWithoutConnectionKeepsTheApproval: a decision that
// could not be sent at all is said out loud in the inbox and changes nothing.
func TestRemoteApprovalAnswerWithoutConnectionKeepsTheApproval(t *testing.T) {
	a, rc := remoteAnswerApp(t, func(context.Context, *ipc.MuxSession, string, bool) (proto.Response, error) {
		t.Fatal("nothing must be sent without a session")
		return proto.Response{}, nil
	})
	rc.mu.Lock()
	rc.sess = nil
	rc.mu.Unlock()

	a.decide("ap-9", true)
	waitUntil(t, "the failure to be noted", func() bool { return a.inboxNote != "" })
	if !strings.Contains(a.inboxNote, "not connected") {
		t.Fatalf("the note does not say the connection is gone: %q", a.inboxNote)
	}
	if pendingLen(a) != 1 {
		t.Fatalf("an unsent answer dropped the approval: pending = %d, want 1", pendingLen(a))
	}

	a.activePage = pageInbox
	tt := ui.NewTester(a.view, 1100, 800)
	if !tt.HasText("prod · 执行命令") {
		t.Fatalf("the remote approval is not in the inbox: %v", tt.Texts())
	}
	if !tt.HasText("作答没有送到服务端：") {
		t.Fatalf("the failure note is not on screen: %v", tt.Texts())
	}
}
