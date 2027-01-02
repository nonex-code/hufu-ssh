// Package auditlog is the one reader of the append-only audit trail: the
// active audit.log and its rotated archives.
//
// The daemon writes the trail (internal/daemon/audit.go owns every record); it
// never writes from here. Everything that reads the trail goes through this
// package so the window's activity page, the audit_query operation and the
// `hufu-ssh audit` command cannot drift apart: one reader, one filter, one
// nineteen-column CSV, one cursor.
//
// It has no dependency outside the standard library: the daemon imports it
// (and `go list -deps ./internal/daemon` must stay free of the GUI library),
// the window imports it, and the CLI imports it without a daemon or a vault —
// reading the trail never needs the vault unlocked.
package auditlog

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Read budgets and page limits.
const (
	// MaxTrailBytes bounds one full-trail read (every archive plus the active
	// file), so a runaway log cannot exhaust the reader's memory. The oldest
	// bytes are read first; a larger trail answers a short read and the caller
	// must say so rather than call it the whole trail.
	MaxTrailBytes = 128 << 20
	// TailBytes is how much of the active file the window's live page reads
	// when it refreshes every 1.5 seconds.
	TailBytes = 256 << 10
	// DefaultLimit is the page size when the caller sends 0.
	DefaultLimit = 200
	// MaxLimit is the largest page a caller gets; a larger limit is clamped,
	// not refused.
	MaxLimit = 1000
)

// Entry is one record of the trail, exactly the JSONL shape the daemon writes:
// nineteen fields it has always written plus the six identity fields
// (device_id, device_name, device_kind, caps, user, approval_by) every record
// carries since the server/client work.
type Entry struct {
	Time       string  `json:"ts"`
	Op         string  `json:"op"`
	Actor      string  `json:"actor,omitempty"`
	Source     string  `json:"source,omitempty"`
	Tool       string  `json:"tool,omitempty"`
	SessionID  string  `json:"session_id,omitempty"`
	Host       string  `json:"host,omitempty"`
	JumpPath   string  `json:"jump_path,omitempty"`
	Command    string  `json:"command,omitempty"`
	Detail     string  `json:"detail,omitempty"`
	Local      string  `json:"local,omitempty"`
	Remote     string  `json:"remote,omitempty"`
	Elevated   bool    `json:"elevated,omitempty"`
	Approval   string  `json:"approval,omitempty"`
	OK         bool    `json:"ok"`
	ExitCode   int     `json:"exit_code,omitempty"`
	ErrorCode  string  `json:"error_code,omitempty"`
	DurationMs int64   `json:"duration_ms"`
	Bytes      int64   `json:"bytes,omitempty"`
	DeviceID   string  `json:"device_id"`
	DeviceName string  `json:"device_name"`
	DeviceKind string  `json:"device_kind"`
	Caps       string  `json:"caps"`
	User       string  `json:"user"`
	ApprovalBy *string `json:"approval_by"`

	// Raw is the line this entry was read from. Keeping it lets the JSONL
	// export reproduce the daemon's record byte for byte, including fields
	// this build does not know about and the exact omitempty choices.
	Raw json.RawMessage `json:"-"`
}

// Files lists the trail in chronological order: the rotated archives (their
// suffix is a zero-padded timestamp, so a name sort is chronological) and then
// the active file.
func Files(path string) []string {
	if path == "" {
		return nil
	}
	rotated, _ := filepath.Glob(path + ".*")
	sort.Strings(rotated)
	return append(rotated, path)
}

// Read loads the whole trail, oldest record first. The second result is true
// when the read budget cut the trail short: the caller must not present that
// as the complete trail. A missing file is simply empty (nil, false); a line
// that does not parse is skipped, since a torn line at the end of a file is
// not a reason to hide the records around it.
func Read(path string) ([]Entry, bool) {
	budget := int64(MaxTrailBytes)
	short := false
	var out []Entry
	for _, p := range Files(path) {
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
		out = append(out, decodeLines(data)...)
	}
	return out, short
}

