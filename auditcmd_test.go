package main

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// auditTrailFixture writes a small trail (one archive plus the active file)
// and returns its path.
func auditTrailFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	lines := []string{
		`{"ts":"2027-01-01T00:00:00Z","op":"exec","actor":"human","source":"cli","host":"web1","command":"uptime","ok":true,"duration_ms":5,"device_id":"local","device_name":"","device_kind":"local","caps":"read exec","user":"alice","approval_by":null}`,
		`{"ts":"2027-01-01T01:00:00Z","op":"exec","actor":"ai","source":"ai","tool":"ssh_exec","session_id":"s-1","host":"db1","command":"rm -rf /","ok":false,"error_code":"blocked","duration_ms":1,"device_id":"d-0001","device_name":"","device_kind":"ai","caps":"read exec","user":"","approval_by":null}`,
		`{"ts":"2027-01-01T02:00:00Z","op":"hosts","actor":"human","source":"gui","host":"web1","ok":true,"duration_ms":2,"device_id":"d-0002","device_name":"alice@laptop","device_kind":"desktop","caps":"read exec audit","user":"","approval_by":null}`,
		`{"ts":"2027-01-01T03:00:00Z","op":"ping","actor":"ai","source":"mcp","tool":"ssh_ping","session_id":"mcp-7","host":"web2","ok":false,"error_code":"remote_failed","duration_ms":9,"device_id":"d-7f3a","device_name":"alice@laptop","device_kind":"mcp","caps":"read exec","user":"","approval_by":null}`,
		`{"ts":"2027-01-01T04:00:00Z","op":"exec","actor":"human","source":"cli","host":"web1","command":"systemctl restart nginx","ok":false,"approval":"denied","error_code":"approval_denied","duration_ms":3,"device_id":"d-0002","device_name":"alice@laptop","device_kind":"desktop","caps":"read exec","user":"","approval_by":"d-0002:alice@laptop"}`,
	}
	if err := os.WriteFile(path+".20260101T000000.000000000", []byte(strings.Join(lines[:2], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines[2:], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type auditCLIOutput struct {
	OK    bool   `json:"ok"`
	Act   string `json:"action"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
	Audit *struct {
		Format     string            `json:"format"`
		Entries    []json.RawMessage `json:"entries"`
		CSV        string            `json:"csv"`
		NextCursor string            `json:"next_cursor"`
		Truncated  bool              `json:"truncated"`
	} `json:"audit"`
}

func runAuditCLI(t *testing.T, args ...string) (int, auditCLIOutput, string) {
	t.Helper()
	code, out := captureStdout(t, func() int { return run(append([]string{"audit"}, args...)) })
	var got auditCLIOutput
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	return code, got, out
}

func TestAuditQueryCLI(t *testing.T) {
	path := auditTrailFixture(t)

	code, got, _ := runAuditCLI(t, "query", "--audit-log", path)
	if code != 0 || !got.OK || got.Act != "audit_query" || got.Audit == nil {
		t.Fatalf("exit=%d ok=%v action=%q", code, got.OK, got.Act)
	}
	if got.Audit.Format != "json" || len(got.Audit.Entries) != 5 {
		t.Fatalf("format=%q entries=%d, want json and 5 (archive + active)", got.Audit.Format, len(got.Audit.Entries))
	}
	if got.Audit.Truncated || got.Audit.NextCursor != "" {
		t.Fatalf("unexpected paging: truncated=%v cursor=%q", got.Audit.Truncated, got.Audit.NextCursor)
	}

	// a filter that matches nothing is still a success with an empty array.
	code, got, out := runAuditCLI(t, "query", "--audit-log", path, "--host", "no-such-host")
	if code != 0 || !got.OK {
		t.Fatalf("empty match: exit=%d ok=%v", code, got.OK)
	}
	if got.Audit.Entries == nil || len(got.Audit.Entries) != 0 {
		t.Fatalf("empty match entries = %v", got.Audit.Entries)
	}
	if !strings.Contains(out, `"entries":[]`) {
		t.Fatalf("empty match must answer entries:[], got %s", out)
	}

	// filters
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"--host", "web1"}, 3},
		{[]string{"--actor", "ai"}, 2},
		{[]string{"--result", "denied"}, 2},
		{[]string{"--result", "failed"}, 3},
		{[]string{"--op", "exec"}, 3},
		{[]string{"--tool", "ssh_ping"}, 1},
		{[]string{"--session", "s-1"}, 1},
		{[]string{"--device", "alice@laptop"}, 3},
		{[]string{"--since", "2027-01-01T02:30:00Z"}, 2},
		{[]string{"--until", "2027-01-01T01:30:00Z"}, 2},
		{[]string{"--limit", "5000"}, 5},
	}
	for _, c := range cases {
		args := append([]string{"query", "--audit-log", path}, c.args...)
		code, got, _ := runAuditCLI(t, args...)
		if code != 0 || !got.OK {
			t.Errorf("%v: exit=%d ok=%v err=%+v", c.args, code, got.OK, got.Error)
			continue
		}
		if len(got.Audit.Entries) != c.want {
			t.Errorf("%v: %d entries, want %d", c.args, len(got.Audit.Entries), c.want)
		}
	}
}

func TestAuditQueryCLIPagingAndCsv(t *testing.T) {
	path := auditTrailFixture(t)

	code, first, _ := runAuditCLI(t, "query", "--audit-log", path, "--limit", "2")
	if code != 0 || !first.Audit.Truncated || first.Audit.NextCursor == "" {
		t.Fatalf("first page: exit=%d truncated=%v cursor=%q", code, first.Audit.Truncated, first.Audit.NextCursor)
	}
	code, second, _ := runAuditCLI(t, "query", "--audit-log", path, "--limit", "2", "--cursor", first.Audit.NextCursor)
	if code != 0 || len(second.Audit.Entries) != 2 || !second.Audit.Truncated {
		t.Fatalf("second page: exit=%d entries=%d truncated=%v", code, len(second.Audit.Entries), second.Audit.Truncated)
	}
	code, last, _ := runAuditCLI(t, "query", "--audit-log", path, "--limit", "2", "--cursor", second.Audit.NextCursor)
	if code != 0 || len(last.Audit.Entries) != 1 || last.Audit.Truncated || last.Audit.NextCursor != "" {
		t.Fatalf("last page: exit=%d entries=%d truncated=%v cursor=%q", code, len(last.Audit.Entries), last.Audit.Truncated, last.Audit.NextCursor)
	}

	// --format csv answers the nineteen export columns as text in audit.csv,
	// and --out writes the same text to a file.
	outFile := filepath.Join(t.TempDir(), "trail.csv")
	code, got, _ := runAuditCLI(t, "query", "--audit-log", path, "--format", "csv", "--out", outFile)
	if code != 0 || got.Audit.CSV == "" || len(got.Audit.Entries) != 0 {
		t.Fatalf("csv: exit=%d csv=%d bytes entries=%d", code, len(got.Audit.CSV), len(got.Audit.Entries))
	}
	rows, err := csv.NewReader(strings.NewReader(got.Audit.CSV)).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(rows) != 6 || len(rows[0]) != 19 {
		t.Fatalf("csv rows=%d columns=%d, want 6 rows and 19 columns", len(rows), len(rows[0]))
	}
	written, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != got.Audit.CSV {
		t.Fatalf("--out file differs from the audit.csv field")
	}

	// jsonl --out writes one JSON object per line.
	jsonlFile := filepath.Join(t.TempDir(), "trail.jsonl")
	code, got, _ = runAuditCLI(t, "query", "--audit-log", path, "--format", "jsonl", "--out", jsonlFile)
	if code != 0 || got.Audit.Format != "jsonl" {
		t.Fatalf("jsonl: exit=%d format=%q", code, got.Audit.Format)
	}
	written, err = os.ReadFile(jsonlFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(written)), "\n") + 1; n != 5 {
		t.Fatalf("jsonl file has %d lines, want 5", n)
	}
}

func TestAuditQueryCLIUsageErrors(t *testing.T) {
	path := auditTrailFixture(t)
	cases := [][]string{
		{"audit"},          // no subcommand
		{"audit", "bogus"}, // unknown subcommand
		{"audit", "query", "--audit-log", path, "--cursor", "no"}, // bad cursor
		{"audit", "query", "--audit-log", path, "--format", "xml"},
		{"audit", "query", "--audit-log", path, "--limit", "abc"},
		{"audit", "query", "--audit-log", path, "--limit", "-1"},
		{"audit", "query", "--audit-log", path, "--result", "maybe"},
		{"audit", "query", "--audit-log", path, "--since", "yesterday"},
		{"audit", "query", "--audit-log", path, "--nope", "1"},
		{"audit", "query", "--audit-log", path, "extra-arg"},
	}
	for _, args := range cases {
		code, out := captureStdout(t, func() int { return run(args) })
		if code != 1 {
			t.Errorf("%v: exit = %d, want 1 (%s)", args, code, out)
			continue
		}
		var got auditCLIOutput
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Errorf("%v: stdout is not one JSON object: %v (%q)", args, err, out)
			continue
		}
		if got.OK || got.Error == nil || got.Error.Code != "usage" {
			t.Errorf("%v: got ok=%v err=%+v, want a usage error", args, got.OK, got.Error)
		}
	}
}
