package ai

import (
	"context"
	"iter"
	"sync"
	"time"

	"github.com/go-gocel/gocel"
	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"
	"github.com/nonex-code/ai-ssh/internal/config"
)

// FrameDelta is one atomic change the UI should apply to the message list.
type FrameDelta struct {
	AppendText    string
	ToolCallStart *ToolCallStart
	ToolCallEnd   *ToolCallEnd
	Done          bool
	Err           error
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
	agent *gocel.Agent
	conv  contract.Conversation
	cfg   config.AIConfig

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

func newSession(agent *gocel.Agent, cfg config.AIConfig) *Session {
	return &Session{
		agent:  agent,
		conv:   agent.NewConversation(),
		cfg:    cfg,
		deltas: make(chan FrameDelta, 128),
		done:   make(chan struct{}),
	}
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

	input := protocol.AgentInput{
		Messages:   []*protocol.Message{protocol.NewUserMessage(userText)},
		StreamMode: true,
	}

	go func() {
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

		// Subscribe to frames via the channel before calling RunTurn.
		frames := s.agent.Channel().Events(ctx)

		// Run the turn in a goroutine so we can consume frames.
		turnDone := make(chan *protocol.Result, 1)
		go func() {
			result, _ := s.agent.RunTurn(ctx, s.conv, input)
			turnDone <- result
		}()

		// Consume frames until the turn is done.
		s.consumeFrames(ctx, frames, turnDone)
	}()

	return nil
}

// consumeFrames reads frames from the iterator and converts them to
// FrameDelta values.
func (s *Session) consumeFrames(ctx context.Context, frames iter.Seq[*protocol.Frame], turnDone <-chan *protocol.Result) {
	turnFinished := false
	toolStarts := make(map[string]time.Time)

	// Bridge iter.Seq to a channel so we can select on it.
	frameCh := make(chan *protocol.Frame, 8)
	go func() {
		for frame := range frames {
			select {
			case frameCh <- frame:
			case <-ctx.Done():
				return
			}
		}
		close(frameCh)
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case result := <-turnDone:
			turnFinished = true
			_ = result
		case frame, ok := <-frameCh:
			if !ok {
				return
			}
			s.processFrame(frame, toolStarts)
		}

		if turnFinished && len(frameCh) == 0 {
			// Brief drain: if no more frames immediately available, we're done.
			select {
			case frame, ok := <-frameCh:
				if ok {
					s.processFrame(frame, toolStarts)
					continue
				}
				return
			default:
				return
			}
		}
	}
}

func (s *Session) processFrame(frame *protocol.Frame, toolStarts map[string]time.Time) {
	switch frame.Kind {
	case protocol.FrameOutput:
		if frame.Content != "" {
			select {
			case s.deltas <- FrameDelta{AppendText: frame.Content}:
			default:
			}
		}

	case protocol.FrameMark:
		switch frame.Mark {
		case protocol.MarkToolCall:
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

		case protocol.MarkToolResult:
			dur := time.Since(toolStarts[frame.ToolCallID])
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
		}
	}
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