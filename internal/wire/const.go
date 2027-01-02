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
)

// Topics is the closed list of subscription topics.
var Topics = []string{
	TopicApprovals, TopicAlerts, TopicJobs, TopicAudit,
	TopicConfig, TopicSessions, TopicMonitor,
}
