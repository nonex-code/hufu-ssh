package proto

import "encoding/json"

// OpAuditQuery returns one page of the audit trail: the active audit file and
// its rotated archives, oldest record first. It is read-only — there is no
// write or delete operation on the trail at all — and the capability table
// (internal/opcap) puts it behind the audit capability, which a machine kind
// may never hold.
const OpAuditQuery = "audit_query"

// AuditQuery is the payload of OpAuditQuery.
//
// Every string filter is a case-insensitive substring match, the same rule the
// window's activity filter bar uses; an empty filter matches everything.
//
// Since and Until bound the record timestamp. Each accepts either an RFC 3339
// timestamp or a bare duration such as "24h", which means "now minus that
// duration" — so since=24h is the last day, and until=1h is "up to an hour
// ago". An unparseable value is a usage error rather than a silently ignored
// bound.
//
// Result is one of ok, failed or denied. denied means a person or a rule
// stopped the action (an approval outcome, a policy block, a path or elevation
// refusal); failed is everything else that did not succeed, refusals
// included — the same buckets the activity page filters by.
//
// Format is json (the default, and jsonl is the same objects), or csv, which
// answers the nineteen columns of the existing export, in their existing
// order, with the header line repeated on every page. Limit is 1..1000 (0
// picks the default); a larger limit is clamped to 1000 rather than refused.
// Cursor is the opaque next_cursor of the previous page.
type AuditQuery struct {
	Since   string `json:"since,omitempty"`
	Until   string `json:"until,omitempty"`
	Host    string `json:"host,omitempty"`
	Actor   string `json:"actor,omitempty"`
	Source  string `json:"source,omitempty"`
	Op      string `json:"op,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Session string `json:"session,omitempty"`
	Result  string `json:"result,omitempty"`
	Device  string `json:"device,omitempty"`
	Format  string `json:"format,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}

// AuditPage is the answer to OpAuditQuery: one page of records plus the cursor
// for the next one.
//
// Entries holds one object per record on the json and jsonl formats — the
// nineteen original fields plus the six identity fields (device_id,
// device_name, device_kind, caps, user, approval_by) the trail has written
// since. On the csv format Entries is empty and CSV holds the page as CSV text
// (header plus rows): the columns are fixed at nineteen; a new column is a
// contract change (csv_version) and does not happen here.
//
// Truncated reports that this page is not the end of the matching records.
// Two things set it: more records follow this page (then NextCursor is the
// cursor of the next page), or the server's read budget (128 MiB of trail per
// query) cut the read short — in that case there is no next page and
// NextCursor stays empty on purpose, so the caller must narrow the filter
// instead of paging on. An empty match answers entries:[] and truncated:false
// — not null, not an error.
type AuditPage struct {
	Format     string            `json:"format"`
	Entries    []json.RawMessage `json:"entries"`
	CSV        string            `json:"csv,omitempty"`
	NextCursor string            `json:"next_cursor,omitempty"`
	Truncated  bool              `json:"truncated,omitempty"`
}
