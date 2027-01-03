package daemon

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const transferTimeout = 30 * time.Minute

// Defaults for the audit trail. They are deliberately modest: a workstation
// should not fill its disk with history, and the operator can raise or lower
// them with HUFU_AUDIT_MAX_BYTES / HUFU_AUDIT_RETENTION_DAYS.
const (
	defaultAuditMaxBytes  = 16 << 20 // 16 MiB per active file
	defaultAuditRetention = 30 * 24 * time.Hour
	// defaultAuditRotate keeps one file per day even when it stays under the
	// byte limit, so an operator can pick a day out of the archive by name.
	defaultAuditRotate = 24 * time.Hour
)

// auditEntry is one append-only JSONL record. Actor and Source say who did it
// (human vs AI) while Tool and SessionID link an AI call back to the model
// turn that produced it. The daemon owns the file; the client has no path into
// it, so an agent cannot rewrite history.
type auditEntry struct {
	Time string `json:"ts"`
	Op   string `json:"op"`
	// Actor is "human" or "ai". Source is the entry point: ai, cli, gui or mcp
	// (claimed by a local front end) or server / tls (written by the daemon
	// itself: the endpoint guard, a background worker, or a pairing attempt
	// recorded before any device was authenticated).
	Actor      string `json:"actor,omitempty"`
	Source     string `json:"source,omitempty"`
	Tool       string `json:"tool,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Host       string `json:"host,omitempty"`
	JumpPath   string `json:"jump_path,omitempty"`
	Command    string `json:"command,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Local      string `json:"local,omitempty"`
	Remote     string `json:"remote,omitempty"`
	Elevated   bool   `json:"elevated,omitempty"`
	Approval   string `json:"approval,omitempty"`
	OK         bool   `json:"ok"`
	ExitCode   int    `json:"exit_code,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes,omitempty"`

	// Who made the call, taken from the connection (the authenticated device
	// on the mux path, "local" on the legacy IPC path) — never from a field
	// the client wrote. All six keys are always present in the JSONL line:
	// empty when the row has no device (a pairing attempt, a background
	// event), null for approval_by when nobody answered.
	DeviceID   string  `json:"device_id"`
	DeviceName string  `json:"device_name"`
	DeviceKind string  `json:"device_kind"`
	Caps       string  `json:"caps"`
	User       string  `json:"user"`
	ApprovalBy *string `json:"approval_by"`
}

// auditLog is a best-effort append-only JSONL trail the agent cannot rewrite.
// Rotation renames the whole file aside before the next append; it never
// rewrites records that are already on disk.
type auditLog struct {
	mu        sync.Mutex
	path      string
	log       *log.Logger
	warn      bool
	maxBytes  int64
	rotate    time.Duration
	retention time.Duration
	now       func() time.Time
	redact    func(string) string
	// onWrite is told about every row that landed in the file, exactly as it
	// was written (the audit subscription topic publishes it). Called without
	// the trail's mutex held; nil means nobody follows the topic.
	onWrite func(auditEntry)
	// openedAt is when the active file was created. It cannot come from the
	// file's mtime because every append refreshes that, so an active daemon
	// would never reach the daily rotation threshold.
	openedAt time.Time
}

func newAuditLog(path string, lg *log.Logger) *auditLog {
	// The knobs and their defaults live in auditPolicy (log.go), so the number
	// the doctor prints is the number this trail is opened with.
	rot := auditPolicy()
	return &auditLog{
		path:      path,
		log:       lg,
		maxBytes:  rot.maxBytes,
		rotate:    rot.period,
		retention: rot.retention,
		now:       time.Now,
	}
}

// write appends one entry. A daemon built without an audit log (tests, mostly)
// simply drops it. A row that landed on disk is also handed to onWrite (the
// audit subscription topic), outside the lock.
func (a *auditLog) write(e auditEntry) {
	if a == nil || a.path == "" {
		return
	}
	e = a.redacted(e)
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if !a.appendRow(line) {
		return
	}
	// The subscription topic carries the very row that was just written. The
	// publish happens after the mutex is released so a slow subscriber never
	// holds up the trail.
	if a.onWrite != nil {
		a.onWrite(e)
	}
}

// appendRow appends one encoded line to the trail and reports whether it
// landed on disk.
func (a *auditLog) appendRow(line []byte) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		a.warnOnce(err)
		return false
	}
	now := a.nowTime()
	a.rotateLocked(now, int64(len(line)))
	// Retention is enforced on every append, not only when a byte limit is
	// crossed: a quiet daemon would otherwise keep expired archives forever.
	a.pruneLocked(now)
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		a.warnOnce(err)
		return false
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		a.warnOnce(err)
		return false
	}
	if a.openedAt.IsZero() {
		a.openedAt = now
	}
	return true
}

// redacted scrubs every free-text field. The response path and the log path do
// this too; doing it here as well means a new caller cannot accidentally write
// a secret by forgetting to call s.redact first.
func (a *auditLog) redacted(e auditEntry) auditEntry {
	if a == nil || a.redact == nil {
		return e
	}
	e.Command = a.redact(e.Command)
	e.Detail = a.redact(e.Detail)
	e.Local = a.redact(e.Local)
	e.Remote = a.redact(e.Remote)
	e.Tool = a.redact(e.Tool)
	e.SessionID = a.redact(e.SessionID)
	return e
}

func (a *auditLog) warnOnce(err error) {
	if a.warn {
		return
	}
	a.warn = true
	if a.log != nil {
		logEvent(a.log, "warn", "audit", "", "audit log disabled", "path", a.path, "err", err)
	}
}

