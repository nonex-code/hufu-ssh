package auditlog

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sampleEntries() []Entry {
	by := "d-0001:alice@laptop"
	return []Entry{
		{Time: "2027-01-01T00:00:00Z", Op: "exec", Actor: "human", Source: "cli", Host: "web1", OK: true, DurationMs: 5},
		{Time: "2027-01-01T01:00:00Z", Op: "exec", Actor: "ai", Source: "ai", Tool: "ssh_exec",
			SessionID: "s-1", Host: "db1", OK: false, ErrorCode: "blocked", DurationMs: 1,
			DeviceID: "d-0001", DeviceKind: "ai"},
		{Time: "2027-01-01T02:00:00Z", Op: "hosts", Actor: "human", Source: "gui", Host: "web1",
			OK: true, DurationMs: 2, DeviceID: "local"},
		{Time: "2027-01-01T03:00:00Z", Op: "ping", Actor: "ai", Source: "mcp", Tool: "ssh_ping",
			SessionID: "mcp-7", Host: "web2", OK: false, ErrorCode: "remote_failed", DurationMs: 9,
			DeviceID: "d-7f3a", DeviceName: "alice@laptop", ApprovalBy: &by},
		{Time: "2027-01-01T04:00:00Z", Op: "exec", Actor: "human", Source: "cli", Host: "web1",
			OK: false, Approval: "denied", ErrorCode: "approval_denied", DurationMs: 3, DeviceID: "d-0002"},
	}
}

func rawLines(t *testing.T, entries []Entry) []string {
	t.Helper()
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b)+"\n")
	}
	return out
}

func TestReadTrailOrderAndTolerance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	entries := sampleEntries()
	lines := rawLines(t, entries)
	writeLines(t, path+".20260101T000000.000000000", lines[0], lines[1])
	writeLines(t, path, "not json\n", lines[2], "\n", lines[3], lines[4])

	got, short := Read(path)
	if short {
		t.Fatalf("short = true on a small trail")
	}
	if len(got) != 5 {
		t.Fatalf("read %d entries, want 5", len(got))
	}
	var ops []string
	for _, e := range got {
		ops = append(ops, e.Op)
	}
	if strings.Join(ops, ",") != "exec,exec,hosts,ping,exec" {
		t.Fatalf("order = %v, want archives then active", ops)
	}
	if len(got[0].Raw) == 0 {
		t.Fatalf("entry lost its raw line")
	}
	if missing, short := Read(filepath.Join(dir, "never")); missing != nil || short {
		t.Fatalf("missing trail = %v, %v; want nil, false", missing, short)
	}
	if Paths := Files(""); Paths != nil {
		t.Fatalf("Files(\"\") = %v, want nil", Paths)
	}
}

func TestReadTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, `{"ts":"2027-01-01T00:00:00Z","op":"exec","host":"h","ok":true,"duration_ms":1,"pad":"`+strings.Repeat("x", 200)+"\"}\n")
	}
	writeLines(t, path, lines...)

	got := ReadTail(path, 1024, 10)
	if len(got) == 0 || len(got) > 10 {
		t.Fatalf("tail returned %d entries, want 1..10", len(got))
	}
	for _, e := range got {
		if e.Op != "exec" {
			t.Fatalf("tail kept a torn record: %+v", e)
		}
	}
	if got := ReadTail(filepath.Join(dir, "missing"), 0, 5); got != nil {
		t.Fatalf("missing file tail = %v, want nil", got)
	}
	if got := ReadTail(path, 0, 0); got != nil {
		t.Fatalf("n=0 tail = %v, want nil", got)
	}
	// The whole file fits in the budget, so the last line is the newest one.
	writeLines(t, path, rawLines(t, sampleEntries())...)
	all := ReadTail(path, 0, 100)
	if len(all) != 5 || all[4].Time != "2027-01-01T04:00:00Z" {
		t.Fatalf("tail of a small file = %d entries", len(all))
	}
}

