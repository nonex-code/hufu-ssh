package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-gocel/gocel/protocol"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// chatModel implements protocol.ChatModel against an OpenAI-compatible API.
type chatModel struct {
	endpoint    string
	apiKey      string
	model       string
	temperature float64
	maxTokens   int
	client      *http.Client
}

func newChatModel(cfg config.AIConfig, model config.AIModel) (*chatModel, error) {
	endpoint := strings.TrimRight(cfg.Endpoint, "/")
	timeout := config.Duration(cfg.Timeout).Or(120 * time.Second)
	return &chatModel{
		endpoint:    endpoint,
		apiKey:      cfg.APIKey,
		model:       model.ID,
		temperature: model.Temperature,
		maxTokens:   model.MaxTokens,
		client:      &http.Client{Timeout: timeout},
	}, nil
}

// ── protocol.Model ────────────────────────────────────────────────────────

func (m *chatModel) CountTokens(ctx context.Context, msgs []*protocol.Message, opts ...protocol.GenOption) (int, error) {
	// Rough estimate: ~4 chars per token. Good enough for context-window
	// budgeting; the provider does the real count.
	n := 0
	for _, msg := range msgs {
		n += len(msg.Content) / 4
	}
	if n == 0 {
		n = 1
	}
	return n, nil
}

// ── protocol.ChatModel ─────────────────────────────────────────────────────

func (m *chatModel) Generate(ctx context.Context, messages []*protocol.Message, opts ...protocol.GenOption) (*protocol.Message, *protocol.TokenUsage, error) {
	body := m.requestBody(messages, false)
	resp, err := m.do(ctx, body)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	// Read entire body so apiError can inspect it on failure.
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != 200 {
		return nil, nil, m.apiErrorFromBytes(resp.StatusCode, respBody)
	}

	var out struct {
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, nil, fmt.Errorf("ai: decode response: %w", err)
	}
	if len(out.Choices) == 0 {
		return nil, nil, errors.New("ai: empty response from model")
	}

	msg := &protocol.Message{
		Role:    protocol.RoleAssistant,
		Content: out.Choices[0].Message.Content,
	}
	usage := &protocol.TokenUsage{
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
		TotalTokens:      out.Usage.TotalTokens,
	}
	return msg, usage, nil
}

func (m *chatModel) Stream(ctx context.Context, messages []*protocol.Message, opts ...protocol.GenOption) (protocol.StreamReader, error) {
	body := m.requestBody(messages, true)
	resp, err := m.do(ctx, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("ai: API error %d: %s", resp.StatusCode, string(respBody))
	}
	return &sseReader{rc: resp.Body, scanner: bufio.NewScanner(resp.Body)}, nil
}

// ── ListModels ─────────────────────────────────────────────────────────────

// ListModels calls GET /v1/models and returns the model IDs.
func (m *chatModel) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.endpoint+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ai: list models: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, m.apiErrorFromBytes(resp.StatusCode, respBody)
	}

	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("ai: decode models: %w", err)
	}

	ids := make([]string, len(out.Data))
	for i, d := range out.Data {
		ids[i] = d.ID
	}
	return ids, nil
}

// ── helpers ─────────────────────────────────────────────────────────────────

func (m *chatModel) requestBody(messages []*protocol.Message, stream bool) []byte {
	msgs := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		m := map[string]any{"role": string(msg.Role), "content": msg.Content}
		msgs = append(msgs, m)
	}
	body := map[string]any{
		"model":       m.model,
		"messages":    msgs,
		"temperature": m.temperature,
	}
	if m.maxTokens > 0 {
		body["max_tokens"] = m.maxTokens
	}
	if stream {
		body["stream"] = true
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	b, err := json.Marshal(body)
	if err != nil {
		panic("ai: marshal request body: " + err.Error())
	}
	return b
}

func (m *chatModel) do(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.apiKey)
	req.Header.Set("Content-Type", "application/json")
	return m.client.Do(req)
}

func (m *chatModel) apiErrorFromBytes(statusCode int, body []byte) error {
	return fmt.Errorf("ai: API error %d: %s", statusCode, string(body))
}

// ── SSE stream reader ──────────────────────────────────────────────────────

type sseReader struct {
	rc      io.ReadCloser
	scanner *bufio.Scanner
	done    chan struct{}
}

func (r *sseReader) Recv() (*protocol.Message, error) {
	for r.scanner.Scan() {
		line := r.scanner.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			return nil, io.EOF
		}
		return r.parseChunk(data)
	}
	if err := r.scanner.Err(); err != nil {
		return nil, err
	}
	return nil, io.EOF
}

func (r *sseReader) parseChunk(data string) (*protocol.Message, error) {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *protocol.TokenUsage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return nil, fmt.Errorf("ai: parse sse: %w", err)
	}
	msg := &protocol.Message{}
	if len(chunk.Choices) > 0 {
		msg.Role = protocol.RoleAssistant
		msg.Content = chunk.Choices[0].Delta.Content
	}
	if chunk.Usage != nil {
		msg.Meta = map[string]any{protocol.MetaUsage: chunk.Usage}
	}
	return msg, nil
}

func (r *sseReader) Close() error {
	if r.done != nil {
		select {
		case <-r.done:
		default:
			close(r.done)
		}
	}
	return r.rc.Close()
}

func (r *sseReader) Done() <-chan struct{} {
	if r.done == nil {
		r.done = make(chan struct{})
	}
	return r.done
}
