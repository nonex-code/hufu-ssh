package ai

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	gocel "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/conversation"
	"github.com/go-gocel/gocel/event"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// FrameDelta is one atomic change the UI should apply to the message list.
type FrameDelta struct {
	AppendText    string
	Reasoning     string
	ToolOutput    string
	Event         *SessionEvent
	ToolCallStart *ToolCallStart
	ToolCallEnd   *ToolCallEnd
	Done          bool
	Err           error
}

// SessionEvent is a non-token marker worth showing in the assistant's folded
// event list: an asynchronous notice, a policy decision, or a request for a
// human. Lifecycle markers (agent/step start and end) are intentionally
// dropped: they describe the framework loop, not the conversation.
type SessionEvent struct {
	Kind string // "notice" | "decision" | "interrupt"
	Text string
}

// ToolCallStart is emitted when the model invokes a tool.
type ToolCallStart struct {
	ID   string
	Name string
	Args string
}

// ToolCallEnd is emitted when a tool returns.
type ToolCallEnd struct {
	ID       string
	Name     string
	Result   string
	Duration time.Duration
	IsError  bool
}

// Session is one conversation between the user and the AI.
type Session struct {
	agent        *gocel.Agent
	conv         conversation.Conversation
	ctxConv      *ctxConversation
	cfg          config.AIConfig
	systemPrompt string
	ctxProvider  ContextProvider

	mu       sync.Mutex
	messages []SessionMessage
	running  bool
	deltas   chan FrameDelta
	cancel   context.CancelFunc
	done     chan struct{} // closed when send goroutine exits
}

// ctxConversation wraps the window conversation and appends this turn's
// dynamic context as one temporary user message at the END of the context the
// model receives — never appended to the conversation itself.
//
// Why at the end: a provider's prompt prefix cache keys on the request prefix.
// The system charter is the first message and the tool schemas follow it; if
// the per-turn context (active host, terminal state, last command, health
// summary) were merged into the system prompt, that prefix would change every
// turn and every step and every cached prefix would miss. Appending the
// context last leaves system + tools + history byte-identical, so the cache
// keeps hitting on everything except the tail.
//
// Because the message is never appended to the window it does not enter the
// transcript, the compaction boundary or a saved session: Transcript,
// Compaction and Restore are forwarded to the window unchanged.
type ctxConversation struct {
	conversation.Conversation
	mu  sync.Mutex
	ctx string // this turn's snapshot; "" = append nothing
}

// set replaces the turn's snapshot; "" clears it (at turn end).
func (c *ctxConversation) set(s string) {
	c.mu.Lock()
	c.ctx = s
	c.mu.Unlock()
}

// snapshot returns the current turn's context text ("" when none).
func (c *ctxConversation) snapshot() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx
}

// Context returns the conversation's model context (system charter first,
// then the bounded history) with this turn's dynamic context appended as the
// last user message. An empty snapshot returns the conversation's own context
// untouched.
func (c *ctxConversation) Context(ctx context.Context) []*model.Message {
	base := c.Conversation.Context(ctx)
	s := c.snapshot()
	if s == "" {
		return base
	}
	out := make([]*model.Message, 0, len(base)+1)
	out = append(out, base...)
	out = append(out, model.NewUserMessage("## 当前上下文\n"+s))
	return out
}

// Transcript forwards the window's own transcript, so Snapshot() and a saved
// session never see the temporary context message.
func (c *ctxConversation) Transcript() []*model.Message {
	if t, ok := c.Conversation.(interface{ Transcript() []*model.Message }); ok {
		return t.Transcript()
	}
	return nil
}

// Compaction forwards the window's compaction checkpoint.
func (c *ctxConversation) Compaction() *window.Compaction {
	if w, ok := c.Conversation.(interface{ Compaction() *window.Compaction }); ok {
		return w.Compaction()
	}
	return nil
}

// Restore forwards a saved checkpoint to the window.
func (c *ctxConversation) Restore(cp *window.Compaction) {
	if w, ok := c.Conversation.(interface{ Restore(*window.Compaction) }); ok {
		w.Restore(cp)
	}
}

// SessionMessage is a UI-agnostic message in the session log.
type SessionMessage struct {
	Role      string // "user" | "ai" | "tool"
	Text      string
	Done      bool
	ToolCalls []SessionToolCall
}

// SessionToolCall records one tool invocation within a message.
type SessionToolCall struct {
	ID       string
	Name     string
	Args     string
	Result   string
	Duration time.Duration
	IsError  bool
	Running  bool
}

