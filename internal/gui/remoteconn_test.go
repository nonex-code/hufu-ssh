package gui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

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
	if !tt.HasText("本设备未授予 audit 权能：审计与对话记录读不了。") {
		t.Fatalf("the audit page did not name the missing capability: %v", tt.Texts())
	}
}

// TestRemoteConnectedHidesTheBandAndLockedShowsIt: a connected remote server
// draws no band; a locked one does, with the way to dial again.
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
	// so and offers the retry.
	rc.set(ConnLocked, "", nil, "0.4.0", false)
	tt.Frame()
	for _, want := range []string{"vault 已锁", "重连"} {
		if !tt.HasText(want) {
			t.Fatalf("the locked band is missing %q: %v", want, tt.Texts())
		}
	}
	if !a.canReconnect() {
		t.Fatal("a locked remote server must offer a reconnect")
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

// TestRemoteApprovalAnswerSaysWhyItCannotBeSent: a remote approval shows in the
// inbox, and answering it does not silently drop it — the page says the answer
// could not be sent (internal/ipc has no decide channel yet).
func TestRemoteApprovalAnswerSaysWhyItCannotBeSent(t *testing.T) {
	a := readyApp(demoHosts...)
	rc := newRemoteConn("10.0.0.5:7443")
	rc.set(ConnConnected, "", capStrings([]serverauth.Cap{capRead, capApprove}), "0.4.0", true)
	rc.asked["ap-9"] = true
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: rc,
	}}
	a.curServer = a.servers[0].ID
	a.addPending(proto.Approval{ID: "ap-9", Op: proto.OpExec, Host: "prod", Command: "uptime", Source: proto.SourceAI})

	decided := false
	a.decider = func(proto.Decision) { decided = true }

	a.decide("ap-9", true)
	if decided {
		t.Fatal("a remote approval must not be answered on the local attach stream")
	}
	if !strings.Contains(a.inboxNote, "decide over the mux") {
		t.Fatalf("the inbox note does not explain the failure: %q", a.inboxNote)
	}
	a.mu.Lock()
	n := len(a.pending)
	a.mu.Unlock()
	if n != 1 {
		t.Fatalf("an unsent answer dropped the approval: pending = %d, want 1", n)
	}

	// The inbox page shows it, and the note is on screen.
	a.activePage = pageInbox
	tt := ui.NewTester(a.view, 1100, 800)
	if !tt.HasText("prod · 执行命令") {
		t.Fatalf("the remote approval is not in the inbox: %v", tt.Texts())
	}
	if !tt.HasText("作答没有送到服务端：") {
		t.Fatalf("the failure note is not on screen: %v", tt.Texts())
	}
}
