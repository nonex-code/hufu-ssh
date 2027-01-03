package daemon

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func readAuditEntries(t *testing.T, path string) []auditEntry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []auditEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e auditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("bad audit line %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// F5.1.1 / F5.1.4: one record for a success, a failure and an approval
// denial, from both an AI tool and a human CLI.
func TestAuditRecordsActorSourceToolAndOutcome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	al := newAuditLog(path, nil)

	exit0, exit2 := 0, 2
	al.write(auditFromRequest(proto.Request{
		Op: proto.OpExec, Source: proto.SourceAI, Tool: "ssh_exec",
		SessionID: "chat-7", Host: "prod", Command: []string{"uptime"},
	}, proto.Response{OK: true, ExitCode: &exit0, DurationMs: 12}, nil))

	al.write(auditFromRequest(proto.Request{
		Op: proto.OpExec, Source: proto.SourceCLI, Host: "prod", Command: []string{"false"},
	}, proto.Response{OK: false, ExitCode: &exit2, DurationMs: 3,
		Error: &proto.Error{Code: proto.ErrRemote}}, nil))

	al.write(auditFromRequest(proto.Request{
		Op: proto.OpExec, Source: proto.SourceMCP, Host: "prod", Command: []string{"rm -rf /"},
	}, proto.Response{OK: false, Approval: "denied", DurationMs: 1,
		Error: &proto.Error{Code: proto.ErrApprovalDenied}}, nil))

	got := readAuditEntries(t, path)
	if len(got) != 3 {
		t.Fatalf("entries = %d, want 3 (%+v)", len(got), got)
	}

	ai := got[0]
	if ai.Actor != "ai" || ai.Source != proto.SourceAI || ai.Tool != "ssh_exec" || ai.SessionID != "chat-7" {
		t.Fatalf("AI entry labels = %+v", ai)
	}
	if !ai.OK || ai.ExitCode != 0 {
		t.Fatalf("AI success = %+v", ai)
	}

	human := got[1]
	if human.Actor != "human" || human.Source != proto.SourceCLI || human.Tool != "" {
		t.Fatalf("human entry labels = %+v", human)
	}
	if human.OK || human.ExitCode != 2 || human.ErrorCode != proto.ErrRemote {
		t.Fatalf("failure entry = %+v", human)
	}

	denied := got[2]
	if denied.Actor != "ai" || denied.Source != proto.SourceMCP || denied.Tool != "ssh_exec" {
		t.Fatalf("MCP entry labels = %+v", denied)
	}
	if denied.OK || denied.ErrorCode != proto.ErrApprovalDenied || denied.Approval != "denied" {
		t.Fatalf("denied entry = %+v", denied)
	}
}

// F5.1.2: policy blocks travel through the same record path. This mirrors what
// handleExec returns before it ever dials the host.
func TestAuditRecordsPolicyBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	al := newAuditLog(path, nil)
	resp := fail(proto.ErrBlocked, "policy blocks: rm", "prod")
	al.write(auditFromRequest(proto.Request{
		Op: proto.OpExec, Source: proto.SourceAI, Host: "prod", Command: []string{"rm", "-rf", "/"},
	}, resp, nil))

	got := readAuditEntries(t, path)
	if len(got) != 1 || got[0].OK || got[0].ErrorCode != proto.ErrBlocked {
		t.Fatalf("blocked operation was not audited: %+v", got)
	}
	if got[0].Command != "rm -rf /" {
		t.Fatalf("command = %q", got[0].Command)
	}
}

// F5.1.3: a write never rewrites what is already in the file.
func TestAuditIsAppendOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	old := `{"ts":"2026-01-01T00:00:00Z","op":"exec","ok":true}` + "\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	al := newAuditLog(path, nil)
	al.write(auditEntry{Time: "2026-01-02T00:00:00Z", Op: "upload", OK: true})

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), old) {
		t.Fatalf("existing audit record changed:\n%s", data)
	}
	if !strings.Contains(string(data), `"op":"upload"`) {
		t.Fatalf("new record missing:\n%s", data)
	}
}

// F5.2.3: size rotation keeps completed records and starts a fresh active file.
func TestAuditRotationBySize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	al := newAuditLog(path, nil)
	al.maxBytes = 180
	al.retention = time.Hour
	al.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

	for i := 0; i < 5; i++ {
		al.write(auditEntry{Time: "2026-01-02T03:04:05Z", Op: "exec", Host: "prod", Command: strings.Repeat("x", 60), OK: true})
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rotated int
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "audit.log.") {
			rotated++
		}
	}
	if rotated == 0 {
		t.Fatalf("audit file was not rotated: %v", entries)
	}
	if got := readAuditEntries(t, path); len(got) == 0 {
		t.Fatal("active audit file is empty after rotation")
	}
}

func TestAuditRetentionPrunesRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	old := filepath.Join(dir, "audit.log.20240101T000000.000000000")
	if err := os.WriteFile(old, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	al := &auditLog{path: path, retention: 30 * 24 * time.Hour}
	al.pruneLocked(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expired rotated file survived: %v", err)
	}
}

func TestAuditRedactsSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	al := newAuditLog(path, nil)
	al.redact = func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }
	al.write(auditEntry{
		Time: "2026-01-02T00:00:00Z", Op: "exec",
		Command: "mysql -p'hunter2'", Local: "/tmp/hunter2", Remote: "/srv/hunter2",
		Detail: "hunter2", OK: true,
	})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hunter2") {
		t.Fatalf("secret reached the audit log: %s", data)
	}
	if !strings.Contains(string(data), "***") {
		t.Fatalf("redaction marker missing: %s", data)
	}
}

func TestAuditWriteDisabled(t *testing.T) {
	al := newAuditLog("", nil)
	al.write(auditEntry{Op: "exec", OK: true}) // must not panic
	var nilLog *auditLog
	nilLog.write(auditEntry{Op: "exec"})
}

func TestAuditLoggerWarnsOnce(t *testing.T) {
	var buf strings.Builder
	al := newAuditLog(filepath.Join(t.TempDir(), "missing", "audit.log"), log.New(&buf, "", 0))
	// A file where a directory must be makes MkdirAll fail.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	al.path = filepath.Join(blocked, "audit.log")
	al.write(auditEntry{Op: "exec"})
	al.write(auditEntry{Op: "exec"})
	if got := strings.Count(buf.String(), "audit log disabled"); got != 1 {
		t.Fatalf("warning count = %d: %s", got, buf.String())
	}
}

// F5.2.3: retention must run on every append. A quiet daemon whose active file
// stays below the size limit used to keep expired archives forever.
func TestAuditRetentionRunsWithoutSizeRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	old := filepath.Join(dir, "audit.log.20240101T000000.000000000")
	if err := os.WriteFile(old, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	past := now.Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	al := newAuditLog(path, nil)
	al.maxBytes = 1 << 30 // the size limit is far away
	al.rotate = 0
	al.retention = 30 * 24 * time.Hour
	al.now = func() time.Time { return now }

	al.write(auditEntry{Op: "exec", OK: true})

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expired rotated file survived a normal append: %v", err)
	}
	if got := readAuditEntries(t, path); len(got) != 1 {
		t.Fatalf("active entries = %d, want 1", len(got))
	}
}

// F5.2.3: the active file rotates on the calendar even when it is small.
func TestAuditRotatesByAge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	al := newAuditLog(path, nil)
	al.maxBytes = 1 << 30
	al.rotate = 24 * time.Hour
	al.retention = 0 // keep the rotated file so this test can see it
	al.write(auditEntry{Op: "exec", OK: true})

	al.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	al.write(auditEntry{Op: "exec", OK: true})

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rotated int
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "audit.log.") {
			rotated++
		}
	}
	if rotated != 1 {
		t.Fatalf("rotated files = %d, want 1 (%v)", rotated, entries)
	}
	if got := readAuditEntries(t, path); len(got) != 1 {
		t.Fatalf("active entries = %d, want 1", len(got))
	}
}

// F5.2.3 regression: an active daemon appends every day, so the file's mtime
// is always fresh. Rotation must still happen once per interval instead of
// only after the trail has been idle for a full day.
func TestAuditRotatesDailyWhileActive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	clock := time.Date(2024, 3, 1, 9, 0, 0, 0, time.UTC)
	al := newAuditLog(path, nil)
	al.maxBytes = 1 << 30
	al.rotate = 24 * time.Hour
	al.retention = 0 // keep the rotated files so this test can count them
	al.now = func() time.Time { return clock }

	for day := 0; day < 4; day++ {
		al.write(auditEntry{Op: "exec", OK: true})
		clock = clock.Add(24 * time.Hour)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rotated int
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "audit.log.") {
			rotated++
		}
	}
	if rotated != 3 {
		t.Fatalf("rotated files = %d, want 3 (%v)", rotated, entries)
	}
}