func newSession(agent *gocel.Agent, cfg config.AIConfig, systemPrompt string, providers ...ContextProvider) *Session {
	var provider ContextProvider
	if len(providers) > 0 {
		provider = providers[0]
	}
	conv := &ctxConversation{Conversation: agent.NewConversation()}
	return &Session{
		agent:        agent,
		conv:         conv,
		ctxConv:      conv,
		cfg:          cfg,
		systemPrompt: systemPrompt,
		ctxProvider:  provider,
		deltas:       make(chan FrameDelta, 128),
		done:         make(chan struct{}),
	}
}

// turnContext snapshots this turn's dynamic context: the active host, the
// terminal state, the last command and the health summary the window supplies.
// It is sent as a temporary user message at the end of the model context (see
// ctxConversation) instead of being merged into the system prompt, so the
// cached request prefix (system charter + tool schemas + history) stays the
// same every turn and every step. Empty when there is nothing to say.
func (s *Session) turnContext() string {
	if s.ctxProvider == nil {
		return ""
	}
	ctx := strings.TrimSpace(s.ctxProvider())
	if ctx == "" {
		return ""
	}
	return TruncateContext(ctx, MaxContextBytes)
}

// Send submits a user message and runs one turn asynchronously.
// Deltas flow to the UI via the Deltas() channel.
func (s *Session) Send(ctx context.Context, userText string) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil // already running
	}
	s.messages = append(s.messages, SessionMessage{Role: "user", Text: userText, Done: true})
	s.running = true
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel

	// The channel replays its ring to every subscriber, and a session
	// subscribes once per turn. Frames at or below this watermark were
	// published by earlier turns; without the cut-off the new answer would
	// begin with the previous answers' text, rendering the conversation twice.
	startSeq := s.agent.Channel().Seq()

	input := s.agent.TurnInput(userText)
	input.StreamMode = true
	// The system charter is the request's prefix and must not change between
	// turns or steps: a provider's prompt prefix cache keys on it. This turn's
	// dynamic context is snapshotted once, here, and travels as a temporary
	// message at the end of the model context (ctxConversation), so every step
	// of the turn sends the same text and the prefix stays byte-identical.
	input.SystemPrompt = s.systemPrompt
	if s.ctxConv != nil {
		s.ctxConv.set(s.turnContext())
	}

	go func() {
		defer cancel()
		defer func() {
			if s.ctxConv != nil {
				s.ctxConv.set("") // the turn is over: the context message goes with it
			}
			s.mu.Lock()
			s.running = false
			if len(s.messages) > 0 && s.messages[len(s.messages)-1].Role == "ai" {
				s.messages[len(s.messages)-1].Done = true
			}
			s.mu.Unlock()
			select {
			case s.deltas <- FrameDelta{Done: true}:
			default:
			}
			close(s.done)
		}()

		s.consumeFrames(ctx, input, startSeq)
	}()

	return nil
}

// consumeFrames runs one turn and emits a FrameDelta for each of its frames.
// It ignores frames up to startSeq, the channel's replay watermark when the
// turn began.
func (s *Session) consumeFrames(ctx context.Context, input gocel.Input, startSeq uint64) {
	turnDone := make(chan struct{})
	runErr := make(chan error, 1)
	go func() {
		defer close(turnDone)
		res, _ := s.agent.RunTurn(ctx, s.conv, input)
		if res == nil {
			runErr <- nil
			return
		}
		runErr <- res.Err
	}()

	// RunTurn publishes every frame before it returns, and Events keeps them
	// per subscriber. Cancel the iterator at turn end so it drains what it
	// still holds and ends: Events otherwise waits for the run to cancel it,
	// and the last frames would never be read.
	iterCtx, stopIter := context.WithCancel(ctx)
	defer stopIter()
	go func() {
		select {
		case <-turnDone:
			stopIter()
		case <-ctx.Done():
		}
	}()

	toolStarts := make(map[string]time.Time)
	// The channel stamps the sequence number on its envelope, not on the
	// frame payload, so the watermark is read from the envelope before the
	// payload is unwrapped.
	for ev := range s.agent.Channel().Events(iterCtx) {
		if ev.Seq <= startSeq {
			continue
		}
		frame, ok := ev.Payload.(*event.Frame)
		if !ok {
			continue
		}
		s.processFrame(frame, toolStarts)
	}

	// A failed turn reports through Result.Err, never through a frame: without
	// this the UI would end the turn with a silent empty answer. A canceled
	// turn is the user's own Stop, not an error. When ctx was canceled first the
	// run has not returned yet, so there is nothing to report.
	select {
	case err := <-runErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			select {
			case s.deltas <- FrameDelta{Err: err}:
			default:
			}
		}
	default:
	}
}

