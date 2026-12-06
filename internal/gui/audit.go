package gui

import (
	"bytes"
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

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// auditEntry mirrors the JSONL the daemon appends. The GUI only reads it: the
// daemon owns the file, so an agent cannot rewrite history.
type auditEntry struct {
	Time       string `json:"ts"`
	Op         string `json:"op"`
	Actor      string `json:"actor,omitempty"`
	Source     string `json:"source,omitempty"`
	Tool       string `json:"tool,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Host       string `json:"host"`
	JumpPath   string `json:"jump_path,omitempty"`
	Command    string `json:"command"`
	Detail     string `json:"detail"`
	Local      string `json:"local"`
	Remote     string `json:"remote"`
	Elevated   bool   `json:"elevated"`
	Approval   string `json:"approval,omitempty"`
	OK         bool   `json:"ok"`
	ExitCode   int    `json:"exit_code"`
	ErrorCode  string `json:"error_code"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`

	// raw is the original JSONL line this entry was read from. Keeping it lets
	// the JSONL export reproduce the daemon's record byte for byte, including
	// fields this version does not know about and the exact omitempty choices.
	raw []byte `json:"-"`
}

// auditFilter is the activity page's filter bar. Empty fields mean "any";
// result is one of all, ok, failed or denied.
type auditFilter struct {
	Actor  string
	Source string
	Host   string
	Result string
}

func (f auditFilter) match(e auditEntry) bool {
	if v := strings.TrimSpace(f.Actor); v != "" && !strings.Contains(strings.ToLower(entryActor(e)), strings.ToLower(v)) {
		return false
	}
	if v := strings.TrimSpace(f.Source); v != "" && !strings.Contains(strings.ToLower(entrySource(e)), strings.ToLower(v)) {
		return false
	}
	if v := strings.TrimSpace(f.Host); v != "" && !strings.Contains(strings.ToLower(e.Host), strings.ToLower(v)) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(f.Result)) {
	case "", "all":
		return true
	case "ok":
		return e.OK
	case "denied":
		return auditDenied(e)
	case "failed":
		// Everything that did not succeed, refusals included: the bucket answers
		// "did this work?", while "denied" answers "who stopped it?".
		return !e.OK
	default:
		return true
	}
}

// auditDenied says a person or a rule stopped this action, as opposed to the
// remote failing at it: approval outcomes, shell-policy blocks, path and
// elevation denials.
func auditDenied(e auditEntry) bool {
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

func filterAudit(entries []auditEntry, f auditFilter) []auditEntry {
	out := make([]auditEntry, 0, len(entries))
	for _, e := range entries {
		if f.match(e) {
			out = append(out, e)
		}
	}
	return out
}

// entryActor and entrySource give older records (written before F5.1.1) the
// labels they would have received today.
func entryActor(e auditEntry) string {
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

func entrySource(e auditEntry) string {
	if e.Source != "" {
		return e.Source
	}
	return proto.SourceCLI
}

// readAudit returns the last n entries, reading only the tail of the file so a
// long-lived audit log stays cheap to poll.
func readAudit(path string, n int) []auditEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	const tailBytes = 256 << 10
	midFile := false
	if fi.Size() > tailBytes {
		if _, err := f.Seek(fi.Size()-tailBytes, io.SeekStart); err != nil {
			return nil
		}
		midFile = true
	}
	data, err := io.ReadAll(io.LimitReader(f, tailBytes))
	if err != nil {
		return nil
	}

	lines := auditTailLines(data, midFile)

	out := make([]auditEntry, 0, n)
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var e auditEntry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		e.raw = append([]byte(nil), line...)
		out = append(out, e)
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// auditTailLines decides where the usable records start when only the tail of
// the file was read. Seeking into the middle usually lands inside a record, but
// it can also land exactly on a record boundary; dropping that first line
// unconditionally would lose a complete audit record.
func auditTailLines(data []byte, midFile bool) [][]byte {
	lines := bytes.Split(data, []byte("\n"))
	if !midFile || len(lines) == 0 {
		return lines
	}
	// Empty (the seam was a newline) or invalid JSON means the first line is
	// the tail of a record that started before the window.
	if first := bytes.TrimSpace(lines[0]); len(first) == 0 || !json.Valid(first) {
		lines = lines[1:]
	}
	return lines
}

// auditFiles lists the active trail and its rotated siblings, oldest first. The
// rotation suffix is a zero-padded timestamp, so a name sort is chronological;
// the active file always comes last.
func auditFiles(path string) []string {
	rotated, _ := filepath.Glob(path + ".*")
	sort.Strings(rotated)
	return append(rotated, path)
}

// readAuditAll loads the complete trail, active file and rotated archives, for
// an export. The total is deliberately bounded so a runaway log cannot exhaust
// the GUI's memory.
func readAuditAll(path string) []auditEntry {
	const maxExport = 128 << 20
	budget := int64(maxExport)
	var out []auditEntry
	for _, p := range auditFiles(path) {
		if budget <= 0 {
			break
		}
		f, err := os.Open(p)
		if err != nil {
			continue // a pruned rotation or a missing trail is not an error
		}
		data, err := io.ReadAll(io.LimitReader(f, budget))
		_ = f.Close()
		if err != nil {
			continue
		}
		budget -= int64(len(data))
		for _, line := range bytes.Split(data, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var e auditEntry
			if json.Unmarshal(line, &e) == nil {
				e.raw = append([]byte(nil), line...)
				out = append(out, e)
			}
		}
	}
	return out
}

// exportAuditJSONL writes the entries as the same append-only JSONL shape the
// daemon produces, so an exported file can be fed back into the viewer.
func exportAuditJSONL(w io.Writer, entries []auditEntry) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, e := range entries {
		// Records read from the daemon's file are already canonical JSONL:
		// write them back verbatim so an export stays lossless.
		if len(e.raw) > 0 && json.Valid(e.raw) {
			if _, err := w.Write(e.raw); err != nil {
				return err
			}
			if _, err := w.Write([]byte{'\n'}); err != nil {
				return err
			}
			continue
		}
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return nil
}

// exportAuditCSV writes one row per entry with a stable header, for
// spreadsheets and incident reports.
func exportAuditCSV(w io.Writer, entries []auditEntry) error {
	cw := csv.NewWriter(w)
	defer cw.Flush()
	header := []string{
		"ts", "actor", "source", "tool", "session_id", "host", "op",
		"command", "detail", "local", "remote", "elevated", "approval",
		"ok", "exit_code", "error_code", "duration_ms", "bytes", "jump_path",
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, e := range entries {
		row := []string{
			e.Time, entryActor(e), entrySource(e), e.Tool, e.SessionID, e.Host, e.Op,
			e.Command, e.Detail, e.Local, e.Remote,
			strconv.FormatBool(e.Elevated), e.Approval, strconv.FormatBool(e.OK),
			strconv.Itoa(e.ExitCode), e.ErrorCode, strconv.FormatInt(e.DurationMs, 10),
			strconv.FormatInt(e.Bytes, 10), e.JumpPath,
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	return cw.Error()
}

// auditExportName gives the save dialog a useful default.
func auditExportName(format string) string {
	stamp := time.Now().Format("20060102-150405")
	if format == "csv" {
		return "hufu-audit-" + stamp + ".csv"
	}
	return "hufu-audit-" + stamp + ".jsonl"
}

// summary renders one line for the activity panel.
func (e auditEntry) summary() string {
	ts := e.Time
	if t, err := time.Parse(time.RFC3339Nano, e.Time); err == nil {
		ts = t.Local().Format("15:04:05")
	}
	host := e.Host
	if host == "" {
		host = "-"
	}
	status := "ok"
	if !e.OK {
		status = e.ErrorCode
		if status == "" {
			status = fmt.Sprintf("exit=%d", e.ExitCode)
		}
	}
	if e.Approval != "" && !e.OK {
		status = e.Approval
	}
	what := e.Command
	if what == "" && e.Local != "" {
		what = strings.TrimSpace(e.Local + " → " + e.Remote)
	}
	if what == "" {
		what = e.Detail // host_key_trust carries the fingerprint here
	}
	if len([]rune(what)) > 130 {
		what = string([]rune(what)[:130]) + "…"
	}
	flag := " "
	if e.Elevated {
		flag = "sudo"
	}
	return fmt.Sprintf("%s  %-5s %-4s %-10s %-8s %-5s %-12s %6dms  %s",
		ts, entryActor(e), entrySource(e), host, e.Op, flag, status, e.DurationMs, what)
}
