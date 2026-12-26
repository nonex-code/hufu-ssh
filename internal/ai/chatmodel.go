package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	gocelagent "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/model"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// chatModel is the engine's ChatModel: gocel's OpenAI adapter plus the
// per-model defaults from hufu-ssh's config and the provider's /models
// listing, which the adapter does not need for a conversation.
//
// The adapter owns the wire format, including tools and tool_calls. This
// wrapper must only add options, never build a request by hand: a hand-rolled
// adapter that forgot tools made the model reply with raw tool-call markup.
type chatModel struct {
	provider model.ChatModel
	defaults []model.GenOption

	endpoint string
	apiKey   string
	timeout  time.Duration
	client   *http.Client
}

func newChatModel(cfg config.AIConfig, modelCfg config.AIModel) (*chatModel, error) {
	endpoint := strings.TrimRight(cfg.Endpoint, "/")
	timeout := config.Duration(cfg.Timeout).Or(120 * time.Second)

	provider, err := gocelagent.OpenAI(gocelagent.OpenAIConfig{
		BaseURL: endpoint,
		Model:   modelCfg.ID,
		APIKey:  cfg.APIKey,
		Timeout: timeout,
	})
	if err != nil {
		return nil, err
	}

	m := &chatModel{
		provider: provider,
		endpoint: endpoint,
		apiKey:   cfg.APIKey,
		timeout:  timeout,
		client:   &http.Client{Timeout: timeout},
	}
	if modelCfg.Temperature != 0 {
		m.defaults = append(m.defaults, model.WithTemperature(float32(modelCfg.Temperature)))
	}
	if modelCfg.MaxTokens > 0 {
		m.defaults = append(m.defaults, model.WithMaxTokens(modelCfg.MaxTokens))
	}
	return m, nil
}

// ── model.Model ───────────────────────────────────────────────────────────

func (m *chatModel) CountTokens(ctx context.Context, msgs []*model.Message, opts ...model.GenOption) (int, error) {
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

// ── model.ChatModel ───────────────────────────────────────────────────────

// Name forwards the provider's model identifier, the optional model.NamedModel
// capability gocel uses to attribute a completion to the model that produced
// it. Without it the loop records no name for this engine's calls.
func (m *chatModel) Name() string {
	if n, ok := m.provider.(model.NamedModel); ok {
		return n.Name()
	}
	return ""
}

func (m *chatModel) Generate(ctx context.Context, messages []*model.Message, opts ...model.GenOption) (*model.Message, *model.TokenUsage, error) {
	return m.provider.Generate(ctx, messages, m.options(opts)...)
}

func (m *chatModel) Stream(ctx context.Context, messages []*model.Message, opts ...model.GenOption) (model.StreamReader, error) {
	// The adapter leaves a stream bounded by its context, and a session's
	// context has no deadline: a provider that stops sending would leave the
	// turn hanging forever. Keep the configured timeout on one model call,
	// as the previous adapter did, without cutting the tool execution that
	// follows it.
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	reader, err := m.provider.Stream(ctx, messages, m.options(opts)...)
	if err != nil {
		cancel()
		return nil, err
	}
	return &timeoutReader{StreamReader: reader, cancel: cancel}, nil
}

// timeoutReader releases the stream's timeout when the adapter closes it,
// including at EOF through gocel's eofCloseReader.
type timeoutReader struct {
	model.StreamReader
	cancel context.CancelFunc
}

func (r *timeoutReader) Close() error {
	err := r.StreamReader.Close()
	r.cancel()
	return err
}

// options puts the configured per-model defaults in front of the caller's
// options. GenConfig applies in order, so an explicit option from the agent
// still wins over the config.
func (m *chatModel) options(opts []model.GenOption) []model.GenOption {
	if len(m.defaults) == 0 {
		return opts
	}
	out := make([]model.GenOption, 0, len(m.defaults)+len(opts))
	out = append(out, m.defaults...)
	out = append(out, opts...)
	return out
}

// ── ListModels ─────────────────────────────────────────────────────────────

// ListModels calls GET /models and returns the model IDs. The OpenAI adapter
// uses a model to converse, not to list the provider's catalogue, so this
// small request stays here.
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
		return nil, fmt.Errorf("ai: API error %d: %s", resp.StatusCode, string(respBody))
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
