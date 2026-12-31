package gui

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// F5.2.1: the activity page filters by actor, source, host and result.
func TestActivityFilter(t *testing.T) {
	entries := []auditEntry{
		{Op: "exec", Host: "prod", Actor: "ai", Source: proto.SourceAI, Command: "uptime", OK: true},
		{Op: "exec", Host: "staging", Actor: "human", Source: proto.SourceCLI, Command: "df -h", OK: true},
		{Op: "exec", Host: "prod", Actor: "ai", Source: proto.SourceMCP, Command: "rm -rf /", ErrorCode: proto.ErrApprovalDenied, Approval: "denied"},
		{Op: "exec", Host: "prod", Actor: "ai", Source: proto.SourceAI, Command: "mkfs -t ext4 /dev/sdb", ErrorCode: proto.ErrBlocked},
		{Op: "upload", Host: "staging", Actor: "human", Source: proto.SourceGUI, Command: "", ErrorCode: proto.ErrPathDenied},
	}
	cases := []struct {
		name string
		f    auditFilter
		want int
	}{
		{"actor", auditFilter{Actor: "ai"}, 3},
		{"source", auditFilter{Source: "cli"}, 1},
		{"host", auditFilter{Host: "prod"}, 3},
		{"ok", auditFilter{Result: "ok"}, 2},
		{"failed", auditFilter{Result: "failed"}, 3},
		{"denied", auditFilter{Result: "denied"}, 3},
		{"combined", auditFilter{Result: "failed", Host: "prod"}, 2},
		{"all", auditFilter{Result: "all"}, 5},
	}
	for _, c := range cases {
		if got := len(filterAudit(entries, c.f)); got != c.want {
			t.Errorf("%s: got %d entries, want %d", c.name, got, c.want)
		}
	}

	// A record written before actor/source existed still filters as human/cli.
	legacy := []auditEntry{{Op: "exec", Host: "old", OK: true}}
	if !(auditFilter{Actor: "human", Source: "cli"}).match(legacy[0]) {
		t.Fatal("legacy entry did not fall back to human/cli")
	}
}

func TestActivityViewAppliesFilters(t *testing.T) {
	a := readyApp(demoHosts...)
	a.setActivityForCurrent([]auditEntry{
		{Time: "2026-01-02T03:04:05.000Z", Op: "exec", Host: "prod", Actor: "ai", Source: proto.SourceAI, Command: "uptime", OK: true},
		{Time: "2026-01-02T03:04:06.000Z", Op: "exec", Host: "staging", Actor: "human", Source: proto.SourceCLI, Command: "df -h", OK: true},
	})
	st := a.activityFilter()
	st.filter = auditFilter{Actor: "human"}
	t.Cleanup(func() { activityState.Delete(a) })

	tt := ui.NewTester(a.activityView, 760, 520)
	if !tt.HasText("df -h") {
		t.Fatalf("filtered row missing: %v", tt.Texts())
	}
	if tt.HasText("uptime") {
		t.Fatalf("filter did not hide the AI row: %v", tt.Texts())
	}
	if !tt.HasText("清除筛选") || !tt.HasText("导出 CSV") {
		t.Fatalf("filter/export controls missing: %v", tt.Texts())
	}
}

// F5.2.1: the page lists every actor, so its title and empty state must not
// claim it only shows AI traffic.
func TestActivityViewShowsEveryActor(t *testing.T) {
	a := readyApp()
	a.setActivityForCurrent([]auditEntry{{
		Time: "2026-01-02T03:04:06.000Z", Op: "exec", Host: "staging",
		Actor: "human", Source: proto.SourceCLI, Command: "df -h", OK: true,
	}})
	t.Cleanup(func() { activityState.Delete(a) })

	tt := ui.NewTester(a.activityView, 760, 520)
	if !tt.HasText("活动日志 · 1") {
		t.Fatalf("activity title missing: %v", tt.Texts())
	}
	if !tt.HasText("df -h") {
		t.Fatalf("human action missing: %v", tt.Texts())
	}

	empty := readyApp()
	t.Cleanup(func() { activityState.Delete(empty) })
	tt = ui.NewTester(empty.activityView, 760, 520)
	if !tt.HasText("还没有记录。人或 AI 通过 GUI、MCP 或 CLI 操作时会出现在这里。") {
		t.Fatalf("empty state does not mention both actors: %v", tt.Texts())
	}
}

// F5.2.2: JSONL round-trips and CSV carries the audit labels.
func TestAuditExports(t *testing.T) {
	entries := []auditEntry{{
		Time: "2026-01-02T03:04:05Z", Op: "exec", Actor: "ai", Source: proto.SourceAI,
		Tool: "ssh_exec", SessionID: "chat-1", Host: "prod", Command: "uptime",
		OK: true, DurationMs: 12,
	}, {
		Time: "2026-01-02T03:04:06Z", Op: "exec", Actor: "human", Source: proto.SourceCLI,
		Host: "staging", Command: "false", ErrorCode: proto.ErrRemote, ExitCode: 1,
	}}

	var jsonl bytes.Buffer
	if err := exportAuditJSONL(&jsonl, entries); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(jsonl.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("JSONL lines = %d", len(lines))
	}
	var round auditEntry
	if err := json.Unmarshal([]byte(lines[0]), &round); err != nil {
		t.Fatal(err)
	}
	if round.Actor != "ai" || round.Source != proto.SourceAI || round.Tool != "ssh_exec" || round.SessionID != "chat-1" {
		t.Fatalf("round trip = %+v", round)
	}

	var csvBuf bytes.Buffer
	if err := exportAuditCSV(&csvBuf, entries); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("CSV rows = %d", len(rows))
	}
	if got := strings.Join(rows[0][:5], ","); got != "ts,actor,source,tool,session_id" {
		t.Fatalf("CSV header = %q", got)
	}
	if rows[1][1] != "ai" || rows[1][2] != proto.SourceAI || rows[1][3] != "ssh_exec" {
		t.Fatalf("CSV AI row = %v", rows[1])
	}
	if rows[2][13] != "false" {
		t.Fatalf("CSV ok column = %v", rows[2])
	}
}

func writeFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}

// F5.2.2: exporting must be lossless. A daemon record with jump_path (written
// by the dispatch layer for F1.2.5) has to survive a re-read and both export
// formats instead of being silently dropped.
func TestAuditExportKeepsJumpPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	body := `{"ts":"2026-01-02T03:04:05Z","op":"exec","actor":"human","source":"cli","host":"prod","jump_path":"bastion,prod","command":"uptime","ok":true,"future_field":42}` + "\n"
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	entries := readAuditAll(path)
	if len(entries) != 1 || entries[0].JumpPath != "bastion,prod" {
		t.Fatalf("read entries = %+v", entries)
	}

	var jsonl bytes.Buffer
	if err := exportAuditJSONL(&jsonl, entries); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonl.String(), `"jump_path":"bastion,prod"`) {
		t.Fatalf("JSONL lost jump_path: %s", jsonl.String())
	}
	// The export must stay byte-for-byte lossless: a field this build does not
	// know about still belongs to the record the daemon wrote.
	if !strings.Contains(jsonl.String(), `"future_field":42`) {
		t.Fatalf("JSONL lost an unknown field: %s", jsonl.String())
	}

	var csvBuf bytes.Buffer
	if err := exportAuditCSV(&csvBuf, entries); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	last := len(rows[0]) - 1
	if rows[0][last] != "jump_path" || rows[1][last] != "bastion,prod" {
		t.Fatalf("CSV jump_path column = %q / %q", rows[0][last], rows[1][last])
	}
}

func TestReadAuditAll(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	body := `{"ts":"2026-01-02T03:04:05Z","op":"exec","actor":"ai","source":"ai","ok":true}` + "\n" +
		`not json` + "\n" +
		`{"ts":"2026-01-02T03:04:06Z","op":"exec","actor":"human","source":"cli","ok":false}` + "\n"
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	got := readAuditAll(path)
	if len(got) != 2 || got[0].Actor != "ai" || got[1].Actor != "human" {
		t.Fatalf("entries = %+v", got)
	}
	if got := readAuditAll(filepath.Join(dir, "missing")); got != nil {
		t.Fatalf("missing file = %+v", got)
	}
}

// F5.2.2: exporting without a daemon audit log must say so instead of writing
// an empty "successful" file. The dialog is never reached in this case.
func TestExportActivityWithoutAuditLogExplainsWhy(t *testing.T) {
	a := readyApp(demoHosts...)
	a.setAuditPath("")
	a.exportActivity("csv")
	st := a.activityFilter()
	if !st.exportErr {
		t.Fatalf("export error flag = false, message = %q", st.exportMsg)
	}
	if !strings.Contains(st.exportMsg, tr("没有审计日志可导出。")) {
		t.Fatalf("export message = %q", st.exportMsg)
	}
}

// The audit trail the window tails. The catalogue may name one
// (defaults.audit_log); when it names none — which is what a fresh vault holds
// — the server on this machine keeps its trail beside the data directory, and
// the window has to look there or the 审计 page reads nothing while the daemon
// writes thousands of rows. A paired server keeps its trail on its own
// machine, so no local path is guessed for it.
func TestAuditPathForTheTrailTheWindowTails(t *testing.T) {
	local := ""
	if p, err := appdir.AuditLogPath(); err == nil {
		local = p
	}
	if local == "" {
		t.Skip("no per-user data directory on this machine")
	}

	// A freshly created vault names no audit path: that is the case the
	// fallback exists for.
	plain, err := config.EmptyPayload()
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := config.Parse(plain, "")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Defaults.AuditLog != "" {
		t.Fatalf("a fresh vault names an audit path %q: the fallback would not be needed", fresh.Defaults.AuditLog)
	}
	if got := auditPathFor(fresh, "local"); got != local {
		t.Errorf("fresh vault, local server: auditPathFor = %q, want the daemon's default %q", got, local)
	}

	for _, c := range []struct {
		name, path, kind, want string
	}{
		{"catalogue names a path", "/var/log/hufu/audit.log", "local", "/var/log/hufu/audit.log"},
		{"catalogue names a path, paired server", "/var/log/hufu/audit.log", "tls", "/var/log/hufu/audit.log"},
		{"no path, local server", "", "local", local},
		{"blank path, local server", "   ", "local", local},
		{"no path, paired server", "", "tls", ""},
	} {
		cfg := &config.Config{}
		cfg.Defaults.AuditLog = c.path
		if got := auditPathFor(cfg, c.kind); got != c.want {
			t.Errorf("%s: auditPathFor = %q, want %q", c.name, got, c.want)
		}
	}
	if got := auditPathFor(nil, "local"); got != local {
		t.Errorf("no catalogue, local server: auditPathFor = %q, want %q", got, local)
	}
	if got := auditPathFor(nil, "tls"); got != "" {
		t.Errorf("no catalogue, paired server: auditPathFor = %q, want empty", got)
	}
}
