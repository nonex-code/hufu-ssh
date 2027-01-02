package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A built-in block policy is enforced by the daemon even when the config only
// has its own user rules: mkfs is on by default.
func TestBuiltinBlockPolicyRefusesCommand(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local", Command: []string{"mkfs.ext4", "/dev/sda1"},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("expected blocked by the built-in mkfs policy, got %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "policy blocks:") || !strings.Contains(resp.Error.Message, "mkfs.ext4") {
		t.Fatalf("unexpected block message: %q", resp.Error.Message)
	}

	// The default rm-rf-root policy only covers the root directory.
	if resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local", Command: []string{"rm", "-rf", "/tmp/scratch"},
	}); resp.Error != nil {
		t.Fatalf("rm -rf /tmp/scratch should not be blocked: %+v", resp.Error)
	}
	if resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local", Command: []string{"rm", "-rf", "/"},
	}); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("rm -rf / should be blocked, got %+v", resp)
	}
}

// An explicit empty enabled list turns every built-in policy off.
func TestBuiltinPolicyCanBeDisabled(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{policyJSON: `{"enabled":[]}`})
	resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local", Command: []string{"mkfs.ext4", "/dev/sda1"},
	})
	if resp.Error != nil {
		t.Fatalf("mkfs with enabled [] should reach the host, got %+v", resp.Error)
	}
	if resp.Stdout != "hello\n" {
		t.Fatalf("stdout = %q", resp.Stdout)
	}
}

// A built-in review policy forces the approval gate (and the human can allow
// or deny it).
func TestBuiltinReviewPolicyAsksForApproval(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{
		approval:   "auto",
		policyJSON: `{"enabled":["docker-prune"]}`,
	})
	ui := attachUI(t, h.ep)

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Op: proto.OpExec, Host: "local", Command: []string{"docker", "system", "prune", "-f"},
		})
	}()

	ev := ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected an approval request for the review match, got %+v", ev)
	}
	if !strings.Contains(ev.Approval.Reason, "policy review") {
		t.Fatalf("approval reason = %q, want the policy review reason", ev.Approval.Reason)
	}
	ui.decide(t, ev.Approval.ID, true)

	select {
	case resp := <-done:
		if resp.Error != nil {
			t.Fatalf("approved review command failed: %+v", resp.Error)
		}
		if resp.Approval != "approved" || resp.Stdout != "hello\n" {
			t.Fatalf("response = %+v", resp)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exec never returned after approval")
	}
	if closed := ui.nextEvent(t); closed.Type != proto.EventApprovalClosed {
		t.Fatalf("expected the approval to close, got %+v", closed)
	}

	// Denying the review prompt refuses the command.
	done = make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Op: proto.OpExec, Host: "local", Command: []string{"docker", "system", "prune", "-a"},
		})
	}()
	ev = ui.nextEvent(t)
	if ev.Approval == nil {
		t.Fatalf("expected a second approval request, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, false)
	select {
	case resp := <-done:
		if resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied {
			t.Fatalf("expected approval_denied, got %+v", resp)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exec never returned after denial")
	}
}
