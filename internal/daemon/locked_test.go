package daemon

// Locks and refusals while the vault is locked: vault_lock closes the
// approvals that were waiting (A2), the ErrLocked text names a way that works
// (A3), and a legacy request refused because the vault is locked lands in the
// audit trail like any other refusal (A4).

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A pending approval is closed by vault_lock with an explicit ErrLocked: while
// the vault is locked decide and approval_list sit behind the lock gate, so
// the request behind the approval would otherwise hang until its timeout.
func TestVaultLockRefusesPendingApprovals(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	s.hub.haveMux = func() bool { return true }

	ap := proto.Approval{ID: "ap-lock", Op: proto.OpExec, Host: "h1", Command: "uptime"}
	type result struct {
		allow bool
		code  string
		by    string
	}
	done := make(chan result, 1)
	go func() {
		allow, code, by := s.hub.ask(context.Background(), ap)
		done <- result{allow, code, by}
	}()
	waitFor(t, "the approval to become pending", func() bool { return len(s.hub.pendingList()) == 1 })

	if err := s.lockVault(); err != nil {
		t.Fatalf("lockVault: %v", err)
	}
	select {
	case r := <-done:
		if r.allow || r.code != proto.ErrLocked {
			t.Fatalf("pending approval after vault_lock = %+v, want refused with %s", r, proto.ErrLocked)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("vault_lock left a pending approval waiting for its timeout")
	}
	if n := len(s.hub.pendingList()); n != 0 {
		t.Fatalf("pending approvals after vault_lock = %d, want 0", n)
	}
	// A decide racing the lock finds nothing to answer.
	if s.hub.answer(proto.Decision{Op: proto.OpDecide, ID: ap.ID, Allow: true}, "dev-1:alice") {
		t.Fatal("a decide answered an approval that vault_lock had already closed")
	}
	// The gate's refusal names the lock rather than a denial by nobody.
	label, resp := approvalRefusal(proto.ErrLocked, "h1", time.Second)
	if resp.Error == nil || resp.Error.Code != proto.ErrLocked || label != "locked" || !strings.Contains(resp.Error.Message, "vault was locked") {
		t.Fatalf("approvalRefusal(ErrLocked) = %q %+v", label, resp)
	}
	if resp.Approval != "locked" {
		t.Fatalf("approval label = %q, want locked", resp.Approval)
	}
}

// The ErrLocked text must not send the operator to run a second `hufu-ssh
// serve` on the same endpoint: the single-instance lock refuses that
// (ErrEndpointInUse). It points at restarting serve instead.
func TestLockedMessageNamesAWorkingWayToUnlock(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	dev := localDevice()
	if resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r1", proto.Request{Op: "vault_lock"}, nil); resp.Error != nil {
		t.Fatalf("vault_lock: %+v", resp.Error)
	}
	resp, _ := s.muxDispatch(context.Background(), &muxConn{id: "c1", dev: dev}, "r2", proto.Request{Op: proto.OpHosts}, nil)
	if resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("hosts while locked = %+v, want ErrLocked", resp)
	}
	msg := resp.Error.Message
	if strings.Contains(msg, "with `hufu-ssh serve`") {
		t.Fatalf("ErrLocked still tells the operator to start a second `hufu-ssh serve`: %q", msg)
	}
	for _, want := range []string{"Ctrl-C", "passphrase", "unlock"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("ErrLocked message %q lacks %q", msg, want)
		}
	}
}

// A legacy (proto 1) request refused because the vault is locked is written to
// the audit trail like any other refusal.
func TestLegacyRefusalWhileLockedIsAudited(t *testing.T) {
	s := newTestServer(t, nil, "") // no key: the vault starts locked
	if !s.vaultLocked() {
		t.Fatal("a server created without a key must start locked")
	}
	client, server := net.Pipe()
	go s.serveLegacy(server, &bufConn{Conn: server, r: strings.NewReader("")},
		json.RawMessage(`{"op":"hosts","source":"cli","host":""}`), "unix")
	var resp proto.Response
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewDecoder(client).Decode(&resp); err != nil {
		t.Fatalf("no answer to the refused legacy request: %v", err)
	}
	_ = client.Close()
	if resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("legacy request while locked = %+v, want ErrLocked", resp)
	}
	if resp.Action != proto.OpHosts {
		t.Fatalf("refusal Action = %q, want hosts", resp.Action)
	}
	row := lastAuditRow(t, s)
	if row["op"] != proto.OpHosts || row["ok"] != false || row["error_code"] != proto.ErrLocked || row["source"] != proto.SourceCLI {
		t.Fatalf("audit row of the locked legacy refusal = %v", row)
	}
}
