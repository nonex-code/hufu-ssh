package daemon

// ai_models: list the models the configured AI provider offers, with the
// server's own provider configuration (ai.endpoint + ai.api_key), so the
// window's 「探测模型」 button keeps working now that the AI engine lives on the
// server side.
//
//	request  {"op":"ai_models","args":{}}
//	reply    {"ok":true,"data":{"models":["gpt-4o", …],"count":N}}
//
// The probe is the OpenAI-compatible listing (GET <ai.endpoint>/models with
// "Authorization: Bearer <ai.api_key>"), the same request the in-process engine
// used to send (internal/ai chatModel.ListModels). The configured key never
// leaves the daemon: it is not in the reply, not in an error text (an upstream
// error body or a transport error is scrubbed of it) and not in the log.
//
// Capability: read, human-only — the same tier as copilot_send: the key is the
// server's, so a paired machine kind never gets to spend it.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const (
	// aiModelsTimeout bounds one listing request.
	aiModelsTimeout = 20 * time.Second
	// aiModelsMaxBody bounds how much of the provider's answer is read.
	aiModelsMaxBody = 1 << 20
	// aiModelsSnippet is how much of a non-200 body an error may quote.
	aiModelsSnippet = 200
)

// handleAIModels answers ai_models.
func (s *Server) handleAIModels(ctx context.Context, req proto.Request) proto.Response {
	cfg := s.config()
	var endpoint, key string
	if cfg != nil && cfg.AI != nil {
		endpoint = strings.TrimSpace(cfg.AI.Endpoint)
		key = strings.TrimSpace(cfg.AI.APIKey)
	}
	if endpoint == "" || key == "" {
		return fail(proto.ErrConfig, "ai_models: ai.endpoint and ai.api_key must be configured first (设置 → AI)", req.Host)
	}
	target := strings.TrimRight(endpoint, "/") + "/models"
	rctx, cancel := context.WithTimeout(ctx, aiModelsTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(rctx, http.MethodGet, target, nil)
	if err != nil {
		return fail(proto.ErrConfig, "ai_models: "+scrubKey(err.Error(), key), req.Host)
	}
	hreq.Header.Set("Authorization", "Bearer "+key)
	hreq.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: aiModelsTimeout}
	resp, err := client.Do(hreq)
	if err != nil {
		return fail(proto.ErrRemote, "ai_models: "+scrubKey(err.Error(), key), req.Host)
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, aiModelsMaxBody))
	if rerr != nil {
		return fail(proto.ErrRemote, "ai_models: read answer: "+scrubKey(rerr.Error(), key), req.Host)
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > aiModelsSnippet {
			snippet = snippet[:aiModelsSnippet]
		}
		return fail(proto.ErrRemote, fmt.Sprintf("ai_models: provider answered %d: %s", resp.StatusCode, scrubKey(snippet, key)), req.Host)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fail(proto.ErrRemote, "ai_models: the provider's answer is not an OpenAI-style model list: "+scrubKey(err.Error(), key), req.Host)
	}
	seen := map[string]bool{}
	models := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
	}
	data, err := json.Marshal(map[string]any{"models": models, "count": len(models)})
	if err != nil {
		return fail(proto.ErrInternal, "ai_models: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// scrubKey removes the configured API key from an error text: a provider's
// error body or a transport error can echo it back, and nothing leaving the
// daemon may carry it. The "Bearer <key>" form is always replaced; the bare
// key is replaced when it is long enough to be a real credential (a 1–2
// character key would otherwise mangle the sentence around it).
func scrubKey(msg, key string) string {
	if key == "" || msg == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, "Bearer "+key, "Bearer ***")
	if len(key) >= 4 {
		msg = strings.ReplaceAll(msg, key, "***")
		if esc := url.QueryEscape(key); esc != key {
			msg = strings.ReplaceAll(msg, esc, "***")
		}
	}
	return msg
}