// ReadTail returns the last n records of the active file, reading at most the
// last maxBytes of it. Seeking into the middle usually lands inside a record,
// so the first (partial) line is dropped when the seam was not a line break.
func ReadTail(path string, maxBytes, n int) []Entry {
	if path == "" || n <= 0 {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = TailBytes
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	midFile := false
	if fi.Size() > int64(maxBytes) {
		if _, err := f.Seek(fi.Size()-int64(maxBytes), io.SeekStart); err != nil {
			return nil
		}
		midFile = true
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return nil
	}
	lines := tailLines(data, midFile)
	out := make([]Entry, 0, n)
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		e.Raw = append(json.RawMessage(nil), line...)
		out = append(out, e)
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// tailLines decides where the usable records start when only the tail of a
// file was read. Seeking into the middle usually lands inside a record, but it
// can also land exactly on a record boundary; dropping that first line
// unconditionally would lose a complete record.
func tailLines(data []byte, midFile bool) [][]byte {
	lines := bytes.Split(data, []byte("\n"))
	if !midFile || len(lines) == 0 {
		return lines
	}
	if first := bytes.TrimSpace(lines[0]); len(first) == 0 || !json.Valid(first) {
		lines = lines[1:]
	}
	return lines
}

// decodeLines parses one file's bytes into entries, skipping lines that do not
// parse. Every entry keeps its raw line.
func decodeLines(data []byte) []Entry {
	var out []Entry
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		e.Raw = append(json.RawMessage(nil), line...)
		out = append(out, e)
	}
	return out
}

// ActorName gives an older row the actor label it would be written with today:
// an empty actor is derived from the source, where ai and mcp are the machine
// entries and everything else is a person.
func (e Entry) ActorName() string {
	if e.Actor != "" {
		return e.Actor
	}
	switch e.Source {
	case "ai", "mcp":
		return "ai"
	default:
		return "human"
	}
}

// SourceName gives an older row its source: an empty source is cli, which is
// how a client that predates the field is read.
func (e Entry) SourceName() string {
	if e.Source != "" {
		return e.Source
	}
	return "cli"
}

// Denied says a person or a rule stopped the action, as opposed to the remote
// failing at it: an approval outcome, a policy block, a path or elevation
// refusal. It is the window's denied bucket.
func (e Entry) Denied() bool {
	if e.OK {
		return false
	}
	if e.Approval == "denied" || e.Approval == "timeout" || e.Approval == "unavailable" {
		return true
	}
	switch e.ErrorCode {
	case "approval_denied", "approval_timeout", "approval_unavailable",
		"blocked", "path_denied", "elevation_denied":
		return true
	}
	return false
}

// Filter is one query's filter. Every string field is a case-insensitive
// substring match; an empty field matches everything. Result is one of ok,
// failed or denied (all and the empty string mean "any"): ok keeps the records
// that succeeded, failed everything that did not (refusals included) and
// denied only what a person or a rule stopped.
type Filter struct {
	Since   time.Time
	Until   time.Time
	Host    string
	Actor   string
	Source  string
	Op      string
	Tool    string
	Session string
	Device  string
	Result  string
}

// ParseBound reads one time bound: an RFC 3339 timestamp, or a bare duration
// such as 24h meaning "now minus that duration". An empty string is no bound.
func ParseBound(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts, nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return time.Time{}, fmt.Errorf("a duration bound must not be negative")
		}
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("want an RFC 3339 timestamp or a duration such as 24h, got %s", strconv.Quote(s))
}

// Match reports whether one record passes the filter.
func (f Filter) Match(e Entry) bool {
	if !f.Since.IsZero() || !f.Until.IsZero() {
		ts, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil {
			if ts, err = time.Parse(time.RFC3339, e.Time); err != nil {
				return false
			}
		}
		if !f.Since.IsZero() && ts.Before(f.Since) {
			return false
		}
		if !f.Until.IsZero() && ts.After(f.Until) {
			return false
		}
	}
	if f.Host != "" && !containsFold(e.Host, f.Host) {
		return false
	}
	if f.Actor != "" && !containsFold(e.ActorName(), f.Actor) {
		return false
	}
	if f.Source != "" && !containsFold(e.SourceName(), f.Source) {
		return false
	}
	if f.Op != "" && !containsFold(e.Op, f.Op) {
		return false
	}
	if f.Tool != "" && !containsFold(e.Tool, f.Tool) {
		return false
	}
	if f.Session != "" && !containsFold(e.SessionID, f.Session) {
		return false
	}
	if f.Device != "" && !containsFold(e.DeviceID, f.Device) && !containsFold(e.DeviceName, f.Device) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(f.Result)) {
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
		if !e.Denied() {
			return false
		}
	default:
		return false
	}
	return true
}

func containsFold(have, want string) bool {
	return strings.Contains(strings.ToLower(have), strings.ToLower(want))
}

// FilterEntries keeps the records that pass the filter, in order.
func FilterEntries(entries []Entry, f Filter) []Entry {
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if f.Match(e) {
			out = append(out, e)
		}
	}
	return out
}

// CSVHeader is the nineteen columns of the export, in order. The order is a
// contract (readers parse the columns positionally), so a new column is a
// separate change — csv_version — and does not happen here.
var CSVHeader = []string{
	"ts", "actor", "source", "tool", "session_id", "host", "op",
	"command", "detail", "local", "remote", "elevated", "approval",
	"ok", "exit_code", "error_code", "duration_ms", "bytes", "jump_path",
}

// CSVColumns returns one record's nineteen values in CSVHeader order.
func CSVColumns(e Entry) []string {
	return []string{
		e.Time, e.ActorName(), e.SourceName(), e.Tool, e.SessionID, e.Host, e.Op,
		e.Command, e.Detail, e.Local, e.Remote,
		strconv.FormatBool(e.Elevated), e.Approval, strconv.FormatBool(e.OK),
		strconv.Itoa(e.ExitCode), e.ErrorCode, strconv.FormatInt(e.DurationMs, 10),
		strconv.FormatInt(e.Bytes, 10), e.JumpPath,
	}
}