// nowTime returns the injectable clock used by rotation and retention.
func (a *auditLog) nowTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// rotateLocked renames the active file aside when the next append would exceed
// maxBytes or when the file is older than the daily rotation interval.
func (a *auditLog) rotateLocked(now time.Time, incoming int64) {
	// The rotation itself is rotateIfNeeded (log.go): the operator log file
	// rotates under the same rules, and one implementation is one thing to get
	// right.
	next, _, err := rotateIfNeeded(a.path, a.policy(), a.openedAt, now, incoming)
	a.openedAt = next
	if err != nil {
		a.warnOnce(err)
	}
}

// policy is the rotation policy this trail carries.
func (a *auditLog) policy() fileRotation {
	return fileRotation{maxBytes: a.maxBytes, period: a.rotate, retention: a.retention}
}

func (a *auditLog) pruneLocked(now time.Time) {
	pruneArchives(a.path, a.retention, now)
}

// humanAudit labels an entry written by the window's own in-process panes.
func humanAudit(e auditEntry) auditEntry {
	return auditForSource(proto.SourceGUI, e)
}

// auditForSource labels an entry with the entry point that caused it. An empty
// source means the request came from a client that predates the source field;
// proto treats that as CLI, so the audit trail does too.
func auditForSource(source string, e auditEntry) auditEntry {
	if source == "" {
		source = proto.SourceCLI
	}
	if e.Actor == "" {
		e.Actor = actorForSource(source)
	}
	if e.Source == "" {
		e.Source = source
	}
	return e
}

// dialSourceKey carries the request source down to the host-key callback. The
// callback is built inside ssh.ClientConfig and never sees the request, so a
// context value is the smallest way to tell TOFU attribution who is dialling.
// Without it an AI or CLI first contact was audited as a GUI action.
type dialSourceKey struct{}

func withDialSource(ctx context.Context, source string) context.Context {
	if source == "" {
		return ctx
	}
	return context.WithValue(ctx, dialSourceKey{}, source)
}

func dialSource(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(dialSourceKey{}).(string)
	return s
}

// auditFromRequest builds the record for one protocol call, including refusals
// (policy blocks, approval denials and failures all pass through here).
func auditFromRequest(req proto.Request, resp proto.Response, redact func(string) string) auditEntry {
	source := req.SourceOrDefault()
	code := 0
	if resp.ExitCode != nil {
		code = *resp.ExitCode
	}
	errCode := ""
	if resp.Error != nil {
		errCode = resp.Error.Code
	}
	command := joinCommand(req.Command)
	local, remote := req.Local, req.Remote
	if redact != nil {
		command, local, remote = redact(command), redact(local), redact(remote)
	}
	// ssh_health spends SessionID on choosing the sampler, so the AI conversation
	// id never arrives with it. The snapshot names the session it actually read,
	// which is the link an operator wants in the trail, so fall back to that.
	// The session ops, fs_* and copilot_send name what they acted on in the
	// response rather than the request: the session id, or the conversation
	// (W8-I3).
	sessionID := req.SessionID
	if sessionID == "" && resp.Session != "" {
		sessionID = resp.Session
	}
	if sessionID == "" && resp.Health != nil {
		sessionID = resp.Health.SessionID
	}
	if sessionID == "" && resp.Copilot != nil {
		sessionID = resp.Copilot.ConversationID
	}
	return auditEntry{
		Time:       time.Now().UTC().Format(time.RFC3339Nano),
		Op:         req.Op,
		Actor:      actorForSource(source),
		Source:     source,
		Tool:       toolForRequest(req, source),
		SessionID:  sessionID,
		Host:       req.Host,
		JumpPath:   strings.Join(resp.JumpPath, ","),
		Command:    command,
		Local:      local,
		Remote:     remote,
		Elevated:   resp.Elevated,
		Approval:   resp.Approval,
		OK:         resp.OK,
		ExitCode:   code,
		ErrorCode:  errCode,
		DurationMs: resp.DurationMs,
		Bytes:      resp.Bytes,
	}
}

// actorForSource collapses the four entry points into the two parties the
// audit trail is about: a person, or a model acting for them.
func actorForSource(source string) string {
	switch source {
	case proto.SourceAI, proto.SourceMCP:
		return "ai"
	case proto.SourceServer, proto.SourceTLS:
		// The daemon did it itself (a scheduled run, a pairing attempt): no
		// person pressed anything (#522: a scheduled run is source=server,
		// actor=system).
		return "system"
	default:
		return "human"
	}
}

// toolForRequest records the AI/MCP tool name when the caller did not supply
// one. Human CLI/GUI actions have no tool label: the op is the action.
func toolForRequest(req proto.Request, source string) string {
	if req.Tool != "" {
		return req.Tool
	}
	if source != proto.SourceAI && source != proto.SourceMCP {
		return ""
	}
	switch req.Op {
	case proto.OpExec:
		return "ssh_exec"
	case proto.OpUpload:
		return "ssh_upload"
	case proto.OpDownload:
		return "ssh_download"
	case proto.OpPing:
		return "ssh_ping"
	case proto.OpHosts:
		return "ssh_hosts"
	default:
		return req.Op
	}
}

func envInt64(name string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func envDuration(name string, def, unit time.Duration) time.Duration {
	n := envInt64(name, int64(def/unit))
	return time.Duration(n) * unit
}

func envBool(name string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
