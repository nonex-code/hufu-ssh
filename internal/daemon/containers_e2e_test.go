package daemon_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// containerAuditEntry is the subset of the audit record these tests read back.
// It is a local copy of the on-disk shape (the daemon's type is unexported),
// which is the point: A8 wants the file the daemon wrote, not a struct it
// handed back.
type containerAuditEntry struct {
	Op        string `json:"op"`
	Actor     string `json:"actor"`
	Source    string `json:"source"`
	Tool      string `json:"tool"`
	SessionID string `json:"session_id"`
	Host      string `json:"host"`
	Command   string `json:"command"`
	Approval  string `json:"approval"`
	OK        bool   `json:"ok"`
	ExitCode  int    `json:"exit_code"`
	ErrorCode string `json:"error_code"`
}

// readContainerAudit reads the JSONL audit trail the harness wrote.
func readContainerAudit(t *testing.T, path string) []containerAuditEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit %s: %v", path, err)
	}
	var out []containerAuditEntry
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e containerAuditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("audit line is not JSON: %v (%q)", err, line)
		}
		out = append(out, e)
	}
	return out
}

// lastContainerAudit is the newest entry for one tool name.
func lastContainerAudit(t *testing.T, path, tool string) containerAuditEntry {
	t.Helper()
	var found containerAuditEntry
	ok := false
	for _, e := range readContainerAudit(t, path) {
		if e.Tool == tool {
			found, ok = e, true
		}
	}
	if !ok {
		t.Fatalf("no audit entry for %s in %s", tool, path)
	}
	return found
}

// A8: with confirm=true and dry_run=false the AI tool's request carries
// RequireApproval, so the daemon asks a human even when the configured
// approval policy is quiet, and the approval lands in the audit trail.
func TestContainerRestartNeedsApprovalAndAudits(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto"})
	ui := attachUI(t, h.ep)

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Op: proto.OpExec, Host: "local",
			Source: proto.SourceAI, Tool: "ssh_container_restart", SessionID: "chat-1",
			Command:         []string{"docker restart 'web'"},
			RequireApproval: true,
		})
	}()

	ev := ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected an approval request, got %+v", ev)
	}
	if ev.Approval.Command != "docker restart 'web'" {
		t.Fatalf("the approval must show the exact command, got %q", ev.Approval.Command)
	}
	if ev.Approval.Host != "local" || ev.Approval.Op != proto.OpExec {
		t.Fatalf("approval payload = %+v", ev.Approval)
	}
	ui.decide(t, ev.Approval.ID, true)

	select {
	case resp := <-done:
		if resp.Error != nil {
			t.Fatalf("approved exec failed: %+v", resp.Error)
		}
		if resp.Approval != "approved" || !resp.OK {
			t.Fatalf("response = %+v", resp)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exec never returned after approval")
	}

	closed := ui.nextEvent(t)
	if closed.Type != proto.EventApprovalClosed || closed.ID != ev.Approval.ID {
		t.Fatalf("expected the approval to close, got %+v", closed)
	}

	entry := lastContainerAudit(t, h.cfg.Defaults.AuditLog, "ssh_container_restart")
	if entry.Op != proto.OpExec || entry.Actor != "ai" || entry.Source != proto.SourceAI {
		t.Fatalf("audit labels = %+v", entry)
	}
	if entry.SessionID != "chat-1" || entry.Host != "local" {
		t.Fatalf("audit session/host = %+v", entry)
	}
	if entry.Command != "docker restart 'web'" {
		t.Fatalf("audit command = %q", entry.Command)
	}
	if entry.Approval != "approved" || !entry.OK || entry.ErrorCode != "" {
		t.Fatalf("audit outcome = %+v", entry)
	}
}

// A denied approval refuses the change and is recorded as denied.
func TestContainerRestartDeniedIsAudited(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto"})
	ui := attachUI(t, h.ep)

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Op: proto.OpExec, Host: "local",
			Source: proto.SourceAI, Tool: "ssh_container_restart", SessionID: "chat-2",
			Command:         []string{"docker restart 'web'"},
			RequireApproval: true,
		})
	}()

	ev := ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected an approval request, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, false)

	select {
	case resp := <-done:
		if resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied {
			t.Fatalf("expected approval_denied, got %+v", resp)
		}
		if resp.Approval != "denied" {
			t.Fatalf("approval label = %q", resp.Approval)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exec never returned after denial")
	}

	entry := lastContainerAudit(t, h.cfg.Defaults.AuditLog, "ssh_container_restart")
	if entry.Approval != "denied" || entry.OK || entry.ErrorCode != proto.ErrApprovalDenied {
		t.Fatalf("audit outcome = %+v", entry)
	}
}

// RequireApproval with no front end attached is refused, not silently run:
// the same path that makes a CLI/MCP write safe without a window.
func TestContainerWriteWithoutFrontEndIsRefused(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto"})

	start := time.Now()
	resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local",
		Source: proto.SourceCLI, Tool: "ssh_container_rm",
		Command:         []string{"docker rm 'web'"},
		RequireApproval: true,
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalUnavailable {
		t.Fatalf("expected approval_unavailable, got %+v", resp)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("refusing an unattended approval took %s", elapsed)
	}
	entry := lastContainerAudit(t, h.cfg.Defaults.AuditLog, "ssh_container_rm")
	if entry.Approval != "unavailable" || entry.OK {
		t.Fatalf("audit outcome = %+v", entry)
	}
}

// A read-only container call never asks for approval, even with the AI policy
// set to always: the guard list a plan runs must not pop a dialog.
func TestContainerReadDoesNotPrompt(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "always", aiApproval: "auto"})

	resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local",
		Source: proto.SourceAI, Tool: "ssh_container_list", SessionID: "chat-3",
		Command: []string{"docker ps -a --format x"},
	})
	if resp.Error != nil {
		t.Fatalf("read-only exec failed: %+v", resp.Error)
	}
	if resp.Approval != "" {
		t.Fatalf("a read-only call asked for approval: %q", resp.Approval)
	}
	entry := lastContainerAudit(t, h.cfg.Defaults.AuditLog, "ssh_container_list")
	if entry.Approval != "" || !entry.OK {
		t.Fatalf("audit outcome = %+v", entry)
	}
}