// WriteCSV writes the header and one row per record: exactly the nineteen
// columns of CSVHeader, quoted the way encoding/csv quotes them.
func WriteCSV(w io.Writer, entries []Entry) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVHeader); err != nil {
		return err
	}
	for _, e := range entries {
		if err := cw.Write(CSVColumns(e)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// WriteJSONL writes one JSON line per record. A record read from the trail is
// written back byte for byte (its Raw line), so a field this build does not
// know about survives the export; a record built in memory is encoded.
func WriteJSONL(w io.Writer, entries []Entry) error {
	bw := bufio.NewWriter(w)
	for _, e := range entries {
		if len(e.Raw) > 0 && json.Valid(e.Raw) {
			if _, err := bw.Write(e.Raw); err != nil {
				return err
			}
			if err := bw.WriteByte('\n'); err != nil {
				return err
			}
			continue
		}
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := bw.Write(line); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// EncodeCursor makes the opaque cursor for a page that starts at offset.
func EncodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

// DecodeCursor reads a cursor back. Anything this package did not issue is an
// error, never a silent restart from the beginning.
func DecodeCursor(cursor string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return 0, fmt.Errorf("cursor is not one this trail issued")
	}
	rest, ok := strings.CutPrefix(string(raw), "o:")
	if !ok {
		return 0, fmt.Errorf("cursor is not one this trail issued")
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("cursor is not one this trail issued")
	}
	return n, nil
}

// Query is one page request over the trail.
type Query struct {
	Since   string
	Until   string
	Host    string
	Actor   string
	Source  string
	Op      string
	Tool    string
	Session string
	Device  string
	Result  string
	// Format is json (the default, and jsonl is the same objects) or csv.
	Format string
	Limit  int
	Cursor string
	// Now is the clock a relative bound is measured against; zero means
	// time.Now(). It exists for tests.
	Now time.Time
}

// Page is one page of the trail plus the cursor of the next one.
type Page struct {
	Format     string
	Entries    []json.RawMessage
	CSV        string
	NextCursor string
	Truncated  bool
}

// QueryTrail answers one page request over the trail at path: it reads the
// archives and the active file, filters, pages and encodes.
//
// Every error it returns is a usage error (an unreadable bound, an unknown
// result or format, a cursor this package did not issue); the callers map it
// onto proto.ErrUsage. Truncated is true when more records follow the page, or
// when the read budget cut the trail (then NextCursor is empty and the caller
// must narrow the filter instead of paging on).
func QueryTrail(path string, q Query) (Page, error) {
	format := strings.ToLower(strings.TrimSpace(q.Format))
	switch format {
	case "":
		format = "json"
	case "json", "jsonl", "csv":
	default:
		return Page{}, fmt.Errorf("format must be json, jsonl or csv")
	}
	if q.Limit < 0 {
		return Page{}, fmt.Errorf("limit must not be negative")
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}
	since, err := ParseBound(q.Since, now)
	if err != nil {
		return Page{}, fmt.Errorf("since: %w", err)
	}
	until, err := ParseBound(q.Until, now)
	if err != nil {
		return Page{}, fmt.Errorf("until: %w", err)
	}
	if !since.IsZero() && !until.IsZero() && until.Before(since) {
		return Page{}, fmt.Errorf("until is before since")
	}
	result := strings.ToLower(strings.TrimSpace(q.Result))
	switch result {
	case "", "all", "ok", "failed", "denied":
	default:
		return Page{}, fmt.Errorf("result must be ok, failed or denied")
	}
	offset := 0
	if q.Cursor != "" {
		n, err := DecodeCursor(q.Cursor)
		if err != nil {
			return Page{}, err
		}
		offset = n
	}

	all, short := Read(path)
	flt := Filter{
		Since: since, Until: until,
		Host: q.Host, Actor: q.Actor, Source: q.Source, Op: q.Op, Tool: q.Tool,
		Session: q.Session, Device: q.Device, Result: result,
	}
	matched := FilterEntries(all, flt)
	if offset > len(matched) {
		offset = len(matched)
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	page := matched[offset:end]
	out := Page{Format: format, Entries: []json.RawMessage{}, Truncated: end < len(matched) || short}
	if end < len(matched) {
		out.NextCursor = EncodeCursor(end)
	}
	if format == "csv" {
		var buf bytes.Buffer
		if err := WriteCSV(&buf, page); err != nil {
			return Page{}, err
		}
		out.CSV = buf.String()
		return out, nil
	}
	for _, e := range page {
		if len(e.Raw) > 0 && json.Valid(e.Raw) {
			out.Entries = append(out.Entries, append(json.RawMessage(nil), e.Raw...))
			continue
		}
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		out.Entries = append(out.Entries, json.RawMessage(line))
	}
	return out, nil
}
