package proto

// OpCopilotSend runs one turn of the server-side Copilot loop: the server
// holds the model key (in the vault) and the engine, so the conversation — and
// its transcript — live beside the server's other data.
//
// The caller names a conversation (or lets the server start one) and gives the
// text; the answer is the reply plus the tools the model asked for. Every tool
// call the engine makes is an ordinary operation on this server: same policy,
// same approval gate, same audit trail (source=ai).
//
// The operation is human-only in the capability table: a machine kind may not
// drive the Copilot loop.
const OpCopilotSend = "copilot_send"

// CopilotArgs is the payload of OpCopilotSend (carried in Request.Args).
type CopilotArgs struct {
	// ConversationID continues an existing conversation under
	// <dataDir>/ai-sessions/; empty starts a new one.
	ConversationID string `json:"conversation_id,omitempty"`
	// Text is what the person typed.
	Text string `json:"text"`
}

// CopilotToolCall is one tool the model asked for during the turn, with the
// result the server's own gate produced (a refusal is a result, not a dropped
// call).
type CopilotToolCall struct {
	Name    string `json:"name"`
	Args    string `json:"args,omitempty"`
	Result  string `json:"result,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// CopilotTurn is the answer to OpCopilotSend.
type CopilotTurn struct {
	// ConversationID is the conversation this turn belongs to; a new one is
	// created when the caller sent none. It is the id the transcript is stored
	// under and the one to pass next time.
	ConversationID string `json:"conversation_id"`
	// Reply is the model's text for this turn (tool-call rounds contribute
	// nothing to it).
	Reply string `json:"reply"`
	// ToolCalls lists the tools this turn ran, in order.
	ToolCalls []CopilotToolCall `json:"tool_calls,omitempty"`
	// Messages is how many messages the conversation holds after this turn.
	Messages int `json:"messages,omitempty"`
}
