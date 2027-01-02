package gui

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/auditlog"
)

// auditEntry mirrors the JSONL the daemon appends. The GUI only reads it: the
// daemon owns the file, so an agent cannot rewrite history.
//
// Reading, filtering and exporting all live in internal/auditlog — the same
// implementation the audit_query operation and `hufu-ssh audit` use — so the
// window cannot end up with a different view of the trail than the server.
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

	// raw is the original JSONL line this entry was read from, so a JSONL
	// export reproduces the daemon's record byte for byte.
	raw []byte `json:"-"`
}

// toAuditlog turns a window entry into the shared reader's entry.
func (e auditEntry) toAuditlog() auditlog.Entry {
	return auditlog.Entry{
		Time: e.Time, Op: e.Op, Actor: e.Actor, Source: e.Source, Tool: e.Tool,
		SessionID: e.SessionID, Host: e.Host, JumpPath: e.JumpPath, Command: e.Command,
		Detail: e.Detail, Local: e.Local, Remote: e.Remote, Elevated: e.Elevated,
		Approval: e.Approval, OK: e.OK, ExitCode: e.ExitCode, ErrorCode: e.ErrorCode,
		DurationMs: e.DurationMs, Bytes: e.Bytes, Raw: json.RawMessage(e.raw),
	}
}

// fromAuditlog turns a shared entry back into the window's entry.
func fromAuditlog(e auditlog.Entry) auditEntry {
	return auditEntry{
		Time: e.Time, Op: e.Op, Actor: e.Actor, Source: e.Source, Tool: e.Tool,
		SessionID: e.SessionID, Host: e.Host, JumpPath: e.JumpPath, Command: e.Command,
		Detail: e.Detail, Local: e.Local, Remote: e.Remote, Elevated: e.Elevated,
		Approval: e.Approval, OK: e.OK, ExitCode: e.ExitCode, ErrorCode: e.ErrorCode,
		DurationMs: e.DurationMs, Bytes: e.Bytes, raw: append([]byte(nil), e.Raw...),
	}
}

func fromAuditlogAll(entries []auditlog.Entry) []auditEntry {
	if entries == nil {
		return nil
	}
	out := make([]auditEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, fromAuditlog(e))
	}
	return out
}

// auditFilter is the activity page's filter bar. Empty fields mean "any";
// result is one of all, ok, failed or denied.
type auditFilter struct {
	Actor  string
	Source string
	Host   string
	Result string
}

// match applies the window's four filter fields through the shared filter, so
// the page and audit_query agree on what "denied" or a substring means.
func (f auditFilter) match(e auditEntry) bool {
	return auditlog.Filter{
		Actor: f.Actor, Source: f.Source, Host: f.Host, Result: f.Result,
	}.Match(e.toAuditlog())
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

// readAudit returns the last n entries, reading only the tail of the file so a
// long-lived audit log stays cheap to poll.
func readAudit(path string, n int) []auditEntry {
	return fromAuditlogAll(auditlog.ReadTail(path, auditlog.TailBytes, n))
}

// readAuditAll loads the complete trail, active file and rotated archives, for
// an export.
func readAuditAll(path string) []auditEntry {
	entries, _ := auditlog.Read(path)
	return fromAuditlogAll(entries)
}

// exportAuditJSONL writes the entries as the same append-only JSONL shape the
// daemon produces, so an exported file can be fed back into the viewer.
func exportAuditJSONL(w io.Writer, entries []auditEntry) error {
	return auditlog.WriteJSONL(w, toAuditlogAll(entries))
}

// exportAuditCSV writes one row per entry with the shared nineteen-column
// header — the column list lives in internal/auditlog and does not change here.
func exportAuditCSV(w io.Writer, entries []auditEntry) error {
	return auditlog.WriteCSV(w, toAuditlogAll(entries))
}

func toAuditlogAll(entries []auditEntry) []auditlog.Entry {
	out := make([]auditlog.Entry, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.toAuditlog())
	}
	return out
}

// auditExportName gives the save dialog a useful default.
func auditExportName(kind string) string {
	stamp := time.Now().Format("20060102-150405")
	if kind == "csv" {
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
		ts, auditlog.Entry{Source: e.Source, Actor: e.Actor}.ActorName(),
		auditlog.Entry{Source: e.Source}.SourceName(), host, e.Op, flag, status, e.DurationMs, what)
}
