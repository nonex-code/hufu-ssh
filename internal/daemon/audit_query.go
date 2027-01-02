package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// auditCSVHeader is the nineteen columns of the export, in the order the
// window's export writes them (internal/gui/audit.go, exportAuditCSV). The
// order is a contract: a reader that parses the columns positionally would
// break if it moved, so a new column is a separate change (csv_version) and
// is never added here.
var auditCSVHeader = []string{
	"ts", "actor", "source", "tool", "session_id", "host", "op",
	"command", "detail", "local", "remote", "elevated", "approval",
	"ok", "exit_code", "error_code", "duration_ms", "bytes", "jump_path",
}

const (
	// auditQueryDefaultLimit is the page size when the caller sends 0.
	auditQueryDefaultLimit = 200
	// auditQueryMaxLimit is the largest page a caller gets; a larger limit is
	// clamped, not refused.
	auditQueryMaxLimit = 1000
	// auditTrailMaxBytes bounds how much of the trail one query reads, so a
	// runaway log cannot exhaust the server's memory. The oldest bytes are
	// read first; a trail larger than this answers a partial page and says so
	// through truncated.
	auditTrailMaxBytes = 128 << 20
)

// handleAuditQuery answers OpAuditQuery: one page of the audit trail, oldest
// record first.
//
// It only reads: the trail has no write or delete operation at all, and the
// capability gate (internal/opcap) already put this op behind the audit
// capability, which a machine kind can never hold.
func (s *Server) handleAuditQuery(ctx context.Context, req proto.Request) proto.Response {
	if ctx != nil && ctx.Err() != nil {
		return fail(proto.ErrTimeout, "audit_query was cancelled", req.Host)
	}
	q := req.Audit
	if q == nil {
		return fail(proto.ErrUsage,
			"audit_query needs an audit payload: {since, until, host, actor, source, op, tool, session, result, device, format, limit, cursor}",
			req.Host)
	}
	format := strings.ToLower(strings.TrimSpace(q.Format))
	switch format {
	case "":
		format = "json"
	case "json", "jsonl", "csv":
	default:
		return fail(proto.ErrUsage, "audit_query format must be json, jsonl or csv", req.Host)
	}
	if q.Limit < 0 {
		return fail(proto.ErrUsage, "audit_query limit must not be negative", req.Host)
	}
	limit := q.Limit
	if limit == 0 {
		limit = auditQueryDefaultLimit
	}
	if limit > auditQueryMaxLimit {
		limit = auditQueryMaxLimit
	}
	now := time.Now().UTC()
	flt, msg := parseAuditQueryFilter(q, now)
	if msg != "" {
		return fail(proto.ErrUsage, msg, req.Host)
	}
	offset := 0
	if q.Cursor != "" {
		n, err := decodeAuditCursor(q.Cursor)
		if err != nil {
			return fail(proto.ErrUsage, "audit_query cursor is not one this server issued", req.Host)
		}
		offset = n
	}

	path := ""
	if s.audit != nil {
		path = s.audit.path
	}
	all, short := readAuditTrail(path)
	matched := make([]auditEntry, 0, len(all))
	for _, e := range all {
		if flt.match(e) {
			matched = append(matched, e)
		}
	}
	if offset > len(matched) {
		offset = len(matched)
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	page := matched[offset:end]
	truncated := end < len(matched) || short
	next := ""
	if end < len(matched) {
		next = encodeAuditCursor(end)
	}

	out := &proto.AuditPage{Format: format, Truncated: truncated, NextCursor: next,
		Entries: []json.RawMessage{}}
	if format == "csv" {
		text, err := auditPageCSV(page)
		if err != nil {
			return fail(proto.ErrInternal, "audit_query csv: "+err.Error(), req.Host)
		}
		out.CSV = text
	} else {
		for _, e := range page {
			line, err := json.Marshal(e)
			if err != nil {
				continue
			}
			out.Entries = append(out.Entries, json.RawMessage(line))
		}
	}
	return proto.Response{OK: true, Action: proto.OpAuditQuery, Host: req.Host, Audit: out}
}

// auditQueryFilter is the parsed filter of one query.
type auditQueryFilter struct {
	since, until time.Time
	host         string
	actor        string
	source       string
	op           string
	tool         string
	session      string
	device       string
	result       string
}

// parseAuditQueryFilter parses the query into a filter, or returns a message
// naming the field that could not be read.
func parseAuditQueryFilter(q *proto.AuditQuery, now time.Time) (auditQueryFilter, string) {
	var f auditQueryFilter
	var msg string
	if f.since, msg = parseAuditBound(q.Since, now); msg != "" {
		return f, "audit_query since: " + msg
	}
	if f.until, msg = parseAuditBound(q.Until, now); msg != "" {
		return f, "audit_query until: " + msg
	}
	if !f.since.IsZero() && !f.until.IsZero() && f.until.Before(f.since) {
		return f, "audit_query until is before since"
	}
	f.host = strings.ToLower(strings.TrimSpace(q.Host))
	f.actor = strings.ToLower(strings.TrimSpace(q.Actor))
	f.source = strings.ToLower(strings.TrimSpace(q.Source))
	f.op = strings.ToLower(strings.TrimSpace(q.Op))
	f.tool = strings.ToLower(strings.TrimSpace(q.Tool))
	f.session = strings.ToLower(strings.TrimSpace(q.Session))
	f.device = strings.ToLower(strings.TrimSpace(q.Device))
	f.result = strings.ToLower(strings.TrimSpace(q.Result))
	switch f.result {
	case "", "all", "ok", "failed", "denied":
	default:
		return f, "audit_query result must be ok, failed or denied"
	}
	return f, ""
}

// parseAuditBound reads one time bound: an RFC 3339 stamp, or a bare duration
// such as 24h meaning now minus that duration. Empty is "no bound".
func parseAuditBound(s string, now time.Time) (time.Time, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, ""
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts, ""
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts, ""
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return time.Time{}, "a duration bound must not be negative"
		}
		return now.Add(-d), ""
	}
	return time.Time{}, "want an RFC 3339 timestamp or a duration such as 24h, got " + strconv.Quote(s)
}

