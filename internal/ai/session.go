package ai

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	gocel "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/event"
	"github.com/go-gocel/gocel/loop/conversation"
	react "github.com/go-gocel/gocel/loop/react"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/session"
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
	return &Session{
		agent:        agent,
		conv:         agent.NewConversation(),
		cfg:          cfg,
		systemPrompt: systemPrompt,
		ctxProvider:  provider,
		deltas:       make(chan FrameDelta, 128),
		done:         make(chan struct{}),
	}
}

// turnPrompt adds this turn's dynamic context to the static system prompt.
// The context is per turn, so it never accumulates in the saved transcript.
func (s *Session) turnPrompt() string {
	base := s.systemPrompt
	if s.ctxProvider == nil {
		return base
	}
	ctx := strings.TrimSpace(s.ctxProvider())
	if ctx == "" {
		return base
	}
	ctx = TruncateContext(ctx, MaxContextBytes)
	return JoinContext(base, "## 当前上下文\n"+ctx)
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
	startSeq := s.agent.Seq()

	input := s.agent.TurnInput(userText)
	input.StreamMode = true
	input.SystemPrompt = s.turnPrompt()

	go func() {
		defer cancel()
		defer func() {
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
func (s *Session) consumeFrames(ctx context.Context, input react.AgentInput, startSeq uint64) {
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
func (s *Session) Checkpoint() *session.Compaction {
	c, ok := s.conv.(interface{ Compaction() *session.Compaction })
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
