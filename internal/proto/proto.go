// Package proto defines the wire protocol shared by the hufu-ssh client and
// daemon. The client (what an AI drives) is deliberately dumb: it can only
// describe an *action*, never a credential.
package proto

import "encoding/json"

// Operations understood by the daemon. There is intentionally no "get
// credential" operation, and adding one would defeat the point of hufu-ssh.
const (
	OpExec     = "exec"
	OpUpload   = "upload"
	OpDownload = "download"
	OpHosts    = "hosts"
	OpPing     = "ping"
	OpLock     = "lock"
	// OpAttach turns the connection into an event stream for a front end (the
	// GUI): the daemon pushes approvals and reads decisions back.
	OpAttach = "attach"
	// OpDecide answers a pending approval on an attached connection.
	OpDecide = "decide"
	// OpHealth returns a HealthSnapshot for one host (or the most recently
	// active session). A3 implements the sampler behind it.
	OpHealth = "health"
	// OpAlertsQuery reads the recorded alert state changes (the alerts store).
	// Read-only, needs the read capability.
	OpAlertsQuery = "alerts_query"
)

// Operations added when the desktop GUI became a mux client of the daemon
// instead of running an agent in its own process (one protocol: the desktop
// over local IPC, the browser over WebSocket and a paired device over TLS all
// send the same frames and the same op names).
//
// The shared ops (script_*, settings_*, completer_*, ai_session_*,
// policy_*, device_*) are not repeated here: they are named as strings by the
// capability table (internal/opcap) and the shared implementation
// (internal/opstools).
const (
	// OpConfigGet is the sanitized, read-only view of the vault catalogue:
	// defaults, hosts (secrets only as references), ai.*, mcp.*, notify.*,
	// monitor.*, and the catalogue revision. Needs read.
	OpConfigGet = "config_get"
	// OpTempHostSave / Get / Forget / SetPassword / Trust manage the temporary
	// connections the window opened without saving them (daemon memory only).
	OpTempHostSave        = "temp_host_save"
	OpTempHostGet         = "temp_host_get"
	OpTempHostForget      = "temp_host_forget"
	OpTempHostSetPassword = "temp_host_set_password"
	OpTempHostTrust       = "temp_host_trust"
	// OpVaultPasswd re-seals the vault under a new master password (admin,
	// human-only; neither password is ever logged or audited).
	OpVaultPasswd = "vault_passwd"
	// OpHostTest dials a host that is not (or not yet) in the catalogue — the
	// connection form's test button. It is not `ping`: ping needs a saved alias
	// and runs a command over a session channel, while host_test dials an
	// unsaved draft host (TCP, host key, authentication) and returns the code of
	// whatever failed.
	OpHostTest = "host_test"
	// OpOpsStatusGet / Save read and write the ops workbench status file
	// (~/.hufu-ssh/ops-status.json: each host's last checkup conclusion and
	// its history).
	OpOpsStatusGet  = "ops_status_get"
	OpOpsStatusSave = "ops_status_save"
	// OpAISessionSave stores one AI panel conversation (ai_session_list and
	// ai_session_delete read and remove them).
	OpAISessionSave = "ai_session_save"
	// OpAIMemorySave writes the AI's long-term memory file (ai.memory.path of
	// the vault config): the notes the model carries into every conversation,
	// which config_get returns under ai_memory.
	OpAIMemorySave = "ai_memory_save"
	// OpAIModels lists the configured AI provider's models (GET /models with
	// the server's ai.api_key) for the settings page's probe button.
	OpAIModels = "ai_models"
	// OpUploadDir / OpDownloadDir copy a whole local/remote directory tree over
	// the session's SFTP channel; OpWriteString writes one text file (the
	// editor's save); OpFSHome answers the session's home directory (the host's
	// workdir, else the SFTP channel's working directory, else "/") so the file
	// panel opens where it used to. They belong to the fs_* family: the same
	// session argument and the same session capability.
	OpUploadDir   = "upload_dir"
	OpDownloadDir = "download_dir"
	OpWriteString = "write_string"
	OpFSHome      = "fs_home"
	// OpCompleterState is the whole command-completer store snapshot (prefs,
	// abbreviation table, every host's top keys); OpCompleterImport replaces
	// the prefs document in one shot (a migration / full write-back).
	//
	// OpCompleterRecordsGet is the history itself: every host's raw records
	// (what completer_state only aggregates into top keys). OpCompleterRecordAdd
	// records one or more command lines — the window's completer sends each line
	// it records here instead of writing a local file.
	OpCompleterState      = "completer_state"
	OpCompleterImport     = "completer_import"
	OpCompleterRecordsGet = "completer_records_get"
	OpCompleterRecordAdd  = "completer_record_add"
	// OpScriptShow returns one script-library document (runbook, policy pack
	// or profile) as JSON — script_list carries counts only and script_export
	// is a file writer. Read, human-only.
	OpScriptShow    = "script_show"
	OpAISessionRead = "ai_session_read"
	OpPolicyList    = "policy_list"
	OpPolicySave    = "policy_save"
	OpPolicyDelete  = "policy_delete"
	OpDeviceList    = "device_list"
	OpDeviceRevoke  = "device_revoke"
)

