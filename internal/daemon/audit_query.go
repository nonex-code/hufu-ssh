package daemon

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/auditlog"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// handleAuditQuery answers OpAuditQuery: one page of the audit trail, oldest
// record first.
//
// Reading the trail, the filters, the paging cursor and both encodings (JSON
// objects, and the nineteen-column CSV) live in internal/auditlog — the same
// implementation the window's activity page and `hufu-ssh audit` use — so the
// server cannot disagree with them about a record. This handler only maps the
// operation's payload onto that call.
//
// The capability gate (internal/opcap) has already put this op behind the
// audit capability, which a machine kind can never hold.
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
	path := ""
	if s.audit != nil {
		path = s.audit.path
	}
	page, err := auditlog.QueryTrail(path, auditlog.Query{
		Since: q.Since, Until: q.Until,
		Host: q.Host, Actor: q.Actor, Source: q.Source, Op: q.Op, Tool: q.Tool,
		Session: q.Session, Device: q.Device, Result: q.Result,
		Format: q.Format, Limit: q.Limit, Cursor: q.Cursor,
	})
	if err != nil {
		return fail(proto.ErrUsage, "audit_query: "+err.Error(), req.Host)
	}
	return proto.Response{
		OK: true, Action: proto.OpAuditQuery, Host: req.Host,
		Audit: &proto.AuditPage{
			Format:     page.Format,
			Entries:    page.Entries,
			CSV:        page.CSV,
			NextCursor: page.NextCursor,
			Truncated:  page.Truncated,
		},
	}
}