func TestParseBound(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		in      string
		want    time.Time
		wantErr bool
	}{
		{"", time.Time{}, false},
		{"2027-01-01T00:00:00Z", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), false},
		{"2027-01-01T00:00:00.5Z", time.Date(2027, 1, 1, 0, 0, 0, 500000000, time.UTC), false},
		{"24h", now.Add(-24 * time.Hour), false},
		{"90s", now.Add(-90 * time.Second), false},
		{"yesterday", time.Time{}, true},
		{"-1h", time.Time{}, true},
	}
	for _, c := range cases {
		got, err := ParseBound(c.in, now)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseBound(%q) = %v, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseBound(%q): %v", c.in, err)
			continue
		}
		if !got.Equal(c.want) {
			t.Errorf("ParseBound(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestLegacyLabelsAndDenied(t *testing.T) {
	legacy := Entry{Op: "exec", OK: true}
	if legacy.ActorName() != "human" || legacy.SourceName() != "cli" {
		t.Fatalf("legacy labels = %q/%q, want human/cli", legacy.ActorName(), legacy.SourceName())
	}
	if (Entry{Source: "mcp"}).ActorName() != "ai" || (Entry{Source: "ai"}).ActorName() != "ai" {
		t.Fatalf("machine sources must read as ai")
	}
	if !(Entry{Approval: "denied"}).Denied() || !(Entry{ErrorCode: "blocked"}).Denied() ||
		!(Entry{ErrorCode: "path_denied"}).Denied() || !(Entry{ErrorCode: "elevation_denied"}).Denied() {
		t.Fatalf("denied buckets missing")
	}
	if (Entry{ErrorCode: "remote_failed"}).Denied() || (Entry{OK: true, Approval: "denied"}).Denied() {
		t.Fatalf("a remote failure or an OK row must not count as denied")
	}
}

func TestFilterMatch(t *testing.T) {
	entries := sampleEntries()
	cases := []struct {
		name string
		f    Filter
		want int
	}{
		{"all", Filter{}, 5},
		{"host", Filter{Host: "web1"}, 3},
		{"host substring fold", Filter{Host: "WEB"}, 4},
		{"actor ai", Filter{Actor: "ai"}, 2},
		{"actor human", Filter{Actor: "human"}, 3},
		{"source gui", Filter{Source: "gui"}, 1},
		{"op", Filter{Op: "exec"}, 3},
		{"tool", Filter{Tool: "ssh_exec"}, 1},
		{"session", Filter{Session: "s-1"}, 1},
		{"device id", Filter{Device: "d-7f3a"}, 1},
		{"device name", Filter{Device: "alice"}, 1},
		{"result ok", Filter{Result: "ok"}, 2},
		{"result failed", Filter{Result: "failed"}, 3},
		{"result denied", Filter{Result: "denied"}, 2},
		{"result all", Filter{Result: "all"}, 5},
		{"result bogus", Filter{Result: "maybe"}, 0},
		{"since", Filter{Since: time.Date(2027, 1, 1, 2, 30, 0, 0, time.UTC)}, 2},
		{"until", Filter{Until: time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC)}, 2},
		{"window", Filter{
			Since: time.Date(2027, 1, 1, 1, 0, 0, 0, time.UTC),
			Until: time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC)}, 3},
	}
	for _, c := range cases {
		if got := len(FilterEntries(entries, c.f)); got != c.want {
			t.Errorf("%s: %d entries, want %d", c.name, got, c.want)
		}
	}
	// A record without a parseable timestamp never passes a time bound.
	bad := Entry{Time: "not-a-time", OK: true}
	if (Filter{Since: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}).Match(bad) {
		t.Errorf("an unparseable timestamp passed a since bound")
	}
}

// csvGolden is the nineteen columns written out by hand: the contract.
var csvGolden = []string{
	"ts", "actor", "source", "tool", "session_id", "host", "op",
	"command", "detail", "local", "remote", "elevated", "approval",
	"ok", "exit_code", "error_code", "duration_ms", "bytes", "jump_path",
}

func TestCSVHeaderGolden(t *testing.T) {
	if strings.Join(CSVHeader, ",") != strings.Join(csvGolden, ",") {
		t.Fatalf("CSVHeader = %v\nwant %v", CSVHeader, csvGolden)
	}
	if len(CSVHeader) != 19 {
		t.Fatalf("CSVHeader has %d columns, want 19", len(CSVHeader))
	}
}

