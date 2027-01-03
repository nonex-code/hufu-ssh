package wire

// Protocol versions. Proto is the version this build speaks; MinProto is the
// oldest client proto it still accepts (see Negotiate). LegacyProto is the
// implicit version of a connection whose first frame is neither a hello nor
// carries an id: the pre-mux one-shot path.
const (
	Proto       = 2
	MinProto    = 2
	LegacyProto = 1
)

// MaxLineBytes is the largest single NDJSON line either side reads or writes,
// not counting the terminating newline. A longer line is refused with
// ErrLineTooLong instead of being buffered; the caller closes the connection.
const MaxLineBytes = 8 << 20

// Protocol capabilities, exchanged as hello's "proto_caps". They describe the
// transport layer only. The seven device capabilities (read, exec, session,
// forward, approve, audit, admin) and the human-only rule are defined in
// internal/serverauth — never here.
const (
	ProtoCapMux       = "mux"
	ProtoCapStream    = "stream"
	ProtoCapSubscribe = "subscribe"
)

// ProtoCaps is the protocol capability set this build implements.
var ProtoCaps = []string{ProtoCapMux, ProtoCapStream, ProtoCapSubscribe}

// Stream values carried in a stream frame's "stream" field. session.closed
// ends a session stream (no data, only reason); job.done ends a job stream.
// There is no "done" frame kind for streams: a stream ends with session.closed,
// job.done, or with the closing of its subscription.
const (
	StreamSessionOut        = "session.out"
	StreamSessionClosed     = "session.closed"
	StreamJobRow            = "job.row"
	StreamJobStep           = "job.step"
	StreamJobDone           = "job.done"
	StreamXfer              = "xfer"
	StreamCopilotDelta      = "copilot.delta"
	StreamCopilotToolCall   = "copilot.tool_call"
	StreamCopilotToolResult = "copilot.tool_result"
	StreamCopilotDone       = "copilot.done"
)

// Streams is the closed list of stream values this build knows. A receiver
// must ignore a value it does not know rather than treat it as an error.
var Streams = []string{
	StreamSessionOut, StreamSessionClosed,
	StreamJobRow, StreamJobStep, StreamJobDone,
	StreamXfer,
	StreamCopilotDelta, StreamCopilotToolCall, StreamCopilotToolResult, StreamCopilotDone,
}

// Subscription topics carried in an event frame's "topic" field. The topic
// decides the payload shape of the event; each topic also has an epoch in
// ServerInfo.Epoch, and a client that sees an epoch move drops its old
// sequence numbers and refetches.
const (
	TopicApprovals = "approvals"
	TopicAlerts    = "alerts"
	TopicJobs      = "jobs"
	TopicAudit     = "audit"
	TopicConfig    = "config"
	TopicSessions  = "sessions"
	TopicMonitor   = "monitor"
	TopicForwards  = "forwards"
)

// Topics is the closed list of subscription topics. A peer ignores a topic it
// does not know (in a subscribe request) or was not subscribed to (in an event),
// so adding one is backward compatible.
//
// Which topics carry events in this build: approvals, alerts, jobs, audit,
// config, sessions and forwards. `monitor` is reserved: subscribing to it is
// accepted (read capability) and it has an epoch like the others, but nothing
// is published on it yet — a client must treat it as a quiet topic, not as a
// stream that is about to speak.
var Topics = []string{
	TopicApprovals, TopicAlerts, TopicJobs, TopicAudit,
	TopicConfig, TopicSessions, TopicMonitor, TopicForwards,
}

// The forwards topic's payload is one forward lifecycle event, forward.started,
// forward.stopped or forward.error, shaped {forward_id, host, kind, listen,
// target, error} — the forward code owns the exact wording. It is a topic
// rather than a stream because a tunnel has no finite end frame: it lives until
// it is stopped or fails. forward_save and forward_delete stay admin-level
// configuration edits (op "config_edit") and are not forwarded events.