// A1's audit contract and A7's labels must coexist: jump_path is written by
// the daemon dispatch and must not be lost when actor/source/tool/session_id
// were added.
func TestA1AuditContractIntact(t *testing.T) {
	entry := auditFromRequest(proto.Request{
		Op: proto.OpExec, Source: proto.SourceAI, Tool: "ssh_exec", SessionID: "chat-1",
		Host: "prod", Command: []string{"uptime"},
	}, proto.Response{OK: true, JumpPath: []string{"bastion", "prod"}}, nil)
	if entry.JumpPath != "bastion,prod" {
		t.Fatalf("jump_path = %q", entry.JumpPath)
	}
	if entry.Actor != "ai" || entry.Source != proto.SourceAI ||
		entry.Tool != "ssh_exec" || entry.SessionID != "chat-1" {
		t.Fatalf("audit labels = %+v", entry)
	}

	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"jump_path"`, `"actor"`, `"source"`, `"tool"`, `"session_id"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("audit JSON lost %s: %s", key, raw)
		}
	}
}

// F5.2.3 regression: the daemon is restarted between appends (the on-demand
// agent exits when idle). Daily rotation must follow the calendar, not the
// last write's mtime, or a restart just before midnight pushes the next
// rotation a full day out and the trail spans two days.
func TestAuditRotatesDailyAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")

	write := func(at time.Time) {
		t.Helper()
		al := newAuditLog(path, nil)
		al.maxBytes = 1 << 30
		al.rotate = 24 * time.Hour
		al.retention = 0
		al.now = func() time.Time { return at }
		al.write(auditEntry{Op: "exec", OK: true})
		// The OS stamps the file with the wall clock, not the injected one.
		// Pin the mtime so a restart sees the simulated last write.
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}

	// First process: the last write is late on Mar 1.
	late := time.Date(2024, 3, 1, 23, 0, 0, 0, time.UTC)
	write(late)

	// Second process starts after midnight; only 90 minutes passed, but it is
	// a new calendar day and the old file must be rotated aside.
	write(late.Add(90 * time.Minute))

	// Third process, same day and well under 24h later: no rotation.
	write(late.Add(150 * time.Minute))

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rotated int
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "audit.log.") {
			rotated++
		}
	}
	if rotated != 1 {
		t.Fatalf("rotated files = %d, want 1 across restarts (%v)", rotated, entries)
	}
	if got := readAuditEntries(t, path); len(got) != 2 {
		t.Fatalf("active entries = %d, want 2 (second and third writes)", len(got))
	}
}

// W8-I3: the audit session_id column falls back to what the response names:
// the session a session_* / fs_* op acted on, the conversation copilot_send
// answered, the snapshot health read. A session id the request already carried
// wins, and nothing is invented when neither side names one.
func TestAuditSessionIDFallsBackToTheResponse(t *testing.T) {
	entry := auditFromRequest(proto.Request{Op: "session_close", Source: proto.SourceCLI},
		proto.Response{OK: true, Session: "s-abc"}, nil)
	if entry.SessionID != "s-abc" {
		t.Fatalf("session_close session_id = %q, want the response's session", entry.SessionID)
	}
	entry = auditFromRequest(proto.Request{Op: proto.OpCopilotSend, Source: proto.SourceAI},
		proto.Response{OK: true, Copilot: &proto.CopilotTurn{ConversationID: "conv-1"}}, nil)
	if entry.SessionID != "conv-1" {
		t.Fatalf("copilot_send session_id = %q, want the conversation", entry.SessionID)
	}
	entry = auditFromRequest(proto.Request{Op: proto.OpHealth},
		proto.Response{OK: true, Health: &proto.HealthSnapshot{SessionID: "s-health"}}, nil)
	if entry.SessionID != "s-health" {
		t.Fatalf("health session_id = %q, want the snapshot's session", entry.SessionID)
	}
	// The request's own id wins over the response.
	entry = auditFromRequest(proto.Request{Op: "fs_list", SessionID: "req-s"},
		proto.Response{OK: true, Session: "resp-s"}, nil)
	if entry.SessionID != "req-s" {
		t.Fatalf("session_id = %q, want the request's %q", entry.SessionID, "req-s")
	}
	// Neither side names one: the column stays empty.
	entry = auditFromRequest(proto.Request{Op: proto.OpHosts}, proto.Response{OK: true}, nil)
	if entry.SessionID != "" {
		t.Fatalf("hosts session_id = %q, want empty", entry.SessionID)
	}
}
