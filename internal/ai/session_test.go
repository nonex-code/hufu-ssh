package ai

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/go-gocel/gocel"
	"github.com/go-gocel/gocel/protocol"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// replayModel answers each streamed turn with the next canned reply, one
// chunk per reply.
type replayModel struct {
	mu      sync.Mutex
	replies []string
	calls   int
}

func (m *replayModel) CountTokens(context.Context, []*protocol.Message, ...protocol.GenOption) (int, error) {
	return 1, nil
}

func (m *replayModel) Generate(context.Context, []*protocol.Message, ...protocol.GenOption) (*protocol.Message, *protocol.TokenUsage, error) {
	return protocol.NewAssistantMessage(""), &protocol.TokenUsage{}, nil
}

func (m *replayModel) Stream(context.Context, []*protocol.Message, ...protocol.GenOption) (protocol.StreamReader, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	reply := ""
	if m.calls < len(m.replies) {
		reply = m.replies[m.calls]
	}
	m.calls++
	return &chunkStream{chunks: []string{reply}}, nil
}

type chunkStream struct{ chunks []string }

func (s *chunkStream) Recv() (*protocol.Message, error) {
	if len(s.chunks) == 0 {
		return nil, io.EOF
	}
	chunk := s.chunks[0]
	s.chunks = s.chunks[1:]
	return &protocol.Message{Role: protocol.RoleAssistant, Content: chunk}, nil
}

func (s *chunkStream) Close() error          { return nil }
func (s *chunkStream) Done() <-chan struct{} { return nil }

// drainTurn collects the AppendText deltas of one turn.
func drainTurn(t *testing.T, s *Session) string {
	t.Helper()
	var text string
	for delta := range s.Deltas() {
		if delta.Done {
			return text
		}
		text += delta.AppendText
	}
	t.Fatal("the delta channel closed before the turn reported Done")
	return ""
}

// TestSessionDoesNotReplayPreviousTurns pins that each Send shows only the
// text of its own turn. The gocel channel replays its ring to every new
// subscriber, and a session subscribes per turn, so without a watermark the
// second answer begins with the first one's text: messages render twice.
func TestSessionDoesNotReplayPreviousTurns(t *testing.T) {
	model := &replayModel{replies: []string{"第一轮回答", "第二轮回答"}}
	agent, err := gocel.New(gocel.WithModel(model))
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}

	first := newSession(agent, config.AIConfig{}, "")
	if err := first.Send(context.Background(), "第一问"); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if got := drainTurn(t, first); got != "第一轮回答" {
		t.Fatalf("first turn text = %q, want %q", got, "第一轮回答")
	}
	first.Close()

	second := newSession(agent, config.AIConfig{}, "")
	if err := second.Send(context.Background(), "第二问"); err != nil {
		t.Fatalf("second Send: %v", err)
	}
	got := drainTurn(t, second)
	second.Close()
	if got != "第二轮回答" {
		t.Fatalf("second turn text = %q, want only %q (the previous turn replayed)", got, "第二轮回答")
	}
}

// TestSessionSplitsFrameStyles pins that reasoning and tool output do not leak
// into the answer's prose, and that meaningful markers become event rows.
func TestSessionSplitsFrameStyles(t *testing.T) {
	s := &Session{deltas: make(chan FrameDelta, 8)}
	starts := map[string]time.Time{}

	s.processFrame(protocol.TokenFrame("answer"), starts)
	if d := <-s.deltas; d.AppendText != "answer" || d.Reasoning != "" || d.ToolOutput != "" {
		t.Fatalf("text delta = %+v", d)
	}

	s.processFrame(protocol.ReasoningFrame("think"), starts)
	if d := <-s.deltas; d.Reasoning != "think" || d.AppendText != "" {
		t.Fatalf("reasoning delta = %+v", d)
	}

	s.processFrame(protocol.StyledOutputFrame("stdout", protocol.StyleToolOutput), starts)
	if d := <-s.deltas; d.ToolOutput != "stdout" || d.AppendText != "" {
		t.Fatalf("tool output delta = %+v", d)
	}

	s.processFrame(protocol.NoticeFrame(&protocol.Notice{Label: "backup", Status: "complete"}), starts)
	if d := <-s.deltas; d.Event == nil || d.Event.Kind != "notice" || d.Event.Text != "backup · complete" {
		t.Fatalf("notice delta = %+v", d)
	}

	s.processFrame(protocol.DecisionFrame(&protocol.DecisionInfo{Tool: "ssh_exec", Decision: "approved"}), starts)
	if d := <-s.deltas; d.Event == nil || d.Event.Kind != "decision" || d.Event.Text != "ssh_exec · approved" {
		t.Fatalf("decision delta = %+v", d)
	}
}
