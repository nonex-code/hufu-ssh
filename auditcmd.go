package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/auditlog"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// auditUsage is the one-line reminder printed with every usage error.
const auditUsage = "usage: hufu-ssh audit query [--since S] [--until S] [--host H] [--actor A] " +
	"[--source S] [--op O] [--tool T] [--session S] [--result ok|failed|denied] [--device D] " +
	"[--format json|jsonl|csv] [--limit N] [--cursor C] [--audit-log PATH] [--out FILE]"

// cmdAudit is the operator-facing reader of the audit trail:
//
//	hufu-ssh audit query [...]
//
// It reads the local audit.log and its rotated archives through
// internal/auditlog — the same reader the server's audit_query operation and
// the window's activity page use — so a script sees exactly what the operator
// sees. It never contacts a daemon and never opens the vault: the trail is a
// file the daemon appends to, and reading it needs no credential.
//
// The reply is one JSON object, like every other command: {ok, action,
// audit:{format, entries[] | csv, next_cursor, truncated}, duration_ms}. An
// empty match answers entries:[] and exit code 0. Usage errors (an unreadable
// bound, an unknown result or format, a cursor this trail did not issue) exit
// with code 1.
//
// With --out FILE the page's payload is also written to FILE as text (the CSV
// or the JSONL lines), which is what a script usually wants to keep.
func cmdAudit(args []string) int {
	if len(args) == 0 {
		return failResp(proto.OpAuditQuery, proto.ErrUsage, auditUsage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "query":
		return cmdAuditQuery(rest)
	default:
		return failResp(proto.OpAuditQuery, proto.ErrUsage,
			fmt.Sprintf("unknown audit subcommand %q (want query)\n%s", sub, auditUsage))
	}
}

func cmdAuditQuery(args []string) int {
	spec := map[string]bool{
		"since": true, "until": true, "host": true, "actor": true, "source": true,
		"op": true, "tool": true, "session": true, "result": true, "device": true,
		"format": true, "limit": true, "cursor": true, "audit-log": true, "out": true,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpAuditQuery, proto.ErrUsage, err.Error()+"\n"+auditUsage)
	}
	if len(f.pos) > 0 {
		return failResp(proto.OpAuditQuery, proto.ErrUsage,
			fmt.Sprintf("unexpected argument %q\n%s", f.pos[0], auditUsage))
	}
	limit := 0
	if v := f.str("limit", ""); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return failResp(proto.OpAuditQuery, proto.ErrUsage, "--limit must be a number")
		}
		limit = n
	}
	path := f.str("audit-log", "")
	if path == "" {
		p, err := appdir.AuditLogPath()
		if err != nil {
			return failResp(proto.OpAuditQuery, proto.ErrConfig, "locate the audit log: "+err.Error())
		}
		path = p
	}
	page, err := auditlog.QueryTrail(path, auditlog.Query{
		Since: f.str("since", ""), Until: f.str("until", ""),
		Host: f.str("host", ""), Actor: f.str("actor", ""), Source: f.str("source", ""),
		Op: f.str("op", ""), Tool: f.str("tool", ""), Session: f.str("session", ""),
		Device: f.str("device", ""), Result: f.str("result", ""),
		Format: f.str("format", ""), Limit: limit, Cursor: f.str("cursor", ""),
	})
	if err != nil {
		return failResp(proto.OpAuditQuery, proto.ErrUsage, "audit query: "+err.Error())
	}
	if out := f.str("out", ""); out != "" {
		body := page.CSV
		if page.Format != "csv" {
			body = ""
			for _, e := range page.Entries {
				body += string(e) + "\n"
			}
		}
		if err := os.WriteFile(out, []byte(body), 0o600); err != nil {
			return failResp(proto.OpAuditQuery, proto.ErrInternal,
				"write "+out+": "+err.Error())
		}
	}
	return emit(proto.Response{
		OK: true, Action: proto.OpAuditQuery,
		Audit: &proto.AuditPage{
			Format:     page.Format,
			Entries:    page.Entries,
			CSV:        page.CSV,
			NextCursor: page.NextCursor,
			Truncated:  page.Truncated,
		},
	})
}
