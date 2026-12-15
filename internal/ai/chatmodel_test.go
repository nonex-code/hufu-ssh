package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-gocel/gocel/model"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

func testModel(t *testing.T, endpoint string) *chatModel {
	t.Helper()
	m, err := newChatModel(
		config.AIConfig{Endpoint: endpoint, APIKey: "test-key", Timeout: config.Duration(5 * time.Second)},
		config.AIModel{ID: "deepseek-test", Temperature: 0.2, MaxTokens: 1024},
	)
	if err != nil {
		t.Fatalf("newChatModel: %v", err)
	}
	return m
}

func TestChatModelNamesItsProviderModel(t *testing.T) {
	// The wrapper must stay transparent: gocel attributes a completion to the
	// model that produced it through the optional NamedModel capability.
	if got := testModel(t, "http://127.0.0.1:1/v1").Name(); got != "deepseek-test" {
		t.Fatalf("Name() = %q, want %q", got, "deepseek-test")
	}
}

func execTool() *model.ToolInfo {
	return &model.ToolInfo{
		Name:        "ssh_exec",
		Description: "run a command over SSH",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string"},
				"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required": []any{"host", "command"},
		},
	}
}

type requestBody struct {
	Model       string           `json:"model"`
	Messages    []map[string]any `json:"messages"`
	Tools       []requestTool    `json:"tools"`
	ToolChoice  string           `json:"tool_choice"`
	Temperature *float64         `json:"temperature"`
	MaxTokens   int              `json:"max_tokens"`
	Stream      bool             `json:"stream"`
}

type requestTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

// TestChatModelSendsToolsAndToolHistory pins the wire contract the provider
// needs to answer with tool calls instead of raw tool-call markup: the request
// declares the tools, and later turns carry the assistant calls and the tool
// results with their IDs.
func TestChatModelSendsToolsAndToolHistory(t *testing.T) {
	var got requestBody

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"ssh_exec","arguments":"{\"host\":\"dev\",\"command\":[\"df\",\"-h\"]}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	defer srv.Close()

	m := testModel(t, srv.URL)
	msgs := []*model.Message{
		model.NewSystemMessage("system"),
		model.NewUserMessage("check disk"),
		{
			Role:    model.RoleAssistant,
			Content: "",
			ToolCalls: []model.Call{{
				ID:   "call_0",
				Type: "function",
				Function: model.ToolCallFunction{
					Name:      "ssh_exec",
					Arguments: `{"host":"dev","command":["df"]}`,
				},
			}},
		},
		model.NewToolMessage("filesystem ok", "call_0", "ssh_exec"),
	}

	msg, usage, err := m.Generate(context.Background(), msgs, model.WithTools([]*model.ToolInfo{execTool()}))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if got.Model != "deepseek-test" || got.Temperature == nil || math.Abs(*got.Temperature-0.2) > 1e-5 || got.MaxTokens != 1024 {
		t.Fatalf("model defaults not sent: %+v", got)
	}
	if len(got.Tools) != 1 || got.Tools[0].Function.Name != "ssh_exec" {
		t.Fatalf("tools = %+v, want ssh_exec", got.Tools)
	}
	if len(got.Messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(got.Messages))
	}
	calls, ok := got.Messages[2]["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant tool calls not sent: %+v", got.Messages[2])
	}
	call := calls[0].(map[string]any)
	if call["id"] != "call_0" {
		t.Fatalf("assistant tool call id = %v, want call_0", call["id"])
	}
	if got.Messages[3]["role"] != "tool" || got.Messages[3]["tool_call_id"] != "call_0" {
		t.Fatalf("tool result not sent with its call id: %+v", got.Messages[3])
	}

	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "ssh_exec" {
		t.Fatalf("response tool calls = %+v", msg.ToolCalls)
	}
	if msg.ToolCalls[0].Type != "function" {
		t.Fatalf("response tool call type = %q, want function", msg.ToolCalls[0].Type)
	}
	if usage == nil || usage.TotalTokens != 15 {
		t.Fatalf("usage = %+v, want 15 total tokens", usage)
	}
}

// TestChatModelStreamsToolCallDeltas covers the streaming path: tool calls
// arrive split across SSE chunks and must become canonical calls with their
// index, id, name and accumulated arguments.
func TestChatModelStreamsToolCallDeltas(t *testing.T) {
	var got requestBody

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, line := range []string{
			`data:{"choices":[{"delta":{"role":"assistant","content":"Checking "}}]}`,
			``,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ssh_exec","arguments":"{\"host\":"}}]}}]}`,
			``,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"dev\",\"command\":[\"df\",\"-h\"]}"}}]}}]}`,
			``,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			``,
			`data: [DONE]`,
			``,
		} {
			fmt.Fprintln(w, line)
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	m := testModel(t, srv.URL)
	reader, err := m.Stream(context.Background(), []*model.Message{model.NewUserMessage("check disk")},
		model.WithTools([]*model.ToolInfo{execTool()}))
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer reader.Close()

	if !got.Stream || len(got.Tools) != 1 {
		t.Fatalf("stream request = %+v, want stream with one tool", got)
	}

	var text string
	var calls []model.Call
	for {
		chunk, err := reader.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Recv: %v", err)
		}
		text += chunk.Content
		for _, tc := range chunk.ToolCalls {
			if tc.Index == nil {
				t.Fatalf("streamed tool call has no index: %+v", tc)
			}
			i := *tc.Index
			for len(calls) <= i {
				calls = append(calls, model.Call{})
			}
			c := &calls[i]
			if tc.ID != "" {
				c.ID = tc.ID
			}
			if tc.Type != "" {
				c.Type = tc.Type
			}
			c.Function.Name += tc.Function.Name
			c.Function.Arguments += tc.Function.Arguments
		}
	}
	if text != "Checking " {
		t.Fatalf("streamed text = %q", text)
	}
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Function.Name != "ssh_exec" {
		t.Fatalf("tool calls = %+v", calls)
	}
	if want := `{"host":"dev","command":["df","-h"]}`; calls[0].Function.Arguments != want {
		t.Fatalf("arguments = %q, want %q", calls[0].Function.Arguments, want)
	}
}