func TestWriteCSVAndJSONL(t *testing.T) {
	entries := sampleEntries()
	var csvBuf bytes.Buffer
	if err := WriteCSV(&csvBuf, entries); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("csv rows = %d, want header + 5", len(rows))
	}
	if strings.Join(rows[0], ",") != strings.Join(csvGolden, ",") {
		t.Fatalf("csv header = %v", rows[0])
	}
	for i, row := range rows {
		if len(row) != 19 {
			t.Errorf("row %d has %d columns, want 19", i, len(row))
		}
	}
	want := []string{"2027-01-01T00:00:00Z", "human", "cli", "", "", "web1", "exec",
		"", "", "", "", "false", "", "true", "0", "", "5", "0", ""}
	for i, got := range rows[1] {
		if got != want[i] {
			t.Errorf("column %s = %q, want %q", csvGolden[i], got, want[i])
		}
	}

	// A record read from the trail is written back byte for byte: a field this
	// build does not know about must survive the export.
	line := `{"ts":"2026-01-02T03:04:05Z","op":"exec","host":"prod","ok":true,"future_field":42}`
	var raw Entry
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatal(err)
	}
	raw.Raw = json.RawMessage(line)
	var out bytes.Buffer
	if err := WriteJSONL(&out, []Entry{raw}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != line {
		t.Fatalf("jsonl export = %q, want the raw line", out.String())
	}
	// An entry built in memory is encoded with the full record shape.
	out.Reset()
	if err := WriteJSONL(&out, []Entry{{Op: "exec", OK: true, DeviceID: "local"}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"device_id":"local"`, `"device_name":""`, `"caps":""`, `"approval_by":null`} {
		if !strings.Contains(out.String(), key) {
			t.Errorf("encoded line lacks %s: %s", key, out.String())
		}
	}
}

func TestCursorRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, 199, 1000} {
		got, err := DecodeCursor(EncodeCursor(n))
		if err != nil || got != n {
			t.Errorf("cursor %d round trip = %d, %v", n, got, err)
		}
	}
	for _, bad := range []string{"not-a-cursor", "!!!", EncodeCursor(-1), "eDox"} {
		if _, err := DecodeCursor(bad); err == nil {
			t.Errorf("DecodeCursor(%q) = nil error, want a refusal", bad)
		}
	}
}

func TestQueryTrail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	lines := rawLines(t, sampleEntries())
	writeLines(t, path+".20260101T000000.000000000", lines[0], lines[1])
	writeLines(t, path, lines[2], lines[3], lines[4])

	page, err := QueryTrail(path, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 5 || page.Truncated || page.NextCursor != "" || page.Format != "json" {
		t.Fatalf("page = %d entries truncated=%v cursor=%q format=%q",
			len(page.Entries), page.Truncated, page.NextCursor, page.Format)
	}

	// paging: limit 2 over 5 records takes 3 pages and reassembles in order.
	var ops []string
	cursor := ""
	pages := 0
	for {
		p, err := QueryTrail(path, Query{Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, raw := range p.Entries {
			var e struct {
				Op string `json:"op"`
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			ops = append(ops, e.Op)
		}
		if !p.Truncated {
			if p.NextCursor != "" {
				t.Fatalf("last page carries a cursor %q", p.NextCursor)
			}
			break
		}
		cursor = p.NextCursor
		if pages > 10 {
			t.Fatalf("paging did not end")
		}
	}
	if pages != 3 || strings.Join(ops, ",") != "exec,exec,hosts,ping,exec" {
		t.Fatalf("pages=%d ops=%v", pages, ops)
	}

	// filters
	cases := []struct {
		q    Query
		want int
	}{
		{Query{Host: "web1"}, 3},
		{Query{Actor: "ai"}, 2},
		{Query{Result: "denied"}, 2},
		{Query{Result: "failed"}, 3},
		{Query{Op: "exec"}, 3},
		{Query{Tool: "ssh_exec"}, 1},
		{Query{Session: "mcp-7"}, 1},
		{Query{Device: "alice"}, 1},
		{Query{Since: "2027-01-01T02:30:00Z"}, 2},
		{Query{Until: "2027-01-01T01:30:00Z"}, 2},
		{Query{Limit: 5000}, 5},
		{Query{Host: "nope"}, 0},
	}
	for i, c := range cases {
		p, err := QueryTrail(path, c.q)
		if err != nil {
			t.Errorf("case %d: %v", i, err)
			continue
		}
		if len(p.Entries) != c.want {
			t.Errorf("case %d: %d entries, want %d", i, len(p.Entries), c.want)
		}
		if p.Entries == nil {
			t.Errorf("case %d: entries is nil, want []", i)
		}
	}

	// a relative bound is measured against Query.Now.
	p, err := QueryTrail(path, Query{Since: "1h", Now: time.Date(2027, 1, 1, 4, 30, 0, 0, time.UTC)})
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("relative since: %d entries, %v", len(p.Entries), err)
	}

	// csv: nineteen columns, header repeated, entries empty.
	pc, err := QueryTrail(path, Query{Format: "csv", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(pc.Entries) != 0 || !pc.Truncated || pc.NextCursor == "" {
		t.Fatalf("csv page: entries=%d truncated=%v cursor=%q", len(pc.Entries), pc.Truncated, pc.NextCursor)
	}
	rows, err := csv.NewReader(strings.NewReader(pc.CSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || strings.Join(rows[0], ",") != strings.Join(csvGolden, ",") {
		t.Fatalf("csv page rows=%d header=%v", len(rows), rows[0])
	}

	// errors: every one is a usage error.
	bad := []Query{
		{Format: "xml"},
		{Limit: -1},
		{Result: "maybe"},
		{Since: "yesterday"},
		{Until: "-1h"},
		{Cursor: "nope"},
		{Since: "2027-01-02T00:00:00Z", Until: "2027-01-01T00:00:00Z"},
	}
	for i, q := range bad {
		if _, err := QueryTrail(path, q); err == nil {
			t.Errorf("bad query %d was accepted", i)
		}
	}
	// A missing trail is an empty page, not an error.
	empty, err := QueryTrail(filepath.Join(dir, "never-written"), Query{})
	if err != nil || len(empty.Entries) != 0 || empty.Truncated {
		t.Fatalf("missing trail: entries=%d truncated=%v err=%v", len(empty.Entries), empty.Truncated, err)
	}
}
