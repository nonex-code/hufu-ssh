package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gocel/gocel/admission"
	gocel "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/event"
	extcontract "github.com/go-gocel/gocel/extension/contract"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/tools"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/mcpclient"
)

// replayModel answers each streamed turn with the next canned reply, one
// chunk per reply.
type replayModel struct {
	mu      sync.Mutex
	replies []string
	calls   int
}

func (m *replayModel) CountTokens(context.Context, []*model.Message, ...model.GenOption) (int, error) {
	return 1, nil
}

func (m *replayModel) Generate(context.Context, []*model.Message, ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return model.NewAssistantMessage(""), &model.TokenUsage{}, nil
}

func (m *replayModel) Stream(context.Context, []*model.Message, ...model.GenOption) (model.StreamReader, error) {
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

func (s *chunkStream) Recv() (*model.Message, error) {
	if len(s.chunks) == 0 {
		return nil, io.EOF
	}
	chunk := s.chunks[0]
	s.chunks = s.chunks[1:]
	return &model.Message{Role: model.RoleAssistant, Content: chunk}, nil
}

func (s *chunkStream) Close() error          { return nil }
func (s *chunkStream) Done() <-chan struct{} { return nil }

// failingModel fails every streamed turn the way a provider outage does.
type failingModel struct{ err error }

func (m *failingModel) CountTokens(context.Context, []*model.Message, ...model.GenOption) (int, error) {
	return 1, nil
}

func (m *failingModel) Generate(context.Context, []*model.Message, ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return nil, nil, m.err
}

func (m *failingModel) Stream(context.Context, []*model.Message, ...model.GenOption) (model.StreamReader, error) {
	return nil, m.err
}

// msgStream replays whole messages, the shape a provider uses when the model
// asks for a tool instead of answering.
type msgStream struct{ msgs []*model.Message }

func (s *msgStream) Recv() (*model.Message, error) {
	if len(s.msgs) == 0 {
		return nil, io.EOF
	}
	msg := s.msgs[0]
	s.msgs = s.msgs[1:]
	return msg, nil
}

func (s *msgStream) Close() error          { return nil }
func (s *msgStream) Done() <-chan struct{} { return nil }

// probeCallable records that a tool call from the model actually ran.
type probeCallable struct{ runs atomic.Int32 }

func (c *probeCallable) Name() string        { return "probe" }
func (c *probeCallable) Description() string { return "test probe" }

func (c *probeCallable) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

func (c *probeCallable) Meta() tools.ToolMeta {
	return tools.ToolMeta{Kind: tools.ToolKindFunction, Source: tools.HostGo}
}

func (c *probeCallable) Run(context.Context, tools.Run, string) (string, error) {
	c.runs.Add(1)
	return "pong", nil
}

// toolModel asks for the probe tool on its first model call and answers on the
// second: the shape of every tool-using turn.
type toolModel struct {
	toolName string
	toolArgs string
	called   bool
}

func (m *toolModel) CountTokens(context.Context, []*model.Message, ...model.GenOption) (int, error) {
	return 1, nil
}

func (m *toolModel) Generate(context.Context, []*model.Message, ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return model.NewAssistantMessage(""), &model.TokenUsage{}, nil
}

func (m *toolModel) Stream(context.Context, []*model.Message, ...model.GenOption) (model.StreamReader, error) {
	if !m.called {
		m.called = true
		return &msgStream{msgs: []*model.Message{{
			Role: model.RoleAssistant,
			ToolCalls: []model.Call{{
				ID:       "call-1",
				Type:     "function",
				Function: model.ToolCallFunction{Name: m.toolName, Arguments: m.toolArgs},
			}},
		}}}, nil
	}
	return &msgStream{msgs: []*model.Message{model.NewAssistantMessage("全部完成")}}, nil
}

// TestSessionRunsToolCallRoundTrip is the core path of the whole feature: the
// model asks for a tool, the agent runs it, the UI sees start and result, and
// the transcript carries both so the next turn knows what the tool said.
func TestSessionRunsToolCallRoundTrip(t *testing.T) {
	probe := &probeCallable{}
	agent, err := gocel.New(
		gocel.WithModel(&toolModel{toolName: "probe", toolArgs: "{}"}),
		gocel.WithExtension(extcontract.NewExtension("probe", []tools.Callable{probe}, nil)),
	)
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	s := newSession(agent, config.AIConfig{}, "")
	defer s.Close()

	if err := s.Send(context.Background(), "跑一下"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	starts, ends := 0, 0
	var end ToolCallEnd
	var text string
	for delta := range s.Deltas() {
		if delta.ToolCallStart != nil {
			starts++
			if delta.ToolCallStart.Name != "probe" {
				t.Errorf("tool start name = %q", delta.ToolCallStart.Name)
			}
		}
		if delta.ToolCallEnd != nil {
			ends++
			end = *delta.ToolCallEnd
		}
		text += delta.AppendText
		if delta.Done {
			break
		}
	}
	if starts != 1 || ends != 1 {
		t.Fatalf("tool call deltas: start=%d end=%d", starts, ends)
	}
	if end.Result != "pong" || end.IsError {
		t.Fatalf("tool result = %+v", end)
	}
	if got := probe.runs.Load(); got != 1 {
		t.Fatalf("tool ran %d times, want 1", got)
	}
	if !strings.Contains(text, "全部完成") {
		t.Fatalf("turn text = %q", text)
	}

	var sawCall, sawResult bool
	for _, m := range s.Snapshot() {
		if len(m.ToolCalls) > 0 && m.ToolCalls[0].ID == "call-1" && m.ToolCalls[0].Function.Name == "probe" {
			sawCall = true
		}
		if m.Role == model.RoleTool && m.ToolCallID == "call-1" && m.Content == "pong" {
			sawResult = true
		}
	}
	if !sawCall || !sawResult {
		t.Fatalf("transcript missed the call or its result: %+v", s.Snapshot())
	}
}

// blockingStream sends one chunk and then waits to be canceled, like a provider
// that is still generating when the user presses Stop.
type blockingStream struct {
	ctx  context.Context
	sent bool
}

func (s *blockingStream) Recv() (*model.Message, error) {
	if !s.sent {
		s.sent = true
		return model.NewAssistantMessage("半截"), nil
	}
	<-s.ctx.Done()
	return nil, s.ctx.Err()
}

func (s *blockingStream) Close() error          { return nil }
func (s *blockingStream) Done() <-chan struct{} { return nil }

type slowModel struct{}

func (m *slowModel) CountTokens(context.Context, []*model.Message, ...model.GenOption) (int, error) {
	return 1, nil
}

func (m *slowModel) Generate(context.Context, []*model.Message, ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return model.NewAssistantMessage(""), &model.TokenUsage{}, nil
}

func (m *slowModel) Stream(ctx context.Context, _ []*model.Message, _ ...model.GenOption) (model.StreamReader, error) {
	return &blockingStream{ctx: ctx}, nil
}

// TestSessionStopEndsTurnQuietly pins the Stop path: canceling mid-stream ends
// the turn with Done and no error, because the user stopping is not a failure.
func TestSessionStopEndsTurnQuietly(t *testing.T) {
	agent, err := gocel.New(gocel.WithModel(&slowModel{}))
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	s := newSession(agent, config.AIConfig{}, "")
	defer s.Close()

	if err := s.Send(context.Background(), "长任务"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	var errs []error
	consumed := make(chan struct{})
	go func() {
		defer close(consumed)
		for delta := range s.Deltas() {
			if delta.AppendText == "半截" {
				s.Stop()
			}
			if delta.Err != nil {
				errs = append(errs, delta.Err)
			}
			if delta.Done {
				return
			}
		}
	}()

	select {
	case <-consumed:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not end the turn")
	}
	if len(errs) != 0 {
		t.Fatalf("Stop surfaced errors: %v", errs)
	}
	if s.Running() {
		t.Fatal("the session still reports a running turn after Stop")
	}
}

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

// TestSessionReportsRunError pins that a failed turn reaches the UI. gocel
// reports the failure on the turn's Result, never on a frame, so dropping it
// would end the turn with a silent empty answer.
func TestSessionReportsRunError(t *testing.T) {
	agent, err := gocel.New(gocel.WithModel(&failingModel{err: errors.New("provider down")}))
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	s := newSession(agent, config.AIConfig{}, "")
	defer s.Close()

	if err := s.Send(context.Background(), "第一问"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var got error
	for delta := range s.Deltas() {
		if delta.Err != nil {
			got = delta.Err
		}
		if delta.Done {
			break
		}
	}
	if got == nil || !strings.Contains(got.Error(), "provider down") {
		t.Fatalf("turn error = %v, want the provider failure", got)
	}
}

// TestSessionSplitsFrameStyles pins that reasoning and tool output do not leak
// into the answer's prose, and that meaningful markers become event rows.
func TestSessionSplitsFrameStyles(t *testing.T) {
	s := &Session{deltas: make(chan FrameDelta, 8)}
	starts := map[string]time.Time{}

	s.processFrame(event.TokenFrame("answer"), starts)
	if d := <-s.deltas; d.AppendText != "answer" || d.Reasoning != "" || d.ToolOutput != "" {
		t.Fatalf("text delta = %+v", d)
	}

	s.processFrame(event.ReasoningFrame("think"), starts)
	if d := <-s.deltas; d.Reasoning != "think" || d.AppendText != "" {
		t.Fatalf("reasoning delta = %+v", d)
	}

	s.processFrame(event.StyledOutputFrame("stdout", event.StyleToolOutput), starts)
	if d := <-s.deltas; d.ToolOutput != "stdout" || d.AppendText != "" {
		t.Fatalf("tool output delta = %+v", d)
	}

	s.processFrame(event.NoticeFrame(&event.Notice{Label: "backup", Status: "complete"}), starts)
	if d := <-s.deltas; d.Event == nil || d.Event.Kind != "notice" || d.Event.Text != "backup · complete" {
		t.Fatalf("notice delta = %+v", d)
	}

	s.processFrame(event.DecisionFrame(&admission.DecisionInfo{Tool: "ssh_exec", Decision: "approved"}), starts)
	if d := <-s.deltas; d.Event == nil || d.Event.Kind != "decision" || d.Event.Text != "ssh_exec · approved" {
		t.Fatalf("decision delta = %+v", d)
	}
}

// TestMCPToolRunsThroughTheAgent pins the whole MCP bridge under 0.5.0: the
// extension's namespaced tool is registered, the model's call reaches the
// remote server, and its answer comes back as the tool result. It also covers
// the taxonomy — an external, fail-closed tool must still be invocable.
func TestMCPToolRunsThroughTheAgent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05"}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		default:
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "http-ok"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	ext := mcpclient.NewExtension(config.MCPConfig{
		MaxBytes: 1 << 20,
		Servers:  []config.MCPServer{{Name: "srv", Enabled: true, Transport: "http", URL: srv.URL}},
	}, func(string, string) string { return "allow" }, nil)
	if got := ext.ToolNames(); len(got) != 1 || got[0] != "srv__echo" {
		t.Fatalf("MCP tools = %v", got)
	}

	agent, err := gocel.New(
		gocel.WithModel(&toolModel{toolName: "srv__echo", toolArgs: "{}"}),
		gocel.WithExtension(ext),
	)
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	s := newSession(agent, config.AIConfig{}, "")
	defer s.Close()

	if err := s.Send(context.Background(), "调远端工具"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var result string
	var isErr bool
	var text string
	for delta := range s.Deltas() {
		if delta.ToolCallEnd != nil {
			result, isErr = delta.ToolCallEnd.Result, delta.ToolCallEnd.IsError
		}
		text += delta.AppendText
		if delta.Done {
			break
		}
	}
	if isErr || !strings.Contains(result, "http-ok") {
		t.Fatalf("tool result = %q (error=%v), want the server's answer", result, isErr)
	}
	if !strings.Contains(text, "全部完成") {
		t.Fatalf("turn text = %q", text)
	}
}

// TestLocalReadToolRunsThroughTheAgent pins the read-only local set: the model's
// read reaches a real file with an absolute path (no workspace is bound) and
// the contents come back as the tool result.
func TestLocalReadToolRunsThroughTheAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("本地文件内容\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}

	agent, err := gocel.New(
		gocel.WithModel(&toolModel{toolName: "read", toolArgs: string(args)}),
		gocel.WithExtension(newLocalExtension()),
	)
	if err != nil {
		t.Fatalf("gocel.New: %v", err)
	}
	s := newSession(agent, config.AIConfig{}, "")
	defer s.Close()

	if err := s.Send(context.Background(), "读文件"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var result string
	var isErr bool
	for delta := range s.Deltas() {
		if delta.ToolCallStart != nil {
			t.Logf("start args = %s", delta.ToolCallStart.Args)
		}
		if delta.ToolCallEnd != nil {
			result, isErr = delta.ToolCallEnd.Result, delta.ToolCallEnd.IsError
		}
		if delta.Done {
			break
		}
	}
	if isErr || !strings.Contains(result, "本地文件内容") {
		t.Fatalf("tool result = %q (error=%v)", result, isErr)
	}
}
