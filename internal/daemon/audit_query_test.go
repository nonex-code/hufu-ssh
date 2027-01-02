package daemon

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// auditQueryServer builds a Server whose audit trail lives at path, and appends
// the records to the active file.
func auditQueryServer(t *testing.T, path string, entries ...auditEntry) *Server {
	t.Helper()
	dir := filepath.Dir(path)
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{
		Config:    cfg,
		VaultPath: filepath.Join(dir, "vault"),
		AuditPath: path,
		Logger:    log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	for _, e := range entries {
		s.audit.write(e)
	}
	return s
}

// archiveLines writes records to a rotated archive file next to path.
func archiveLines(t *testing.T, archive string, entries ...auditEntry) {
	t.Helper()
	var b strings.Builder
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(archive, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sampleAuditEntries() []auditEntry {
	by := "d-0001:alice@laptop"
	return []auditEntry{
		{Time: "2027-01-01T00:00:00Z", Op: proto.OpExec, Actor: "human", Source: proto.SourceCLI,
			Host: "web1", Command: "uptime", OK: true, DurationMs: 5},
		{Time: "2027-01-01T01:00:00Z", Op: proto.OpExec, Actor: "ai", Source: proto.SourceAI,
			Tool: "ssh_exec", SessionID: "s-1", Host: "db1", Command: "rm -rf /", OK: false,
			ErrorCode: proto.ErrBlocked, DurationMs: 1, DeviceID: "d-0001", DeviceKind: proto.SourceAI},
		{Time: "2027-01-01T02:00:00Z", Op: proto.OpHosts, Actor: "human", Source: proto.SourceGUI,
			Host: "web1", OK: true, DurationMs: 2, DeviceID: "local"},
		{Time: "2027-01-01T03:00:00Z", Op: proto.OpPing, Actor: "ai", Source: proto.SourceMCP,
			Tool: "ssh_ping", SessionID: "mcp-7", Host: "web2", OK: false,
			ErrorCode: proto.ErrRemote, DurationMs: 9, DeviceID: "d-7f3a", DeviceName: "alice@laptop",
			ApprovalBy: &by},
		{Time: "2027-01-01T04:00:00Z", Op: proto.OpExec, Actor: "human", Source: proto.SourceCLI,
			Host: "web1", Command: "systemctl restart nginx", OK: false, Approval: "denied",
			ErrorCode: proto.ErrApprovalDenied, DurationMs: 3, DeviceID: "d-0002"},
	}
}

func queryAudit(t *testing.T, s *Server, q *proto.AuditQuery) proto.Response {
	t.Helper()
	return s.handleAuditQuery(context.Background(), proto.Request{Op: proto.OpAuditQuery, Audit: q})
}

// entryOps decodes a page's entries and returns their ops, so a test can read
// the order without depending on the full record shape.
func entryOps(t *testing.T, resp proto.Response) []string {
	t.Helper()
	if !resp.OK || resp.Audit == nil {
		t.Fatalf("audit_query failed: %+v", resp.Error)
	}
	out := make([]string, 0, len(resp.Audit.Entries))
	for _, raw := range resp.Audit.Entries {
		var e struct {
			Op string `json:"op"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatalf("bad entry %s: %v", raw, err)
		}
		out = append(out, e.Op)
	}
	return out
}

func TestAuditQueryFiltersAndOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	entries := sampleAuditEntries()
	// The two oldest records live in a rotated archive, the rest in the active
	// file: a query must read both, oldest first.
	archiveLines(t, path+".20260101T000000.000000000", entries[0], entries[1])
	s := auditQueryServer(t, path, entries[2:]...)

	all := queryAudit(t, s, &proto.AuditQuery{})
	if got := entryOps(t, all); strings.Join(got, ",") != "exec,exec,hosts,ping,exec" {
		t.Fatalf("order = %v, want archive then active", got)
	}
	if len(all.Audit.Entries) != 5 || all.Audit.Truncated || all.Audit.NextCursor != "" {
		t.Fatalf("page = %d entries truncated=%v cursor=%q", len(all.Audit.Entries), all.Audit.Truncated, all.Audit.NextCursor)
	}

	cases := []struct {
		name string
		q    proto.AuditQuery
		want int
	}{
		{"host web1", proto.AuditQuery{Host: "web1"}, 3},
		{"host is a substring", proto.AuditQuery{Host: "WEB"}, 4},
		{"actor ai", proto.AuditQuery{Actor: "ai"}, 2},
		{"actor human", proto.AuditQuery{Actor: "human"}, 3},
		{"source gui", proto.AuditQuery{Source: "gui"}, 1},
		{"op exec", proto.AuditQuery{Op: "exec"}, 3},
		{"tool ssh_exec", proto.AuditQuery{Tool: "ssh_exec"}, 1},
		{"session s-1", proto.AuditQuery{Session: "s-1"}, 1},
		{"device id", proto.AuditQuery{Device: "d-7f3a"}, 1},
		{"device name", proto.AuditQuery{Device: "alice"}, 1},
		{"result ok", proto.AuditQuery{Result: "ok"}, 2},
		{"result failed", proto.AuditQuery{Result: "failed"}, 3},
		{"result denied", proto.AuditQuery{Result: "denied"}, 2},
		{"result all", proto.AuditQuery{Result: "all"}, 5},
		{"since", proto.AuditQuery{Since: "2027-01-01T02:30:00Z"}, 2},
		{"until", proto.AuditQuery{Until: "2027-01-01T01:30:00Z"}, 2},
		{"window", proto.AuditQuery{Since: "2027-01-01T01:00:00Z", Until: "2027-01-01T03:00:00Z"}, 3},
	}
	for _, c := range cases {
		q := c.q
		resp := queryAudit(t, s, &q)
		if !resp.OK {
			t.Errorf("%s: failed: %+v", c.name, resp.Error)
			continue
		}
		if got := len(resp.Audit.Entries); got != c.want {
			t.Errorf("%s: %d entries, want %d", c.name, got, c.want)
		}
	}
}

func TestAuditQueryDurationBound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	now := time.Now().UTC()
	s := auditQueryServer(t, path,
		auditEntry{Time: now.Add(-30 * time.Minute).Format(time.RFC3339Nano), Op: "exec",
			Actor: "human", Source: proto.SourceCLI, Host: "web1", OK: true, DurationMs: 1},
		auditEntry{Time: now.Add(-3 * time.Hour).Format(time.RFC3339Nano), Op: "exec",
			Actor: "human", Source: proto.SourceCLI, Host: "web1", OK: true, DurationMs: 1},
	)
	resp := queryAudit(t, s, &proto.AuditQuery{Since: "1h"})
	if got := len(resp.Audit.Entries); got != 1 {
		t.Fatalf("since=1h matched %d entries, want 1", got)
	}
}

func TestAuditQueryPaging(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	entries := sampleAuditEntries()
	s := auditQueryServer(t, path, entries...)

	q := proto.AuditQuery{Limit: 2}
	var got []string
	pages := 0
	for {
		resp := queryAudit(t, s, &q)
		if !resp.OK {
			t.Fatalf("page %d failed: %+v", pages, resp.Error)
		}
		pages++
		got = append(got, entryOps(t, resp)...)
		if !resp.Audit.Truncated {
			if resp.Audit.NextCursor != "" {
				t.Fatalf("last page carries a cursor %q", resp.Audit.NextCursor)
			}
			break
		}
		if resp.Audit.NextCursor == "" {
			t.Fatalf("truncated page without a cursor")
		}
		q.Cursor = resp.Audit.NextCursor
		if pages > 10 {
			t.Fatalf("paging did not end")
		}
	}
	if pages != 3 {
		t.Fatalf("5 entries at limit 2 took %d pages, want 3", pages)
	}
	if strings.Join(got, ",") != "exec,exec,hosts,ping,exec" {
		t.Fatalf("paged ops = %v, want the whole trail in order", got)
	}
}

// auditCSVColumns is the export's header, copied by hand on purpose: this is
// the golden. It is the same nineteen columns internal/gui/audit.go writes in
// exportAuditCSV, in the same order, and the contract says it does not move.
var auditCSVColumns = []string{
	"ts", "actor", "source", "tool", "session_id", "host", "op",
	"command", "detail", "local", "remote", "elevated", "approval",
	"ok", "exit_code", "error_code", "duration_ms", "bytes", "jump_path",
}

func TestAuditQueryCSVGolden(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	s := auditQueryServer(t, path, sampleAuditEntries()...)

	resp := queryAudit(t, s, &proto.AuditQuery{Format: "csv"})
	if !resp.OK || resp.Audit == nil {
		t.Fatalf("csv query failed: %+v", resp.Error)
	}
	if len(resp.Audit.Entries) != 0 {
		t.Fatalf("csv answer carried %d objects, want none", len(resp.Audit.Entries))
	}
	if resp.Audit.Format != "csv" {
		t.Fatalf("format = %q", resp.Audit.Format)
	}
	rows, err := csv.NewReader(strings.NewReader(resp.Audit.CSV)).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(rows) != 6 {
		t.Fatalf("csv has %d rows, want header + 5", len(rows))
	}
	if strings.Join(rows[0], ",") != strings.Join(auditCSVColumns, ",") {
		t.Fatalf("csv header = %v\nwant %v", rows[0], auditCSVColumns)
	}
	for i, row := range rows {
		if len(row) != 19 {
			t.Errorf("row %d has %d columns, want 19", i, len(row))
		}
	}
	want := []string{
		"2027-01-01T00:00:00Z", "human", "cli", "", "", "web1", "exec",
		"uptime", "", "", "", "false", "", "true", "0", "", "5", "0", "",
	}
	for i, got := range rows[1] {
		if got != want[i] {
			t.Errorf("column %s = %q, want %q", auditCSVColumns[i], got, want[i])
		}
	}

	// A page that stops early still opens with the header, so a reader can
	// concatenate pages or read one on its own.
	page := queryAudit(t, s, &proto.AuditQuery{Format: "csv", Limit: 2})
	if !page.Audit.Truncated {
		t.Fatalf("limit 2 of 5 was not truncated")
	}
	pageRows, err := csv.NewReader(strings.NewReader(page.Audit.CSV)).ReadAll()
	if err != nil {
		t.Fatalf("csv page: %v", err)
	}
	if len(pageRows) != 3 || strings.Join(pageRows[0], ",") != strings.Join(auditCSVColumns, ",") {
		t.Fatalf("page rows = %d, header = %v", len(pageRows), pageRows[0])
	}
}

func TestAuditQueryEmptyAndErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	s := auditQueryServer(t, path, sampleAuditEntries()...)

	empty := queryAudit(t, s, &proto.AuditQuery{Host: "no-such-host"})
	if !empty.OK || empty.Audit == nil {
		t.Fatalf("empty query failed: %+v", empty.Error)
	}
	if empty.Audit.Entries == nil || len(empty.Audit.Entries) != 0 {
		t.Fatalf("empty page entries = %v, want []", empty.Audit.Entries)
	}
	if empty.Audit.Truncated || empty.Audit.NextCursor != "" {
		t.Fatalf("empty page truncated=%v cursor=%q", empty.Audit.Truncated, empty.Audit.NextCursor)
	}
	emptyCSV := queryAudit(t, s, &proto.AuditQuery{Format: "csv", Host: "no-such-host"})
	rows, err := csv.NewReader(strings.NewReader(emptyCSV.Audit.CSV)).ReadAll()
	if err != nil {
		t.Fatalf("empty csv: %v", err)
	}
	if len(rows) != 1 || strings.Join(rows[0], ",") != strings.Join(auditCSVColumns, ",") {
		t.Fatalf("empty csv = %v, want the header alone", rows)
	}

	// A server whose trail file does not exist yet is empty, not an error.
	missing := auditQueryServer(t, filepath.Join(t.TempDir(), "never-written.log"))
	if r := queryAudit(t, missing, &proto.AuditQuery{}); !r.OK || len(r.Audit.Entries) != 0 {
		t.Fatalf("missing trail: ok=%v entries=%d err=%+v", r.OK, len(r.Audit.Entries), r.Error)
	}

	// limit 0 takes the default, a huge limit is clamped rather than refused.
	if r := queryAudit(t, s, &proto.AuditQuery{Limit: 5000}); !r.OK || len(r.Audit.Entries) != 5 {
		t.Fatalf("large limit: ok=%v entries=%d", r.OK, len(r.Audit.Entries))
	}

	bad := []struct {
		name string
		q    *proto.AuditQuery
	}{
		{"nil payload", nil},
		{"bad format", &proto.AuditQuery{Format: "xml"}},
		{"negative limit", &proto.AuditQuery{Limit: -1}},
		{"bad result", &proto.AuditQuery{Result: "maybe"}},
		{"bad since", &proto.AuditQuery{Since: "yesterday"}},
		{"bad cursor", &proto.AuditQuery{Cursor: "not-a-cursor"}},
		{"until before since", &proto.AuditQuery{Since: "2027-01-02T00:00:00Z", Until: "2027-01-01T00:00:00Z"}},
	}
	for _, c := range bad {
		resp := s.handleAuditQuery(context.Background(), proto.Request{Op: proto.OpAuditQuery, Audit: c.q})
		if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Errorf("%s: got ok=%v err=%+v, want usage error", c.name, resp.OK, resp.Error)
		}
	}
}

// TestAuditQueryNeedsAuditCapability grounds the capability claim at the
// daemon layer: muxGate is the gate the network path uses, and audit_query
// must be behind the audit capability (which a machine kind may never hold).
func TestAuditQueryNeedsAuditCapability(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	s := auditQueryServer(t, path)

	reader := wire.DeviceIdentity{ID: "d-1", Kind: "desktop", Caps: []string{"read", "exec"}}
	if perr := s.muxGate(reader, proto.OpAuditQuery); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("desktop without audit: %+v, want ErrBlocked", perr)
	}
	auditor := reader
	auditor.Caps = append(append([]string{}, reader.Caps...), "audit")
	if perr := s.muxGate(auditor, proto.OpAuditQuery); perr != nil {
		t.Fatalf("desktop with audit: %+v, want allowed", perr)
	}
	// A machine kind is refused even when the capability list was handed over
	// as if it were a human's.
	machine := wire.DeviceIdentity{ID: "d-2", Kind: "mcp", Caps: []string{"read", "exec", "audit"}}
	if perr := s.muxGate(machine, proto.OpAuditQuery); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("mcp with audit: %+v, want ErrBlocked", perr)
	}
}

// guiExportAuditHeader reads the nineteen column names out of the window's own
// export (internal/gui/audit.go, the header table of exportAuditCSV) by
// parsing the source file. Importing internal/gui would drag the GUI library
// into the daemon's test binary (go list -deps ./internal/daemon must stay
// free of mygo), and the point of this test is exactly to compare two copies
// that can drift apart.
func guiExportAuditHeader(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "gui", "audit.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "exportAuditCSV" || fd.Body == nil {
			continue
		}
		var out []string
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
				return true
			}
			id, ok := as.Lhs[0].(*ast.Ident)
			if !ok || id.Name != "header" {
				return true
			}
			cl, ok := as.Rhs[0].(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, e := range cl.Elts {
				bl, ok := e.(*ast.BasicLit)
				if !ok {
					continue
				}
				s, err := strconv.Unquote(bl.Value)
				if err != nil {
					continue
				}
				out = append(out, s)
			}
			return false
		})
		if len(out) > 0 {
			return out
		}
	}
	t.Fatalf("no header table found in exportAuditCSV in %s", path)
	return nil
}

// TestAuditCSVHeaderMatchesWindowExport keeps the three copies of the column
// list equal: the daemon's auditCSVHeader, the golden written out in this
// test, and the window's exportAuditCSV. A change to the window's columns that
// does not reach audit_query turns this test red instead of silently giving
// two different CSV shapes.
func TestAuditCSVHeaderMatchesWindowExport(t *testing.T) {
	mine := strings.Join(auditCSVHeader, ",")
	golden := strings.Join(auditCSVColumns, ",")
	theirs := strings.Join(guiExportAuditHeader(t), ",")
	if len(auditCSVHeader) != 19 {
		t.Fatalf("auditCSVHeader has %d columns, want 19", len(auditCSVHeader))
	}
	if mine != golden {
		t.Errorf("audit_query header != test golden:\n %s\n %s", mine, golden)
	}
	if mine != theirs {
		t.Errorf("audit_query header != window export header:\n daemon: %s\n window: %s", mine, theirs)
	}
}