// Request sources — the whole set is ai, cli, gui, mcp, server, tls.
//
// The daemon uses a source to pick an approval policy: AI traffic follows
// ai.policy.approval, humans follow the host and defaults policy. That is why
// only the first four may be claimed by a client, and only on the local IPC
// path: ai, cli, gui and mcp are the four entry points a local front end
// reports (an older client that sends nothing is read as cli, see
// SourceOrDefault).
//
// server is written by the daemon itself for its own background events — the
// endpoint guard's endpoint_stolen entry, a monitor worker — and never by a
// client. tls is written for an entry recorded before any device is
// authenticated: a pairing accepted or refused on the TLS listener. Neither
// server nor tls is ever chosen as an approval policy, and neither may appear
// on a post-authenticated request: on the network path the source of a request
// is derived from the authenticated device kind (opcap.SourceFor) and the
// Source field the client sent is ignored.
const (
	SourceAI     = "ai"
	SourceCLI    = "cli"
	SourceGUI    = "gui"
	SourceMCP    = "mcp"
	SourceServer = "server"
	SourceTLS    = "tls"
)

// Event types pushed to attached front ends.
const (
	EventApprovalRequest = "approval_request"
	EventApprovalClosed  = "approval_closed"
)

// Request is a single client -> daemon call.
type Request struct {
	Op       string   `json:"op"`
	Host     string   `json:"host,omitempty"`
	Command  []string `json:"command,omitempty"`
	Local    string   `json:"local,omitempty"`
	Remote   string   `json:"remote,omitempty"`
	Workdir  string   `json:"workdir,omitempty"`
	Timeout  int      `json:"timeout,omitempty"` // seconds, 0 = host/default
	MaxBytes int64    `json:"max_bytes,omitempty"`
	Tail     bool     `json:"tail,omitempty"`
	Mkdir    bool     `json:"mkdir,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Verify   bool     `json:"verify,omitempty"`

	// Elevate asks the daemon to run the command through the host's
	// configured sudo/su policy. The credential stays inside the daemon.
	Elevate bool `json:"elevate,omitempty"`
	// PTY forces a pseudo terminal (needed for su, or sudo with requiretty).
	PTY bool `json:"pty,omitempty"`

	// Role marks an OpAttach front end. "gui" is the desktop window; "agent"
	// is the on-demand agent, which shows approval dialogs itself when no
	// desktop window is running. Empty is treated as "gui", so older
	// attachments keep working.
	Role string `json:"role,omitempty"`

	// Source says who asked: ai, cli, gui or mcp. Empty is treated as cli by
	// client.Call, so older clients keep the human policy.
	Source string `json:"source,omitempty"`
	// Tool and SessionID are optional audit labels. An AI or MCP front end
	// sets them to the tool name (ssh_exec, ...) and the conversation id so
	// the append-only audit trail can link one model turn to the operations
	// it caused. They never carry credentials.
	Tool      string `json:"tool,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// RequireApproval asks the daemon to put a human in the loop for this one
	// request even when the host and AI approval policies are quiet. The safe
	// wrappers set it for the run that actually changes something, so
	// "confirm=true" can never mean "no approval needed". It is only honoured
	// for requests that reach the approval gate; it can never lower the policy.
	RequireApproval bool `json:"require_approval,omitempty"`
	// Samples is how many points OpSample collects (default 3).
	Samples int `json:"samples,omitempty"`
	// Interval is the spacing between OpSample points, in seconds (default
	// 10).
	Interval int `json:"interval,omitempty"`

	// OpMonitorHistory query: a named range (realtime | 1h | 24h | 7d | all)
	// or explicit seconds; step_s is the bucket width (0 = chosen from the
	// range). Deleting history is OpMonitorPurge, not a flag here.
	Range  string `json:"range,omitempty"`
	SinceS int64  `json:"since_s,omitempty"`
	UntilS int64  `json:"until_s,omitempty"`
	StepS  int    `json:"step_s,omitempty"`

	// Config is the payload of OpConfigEdit: one catalogue edit (a host, a
	// group, a cluster or a forward). Nothing else reads it.
	Config *ConfigEdit `json:"config,omitempty"`

	// Job names the job job_get and job_cancel act on. Args is the JSON
	// object the job-producing ops take (cluster_run, runbook_run): the
	// command, the cluster, the runbook, the flags. Both are additive and
	// nothing but the job ops reads them.
	Job  string          `json:"job,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`

	// Audit is the payload of OpAuditQuery: the filters, the format and the
	// page cursor. Nothing else reads it.
	Audit *AuditQuery `json:"audit,omitempty"`

	// Approval and Allow are the payload of the mux-path "decide" op: the
	// approval id being answered and the answer itself (a pointer, so an
	// explicit false is expressible). The legacy attach path answers on its
	// own connection with proto.Decision and does not use them.
	Approval string `json:"approval,omitempty"`
	Allow    *bool  `json:"allow,omitempty"`

	// alerts_query filters (op "alerts_query"): severity (warning|critical)
	// and state (firing|cleared). Host, SinceS and UntilS are the shared
	// fields above; Limit caps the rows returned.
	Severity string `json:"severity,omitempty"`
	State    string `json:"state,omitempty"`
	Limit    int    `json:"limit,omitempty"`

	// Passphrase is the payload of the mux-path "unlock" op: the master
	// passphrase that opens a locked vault. A local IPC connection (the
	// desktop window as a mux client) may always send it — the socket's
	// permissions are the authentication; a paired admin device on the TLS
	// listener may only while server.allow_remote_unlock is on. It is never
	// logged, audited or echoed back; the server also reads it from the raw
	// line.
	Passphrase string `json:"passphrase,omitempty"`
}