func (s *Session) processFrame(frame *event.Frame, toolStarts map[string]time.Time) {
	switch frame.Kind {
	case event.FrameOutput:
		if frame.Content == "" {
			return
		}
		delta := FrameDelta{}
		switch frame.Style {
		case event.StyleReasoning:
			delta.Reasoning = frame.Content
		case event.StyleToolOutput:
			delta.ToolOutput = frame.Content
		default:
			delta.AppendText = frame.Content
		}
		select {
		case s.deltas <- delta:
		default:
		}

	case event.FrameMark:
		switch frame.Mark {
		case event.MarkToolCall:
			toolStarts[frame.ToolCallID] = time.Now()
			s.mu.Lock()
			s.messages = append(s.messages, SessionMessage{
				Role: "tool",
				ToolCalls: []SessionToolCall{{
					ID:      frame.ToolCallID,
					Name:    frame.ToolName,
					Args:    frame.ToolArgs,
					Running: true,
				}},
			})
			s.mu.Unlock()
			select {
			case s.deltas <- FrameDelta{
				ToolCallStart: &ToolCallStart{
					ID:   frame.ToolCallID,
					Name: frame.ToolName,
					Args: frame.ToolArgs,
				},
			}:
			default:
			}

		case event.MarkToolResult:
			dur := time.Duration(0)
			if start, ok := toolStarts[frame.ToolCallID]; ok {
				dur = time.Since(start)
			}
			isErr := frame.Error != nil
			result := frame.Content
			if isErr {
				result = frame.Error.Error()
			}
			s.mu.Lock()
			for i := len(s.messages) - 1; i >= 0; i-- {
				msg := &s.messages[i]
				for j := range msg.ToolCalls {
					if msg.ToolCalls[j].ID == frame.ToolCallID {
						msg.ToolCalls[j].Running = false
						msg.ToolCalls[j].Result = result
						msg.ToolCalls[j].Duration = dur
						msg.ToolCalls[j].IsError = isErr
						break
					}
				}
			}
			s.mu.Unlock()
			select {
			case s.deltas <- FrameDelta{
				ToolCallEnd: &ToolCallEnd{
					ID:       frame.ToolCallID,
					Name:     frame.ToolName,
					Result:   result,
					Duration: dur,
					IsError:  isErr,
				},
			}:
			default:
			}
		default:
			if ev := sessionEvent(frame); ev != nil {
				select {
				case s.deltas <- FrameDelta{Event: ev}:
				default:
				}
			}
		}
	}
}

// sessionEvent turns the marker kinds a reader should see into display data.
func sessionEvent(frame *event.Frame) *SessionEvent {
	switch frame.Mark {
	case event.MarkNotice:
		if n := frame.Notice; n != nil {
			text := n.Label
			if text == "" {
				text = n.ID
			}
			if n.Status != "" {
				text += " · " + n.Status
			}
			if n.Err != "" {
				text += " · " + n.Err
			}
			return &SessionEvent{Kind: "notice", Text: text}
		}
	case event.MarkDecision:
		if d := frame.Decision; d != nil {
			text := d.Tool
			if d.Decision != "" {
				text += " · " + d.Decision
			}
			if d.Reason != "" {
				text += " · " + d.Reason
			}
			return &SessionEvent{Kind: "decision", Text: text}
		}
	case event.MarkInterrupt:
		text := frame.Content
		if text == "" {
			text = frame.ToolName
		}
		return &SessionEvent{Kind: "interrupt", Text: text}
	}
	return nil
}

// Snapshot returns the conversation's full transcript for saving. The
// window conversation owns it; fall back to its bounded context for other
// implementations.
func (s *Session) Snapshot() []*model.Message {
	if t, ok := s.conv.(interface{ Transcript() []*model.Message }); ok {
		return model.CloneMessages(t.Transcript())
	}
	return model.CloneMessages(s.conv.Context(context.Background()))
}

// Checkpoint returns the conversation's compaction checkpoint: the summary
// that stands in for the rounds the window elided, and the boundary from which
// messages are kept verbatim. It is session state the host persists next to the
// transcript — restoring the transcript alone would drop the summary and resend
// every elided round.
func (s *Session) Checkpoint() *window.Compaction {
	c, ok := s.conv.(interface{ Compaction() *window.Compaction })
	if !ok {
		return nil
	}
	return c.Compaction()
}

// Deltas returns the channel the UI reads for frame deltas.
func (s *Session) Deltas() <-chan FrameDelta { return s.deltas }

// Running reports whether a turn is in progress.
func (s *Session) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Stop interrupts a running turn.
func (s *Session) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running && s.cancel != nil {
		s.cancel()
		s.running = false
	}
}

// Close releases the session. Blocks until the send goroutine exits.
func (s *Session) Close() {
	s.Stop()
	<-s.done
	close(s.deltas)
}