// match applies the filter to one record. Every string filter is a
// case-insensitive substring match; ts is compared exactly.
func (f auditQueryFilter) match(e auditEntry) bool {
	if !f.since.IsZero() || !f.until.IsZero() {
		ts, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil {
			if ts, err = time.Parse(time.RFC3339, e.Time); err != nil {
				return false
			}
		}
		if !f.since.IsZero() && ts.Before(f.since) {
			return false
		}
		if !f.until.IsZero() && ts.After(f.until) {
			return false
		}
	}
	if f.host != "" && !containsFold(e.Host, f.host) {
		return false
	}
	if f.actor != "" && !containsFold(auditEntryActor(e), f.actor) {
		return false
	}
	if f.source != "" && !containsFold(auditEntrySource(e), f.source) {
		return false
	}
	if f.op != "" && !containsFold(e.Op, f.op) {
		return false
	}
	if f.tool != "" && !containsFold(e.Tool, f.tool) {
		return false
	}
	if f.session != "" && !containsFold(e.SessionID, f.session) {
		return false
	}
	if f.device != "" && !containsFold(e.DeviceID, f.device) && !containsFold(e.DeviceName, f.device) {
		return false
	}
	switch f.result {
	case "", "all":
	case "ok":
		if !e.OK {
			return false
		}
	case "failed":
		if e.OK {
			return false
		}
	case "denied":
		if !auditEntryDenied(e) {
			return false
		}
	}
	return true
}

func containsFold(have, want string) bool {
	return strings.Contains(strings.ToLower(have), strings.ToLower(want))
}

// auditEntryActor and auditEntrySource give an older row the label it would
// have been written with today — the same rule the window's audit reader uses
// (internal/gui/audit.go): an empty source is cli, and ai/mcp are the machine
// actors.
func auditEntryActor(e auditEntry) string {
	if e.Actor != "" {
		return e.Actor
	}
	switch e.Source {
	case proto.SourceAI, proto.SourceMCP:
		return "ai"
	default:
		return "human"
	}
}

func auditEntrySource(e auditEntry) string {
	if e.Source != "" {
		return e.Source
	}
	return proto.SourceCLI
}

// auditEntryDenied says a person or a rule stopped the action, as opposed to
// the remote failing at it: an approval outcome, a policy block, a path or
// elevation refusal (the window's denied bucket).
func auditEntryDenied(e auditEntry) bool {
	if e.OK {
		return false
	}
	if e.Approval == "denied" || e.Approval == "timeout" || e.Approval == "unavailable" {
		return true
	}
	switch e.ErrorCode {
	case proto.ErrApprovalDenied, proto.ErrApprovalTimeout, proto.ErrApprovalUnavailable,
		proto.ErrBlocked, proto.ErrPathDenied, proto.ErrElevDenied:
		return true
	}
	return false
}

// auditTrailFiles lists the rotated archives and then the active file, oldest
// file first. The rotation suffix is a zero-padded timestamp, so a name sort
// is chronological.
func auditTrailFiles(path string) []string {
	if path == "" {
		return nil
	}
	rotated, _ := filepath.Glob(path + ".*")
	sort.Strings(rotated)
	return append(rotated, path)
}

// readAuditTrail loads the trail, oldest record first: every archive and then
// the active file. A line that does not parse is skipped (a torn line at the
// end of a file is not a reason to hide the records around it), and a missing
// file is simply empty. The second result is true when the byte budget cut the
// read short — the caller must not call that page the whole trail.
func readAuditTrail(path string) ([]auditEntry, bool) {
	budget := int64(auditTrailMaxBytes)
	short := false
	var out []auditEntry
	for _, p := range auditTrailFiles(path) {
		if budget <= 0 {
			short = true
			break
		}
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if fi.Size() > budget {
			short = true
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if int64(len(data)) > budget {
			data = data[:budget]
			short = true
		}
		budget -= int64(len(data))
		for _, line := range bytes.Split(data, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var e auditEntry
			if json.Unmarshal(line, &e) != nil {
				continue
			}
			out = append(out, e)
		}
	}
	return out, short
}

// auditPageCSV renders one page as CSV text: the header line repeated on every
// page, then one row per record in the nineteen columns of the export.
func auditPageCSV(page []auditEntry) (string, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(auditCSVHeader); err != nil {
		return "", err
	}
	for _, e := range page {
		row := []string{
			e.Time, auditEntryActor(e), auditEntrySource(e), e.Tool, e.SessionID, e.Host, e.Op,
			e.Command, e.Detail, e.Local, e.Remote,
			strconv.FormatBool(e.Elevated), e.Approval, strconv.FormatBool(e.OK),
			strconv.Itoa(e.ExitCode), e.ErrorCode, strconv.FormatInt(e.DurationMs, 10),
			strconv.FormatInt(e.Bytes, 10), e.JumpPath,
		}
		if err := w.Write(row); err != nil {
			return "", err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// encodeAuditCursor makes the opaque cursor for a page that starts at offset.
func encodeAuditCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

// decodeAuditCursor reads a cursor back. Anything this server did not issue is
// an error, never a silent restart from the beginning.
func decodeAuditCursor(cursor string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return 0, err
	}
	rest, ok := strings.CutPrefix(string(raw), "o:")
	if !ok {
		return 0, strconv.ErrSyntax
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, strconv.ErrSyntax
	}
	return n, nil
}