// SourceOrDefault maps an empty source to cli. It belongs to the local IPC
// path: on the network path the source is derived from the authenticated
// device kind (opcap.SourceFor) and the Source field a request carries is
// ignored, so a paired machine device cannot ask for the human policy by
// claiming to be a cli.
func (r Request) SourceOrDefault() string {
	if r.Source == "" {
		return SourceCLI
	}
	return r.Source
}

// Attachment roles.
const (
	RoleGUI   = "gui"
	RoleAgent = "agent"
)

// Error codes. The client maps these onto process exit codes so an AI can
// branch without parsing prose.
const (
	ErrUsage      = "usage"
	ErrConfig     = "config"
	ErrDaemonDown = "daemon_unavailable"
	ErrConnect    = "connect_failed"
	ErrAuth       = "auth_failed"
	ErrHostKey    = "host_key_mismatch"
	// ErrUnknownHostKey is a first meeting: the host presented a key that is
	// not pinned anywhere yet. It is its own code — not host_key_mismatch —
	// because nothing is wrong: a front end offers to trust the fingerprint
	// (the Error.HostKey carries it), while a mismatch shows got vs want and
	// asks the human to check.
	ErrUnknownHostKey = "unknown_host_key"
	ErrUnknownHost    = "unknown_host"
	ErrBlocked        = "blocked"
	ErrRemote         = "remote_failed"
	ErrTransfer       = "transfer_failed"
	ErrTimeout        = "timeout"
	ErrPathDenied     = "path_denied"
	ErrUnsupported    = "unsupported"
	ErrElevation      = "elevation_failed"
	ErrElevDenied     = "elevation_denied"
	// ErrApprovalDenied: a human said no.
	ErrApprovalDenied = "approval_denied"
	// ErrApprovalTimeout: nobody answered in time.
	ErrApprovalTimeout = "approval_timeout"
	// ErrApprovalUnavailable: approval is required but no front end is attached.
	ErrApprovalUnavailable = "approval_unavailable"
	// ErrAlreadyDecided: the approval was already answered (or timed out)
	// before this answer arrived. First answer wins.
	ErrAlreadyDecided = "approval_already_decided"
	// ErrConfigStale: a config_edit carried if_rev but the catalogue has moved
	// on since (another writer saved first). The response carries the current
	// rev beside the error; the edit was not applied.
	ErrConfigStale = "config_stale"
	ErrInternal    = "internal"
	ErrLocked      = "locked"
	// ErrUnlockRequired: the vault is locked and nobody could be asked for
	// the master password (no window, no terminal, no askpass helper).
	ErrUnlockRequired = "unlock_required"
)

