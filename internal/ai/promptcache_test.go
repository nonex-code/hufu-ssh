package ai

import (
	"context"
	"strings"
	"sync"
	"testing"

	gocel "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/model"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// captureModel records every message list a provider call receives, so the
// test can compare the request prefixes of two turns byte for byte.
type captureModel struct {
	mu   sync.Mutex
	reqs [][]*model.Message
}

func (m *captureModel) CountTokens(context.Context, []*model.Message, ...model.GenOption) (int, error) {
	return 1, nil
}

func (m *captureModel) Generate(context.Context, []*model.Message, ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return model.NewAssistantMessage(""), &model.TokenUsage{}, nil
}

func (m *captureModel) Stream(_ context.Context, msgs []*model.Message, _ ...model.GenOption) (model.StreamReader, error) {
	cp := make([]*model.Message, len(msgs))
	copy(cp, msgs)
	m.mu.Lock()
	m.reqs = append(m.reqs, cp)
	m.mu.Unlock()
	return &chunkStream{chunks: []string{"好的"}}, nil
}

// The prompt cache of a provider keys on the request prefix. This pins the two
// properties that keep it hitting: the system charter (the first message) is
// byte-identical from turn to turn, and the turn's dynamic context rides at the
// very end as one temporary user message, so everything before it — system
// charter, tool schemas and the whole history — is the same prefix the previous
// request already sent. The context is snapshotted once per turn and never
// enters the transcript.
func TestSystemPromptStaysConstantAndContextRidesAtTheTail(t *testing.T) {
	m := &captureModel{}
	agent, err := gocel.New(gocel.WithModel(m), gocel.WithSystemPrompt("STATIC CHARTER"))
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	ctxCalls := 0
	provider := func() string {
		ctxCalls++
		return "## 活跃主机\nalias: prod"
	}

	// Turn one, the way the window runs it: a fresh session per turn seeded
	// with the saved transcript.
	s1 := newSession(agent, config.AIConfig{}, "STATIC CHARTER", provider)
	if err := s1.Send(context.Background(), "第一问"); err != nil {
		t.Fatalf("Send turn 1: %v", err)
	}
	if got := drainTurn(t, s1); got != "好的" {
		t.Fatalf("turn 1 text = %q", got)
	}
	saved := s1.Snapshot()
	s1.Close()

	// Turn two continues from the saved transcript.
	s2 := newSession(agent, config.AIConfig{}, "STATIC CHARTER", provider)
	s2.conv.Append(model.CloneMessages(saved)...)
	if err := s2.Send(context.Background(), "第二问"); err != nil {
		t.Fatalf("Send turn 2: %v", err)
	}
	if got := drainTurn(t, s2); got != "好的" {
		t.Fatalf("turn 2 text = %q", got)
	}
	defer s2.Close()

	if ctxCalls != 2 {
		t.Fatalf("the context provider was called %d times, want 2 (one snapshot per turn)", ctxCalls)
	}
	if len(m.reqs) != 2 {
		t.Fatalf("the model was called %d times, want 2", len(m.reqs))
	}

	first, second := m.reqs[0], m.reqs[1]
	// The system charter is the first message and does not change.
	if first[0].Role != model.RoleSystem || first[0].Content != "STATIC CHARTER" {
		t.Fatalf("first message is not the static system charter: %+v", first[0])
	}
	if second[0].Role != model.RoleSystem || second[0].Content != first[0].Content {
		t.Fatalf("the system prompt changed between turns: %q then %q", first[0].Content, second[0].Content)
	}
	// The dynamic context is the last message of each request, as a user message.
	for i, req := range [][]*model.Message{first, second} {
		last := req[len(req)-1]
		if last.Role != model.RoleUser || !strings.HasPrefix(last.Content, "## 当前上下文\n") || !strings.Contains(last.Content, "alias: prod") {
			t.Fatalf("request %d: the turn context is not the trailing user message: %+v", i+1, last)
		}
	}
	// Everything before the temporary tail is the cached prefix: the second
	// request starts with the first request minus that tail (the first turn's
	// messages were saved and restored unchanged).
	tail := len(first) - 1
	for i := 0; i < tail; i++ {
		if i >= len(second) {
			t.Fatalf("the second request is shorter than the first request's prefix (%d < %d)", len(second), tail)
		}
		if second[i].Role != first[i].Role || second[i].Content != first[i].Content {
			t.Fatalf("request prefix changed at message %d: %s %q -> %s %q",
				i, first[i].Role, first[i].Content, second[i].Role, second[i].Content)
		}
	}
	// The temporary message never entered the transcript, so a saved session
	// and the next turn's history stay clean.
	transcript := s2.Snapshot()
	if len(transcript) == 0 {
		t.Fatal("the transcript is empty after two turns")
	}
	for _, msg := range transcript {
		if strings.Contains(msg.Content, "## 当前上下文") {
			t.Fatalf("the turn context leaked into the transcript: %+v", msg)
		}
	}
	// After the turn the snapshot is cleared: the conversation's own context
	// carries no temporary message.
	for _, msg := range s2.conv.Context(context.Background()) {
		if strings.Contains(msg.Content, "## 当前上下文") {
			t.Fatalf("the turn context is still in the context after the turn: %+v", msg)
		}
	}
}