// Error is the machine readable failure payload.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Host    string `json:"host,omitempty"`
	// HostKey carries the structured host-key facts when Code is
	// ErrUnknownHostKey or ErrHostKey: a front end needs to know WHICH
	// fingerprint to pin (HostKey.Fingerprint) or WHICH key was presented and
	// which was pinned (HostKey.Got / HostKey.Want) to draw the trust dialog
	// without parsing the message text.
	HostKey *HostKeyInfo `json:"host_key,omitempty"`
}

// HostKeyInfo is the structured host-key detail of an unknown_host_key or
// host_key_mismatch refusal. Fingerprint is set for a first meeting (the
// fingerprint the host presented); Got and Want are set for a mismatch.
// Host is the host:port the key belongs to.
type HostKeyInfo struct {
	Host        string `json:"host,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Got         string `json:"got,omitempty"`
	Want        string `json:"want,omitempty"`
}

// Approval is a request for a human decision, pushed to attached front ends.
type Approval struct {
	ID       string `json:"id"`
	Op       string `json:"op"`
	Host     string `json:"host"`
	Command  string `json:"command,omitempty"`
	Local    string `json:"local,omitempty"`
	Remote   string `json:"remote,omitempty"`
	Elevated bool   `json:"elevated,omitempty"`
	Reason   string `json:"reason,omitempty"`
	TimeoutS int    `json:"timeout_s,omitempty"`
	// Source is the request source that triggered the approval, so the
	// window can label AI and human actions differently.
	Source string `json:"source,omitempty"`
}

// Event is one message on an attached connection, and the payload of an
// approvals-topic event on the mux path (approval_request / approval_closed).
type Event struct {
	Type     string    `json:"type"`
	ID       string    `json:"id,omitempty"`
	Approval *Approval `json:"approval,omitempty"`
	// By and Decision are set on approval_closed only: who answered
	// ("device_id:device_name", or "local" for a local attached front end) and
	// what they said ("allow" or "deny").
	By       string `json:"by,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// Decision answers an approval from a front end.
type Decision struct {
	Op    string `json:"op"`
	ID    string `json:"id"`
	Allow bool   `json:"allow"`
}

// HostInfo is the non-secret view of a configured host.
type HostInfo struct {
	Alias   string `json:"alias"`
	Addr    string `json:"addr"`
	User    string `json:"user"`
	Auth    string `json:"auth"`
	HostKey string `json:"host_key,omitempty"`
	Workdir string `json:"workdir,omitempty"`
	// Elevate is the configured privilege mode ("sudo", "su") or empty.
	Elevate string `json:"elevate,omitempty"`
	// Group is the display group, empty when ungrouped.
	Group    string   `json:"group,omitempty"`
	Favorite bool     `json:"favorite,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Notes    string   `json:"notes,omitempty"`
	Jump     []string `json:"jump,omitempty"`
	// Temporary marks a connection the window opened without saving it: it
	// lives in the daemon's memory, not in the catalogue, and disappears when
	// its last session closes. An AI reading ssh_hosts needs to know that a
	// host it sees now may be gone in the next turn.
	Temporary bool `json:"temporary,omitempty"`
	// AI, AIConfirm and AIConfirmWindow are the effective per-host AI
	// switches (「允许 AI 操作」/「AI 连接时需要确认」): AI is "allow" or
	// "deny"; AIConfirm says whether a human is asked before the AI connects;
	// AIConfirmWindow is the effective confirmation window in seconds. A
	// window of 0 (an older daemon) means the default 15 minutes.
	AI              string `json:"ai,omitempty"`
	AIConfirm       bool   `json:"ai_confirm,omitempty"`
	AIConfirmWindow int    `json:"ai_confirm_window,omitempty"`
}

// Response is a single daemon -> client reply.
type Response struct {
	OK       bool   `json:"ok"`
	Action   string `json:"action,omitempty"`
	Host     string `json:"host,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	// Rev is the catalogue revision the reply was read or written at: set on
	// OpHosts (hosts and clusters travel together), on a successful
	// config_edit and beside a config_stale refusal. Nil where it means
	// nothing. A pointer so rev 0 is still written.
	Rev *int64 `json:"rev,omitempty"`

	Stdout      string `json:"stdout,omitempty"`
	Stderr      string `json:"stderr,omitempty"`
	StdoutBytes int64  `json:"stdout_bytes,omitempty"`
	StderrBytes int64  `json:"stderr_bytes,omitempty"`
	// Truncated answers a replay that had to start later than the caller
	// asked for (attach_session: since_seq pointed before the oldest byte the
	// session still holds).
	Truncated bool `json:"truncated,omitempty"`

	// Session, Writer and SeqFrom are the answers of the session ops (#392).
	// They are optional and additive: an older client ignores them, and no
	// session value is ever smuggled through Remote.
	//
	//	session_open   -> Session, Writer (true: this connection holds the
	//	                  write lease)
	//	attach_session -> Session, Writer, SeqFrom (+ Truncated when the
	//	                  replay starts later than since_seq asked for)
	//	session_lease  -> Session, Writer
	//
	// Writer is a *bool so that false (attached read-only) is distinguishable
	// from "this op does not report the lease".
	Session string `json:"session,omitempty"`
	Writer  *bool  `json:"writer,omitempty"`
	SeqFrom int64  `json:"seq_from,omitempty"`

	// Job is the id a job-producing op answers with (cluster_run,
	// runbook_run): the work runs on the server from there on. Jobs is what
	// job_get, job_list and job_cancel answer with (its first element is the
	// job the request named). Both are additive (#154).
	Job string `json:"job,omitempty"`
	// ForwardID and Forwards answer the forward_* ops (design W3-A4).
	ForwardID string        `json:"forward_id,omitempty"`
	Forwards  []ForwardInfo `json:"forwards,omitempty"`
	Jobs      []JobInfo     `json:"jobs,omitempty"`

	// JumpPath is the ProxyJump chain used for this request, oldest hop first.
	// It is also written to the audit entry.
	JumpPath []string `json:"jump_path,omitempty"`

	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	Sha256 string `json:"sha256,omitempty"`

	// Elevated is true when the command ran through sudo/su, Merged when a PTY
	// combined stderr into stdout.
	Elevated    bool   `json:"elevated,omitempty"`
	ElevateMode string `json:"elevate_mode,omitempty"`
	Merged      bool   `json:"merged,omitempty"`
	// Approval is "" when the policy did not ask, else approved, denied,
	// timeout or unavailable.
	Approval string `json:"approval,omitempty"`

	Hosts  []HostInfo      `json:"hosts,omitempty"`
	Health *HealthSnapshot `json:"health,omitempty"`
	// Clusters is the answer to OpHosts: the configured clusters in name
	// order, each with its members resolved against the catalogue.
	Clusters []ClusterInfo `json:"clusters,omitempty"`
	// Monitor is the answer to OpMonitorHistory and OpMonitorPurge only;
	// other ops leave it nil.
	Monitor *MonitorHistory `json:"monitor,omitempty"`
	// Approvals is the answer to approval_list: every approval still waiting
	// for an answer, oldest first. Other ops leave it nil.
	Approvals []Approval `json:"approvals,omitempty"`
	// Alerts is the answer to alerts_query: recorded alert state changes
	// (firing and cleared), oldest first.
	Alerts []AlertEvent `json:"alerts,omitempty"`
	// Schedules is the answer to schedule_list and schedule_save: the saved
	// schedules with what their last slot came to (#522).
	Schedules []ScheduleInfo `json:"schedules,omitempty"`
	// Config is the answer to OpConfigEdit: the action applied and a one-line
	// summary of what changed.
	Config *ConfigEditResult `json:"config,omitempty"`
	// Audit is the answer to OpAuditQuery: one page of the trail.
	Audit *AuditPage `json:"audit,omitempty"`
	// Copilot is the answer to OpCopilotSend: the conversation id, the reply
	// text and the tools the turn ran.
	Copilot *CopilotTurn `json:"copilot,omitempty"`
	// Files is the answer to fs_list (the directory's entries) and fs_stat
	// (that one entry): the remote files a session's SFTP channel reported
	// (design #117).
	Files []FSFile `json:"files,omitempty"`
	// Data is the JSON answer of the ops whose reply is one JSON document
	// instead of a dedicated field: config_get (the sanitized catalogue),
	// temp_host_get / temp_host_trust (the temporary host spec),
	// ops_status_get (the ops-status.json document), ai_session_read (one saved
	// conversation), policy_list (the command policy and the built-in set),
	// device_list (the device ledger), ai_session_save and the shared ops
	// (script_*, settings_*, completer_*), whose payload is the shared ops
	// package's own JSON result. Nil for every other op.
	Data json.RawMessage `json:"data,omitempty"`

	DurationMs int64  `json:"duration_ms"`
	Error      *Error `json:"error,omitempty"`
}

// Process exit codes. Stable contract for agents.
const (
	ExitOK       = 0
	ExitUsage    = 1
	ExitConnect  = 2
	ExitRemote   = 3
	ExitTransfer = 4
	ExitBlocked  = 5
	ExitDaemon   = 6
	ExitTimeout  = 124
)

// ExitCodeFor maps a response onto a process exit code.
func (r Response) ExitCodeFor() int {
	if r.Error == nil {
		if r.ExitCode != nil && *r.ExitCode != 0 {
			return ExitRemote
		}
		return ExitOK
	}
	switch r.Error.Code {
	case ErrUsage, ErrConfig, ErrUnknownHost, ErrUnsupported:
		return ExitUsage
	case ErrDaemonDown:
		return ExitDaemon
	case ErrLocked, ErrHostKey, ErrUnknownHostKey, ErrAuth, ErrConnect, ErrUnlockRequired:
		return ExitConnect
	case ErrBlocked, ErrPathDenied, ErrElevDenied,
		ErrApprovalDenied, ErrApprovalUnavailable:
		return ExitBlocked
	case ErrElevation:
		return ExitConnect
	case ErrTransfer:
		return ExitTransfer
	case ErrTimeout, ErrApprovalTimeout:
		return ExitTimeout
	default:
		return ExitUsage
	}
}

// AlertEvent is one recorded alert state change: the row the alerts store
// keeps (alerts-YYYY-MM-DD.jsonl.gz) and the shape alerts_query returns.
type AlertEvent struct {
	TS        string        `json:"ts"`
	Host      string        `json:"host"`
	Kind      string        `json:"kind"`
	Target    string        `json:"target,omitempty"`
	Severity  string        `json:"severity"`
	Value     float64       `json:"value,omitempty"`
	Message   string        `json:"message"`
	State     string        `json:"state"` // firing | cleared
	FirstAt   string        `json:"first_at,omitempty"`
	ClearedAt *string       `json:"cleared_at"`
	Trigger   *AlertTrigger `json:"trigger,omitempty"`
	Source    string        `json:"source,omitempty"`
}

// AlertTrigger says which connection produced the sample the alert was judged
// on: a paired client device, or the server's own monitor worker.
type AlertTrigger struct {
	ClientID   string `json:"client_id"`
	ClientName string `json:"client_name"`
	User       string `json:"user"`
}
