package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// healthToolDefs is the MCP side of the health tools. The server's tool list
// (mcp/tools.go) appends these; the dispatch there calls callHealthTool.
func healthToolDefs() []tool {
	return []tool{
		{
			Name: "ssh_health",
			Description: "Read the health snapshot of a configured server: current values (CPU, load, memory, swap, " +
				"disk, inode, uptime), the recent samples, the deltas since the previous sample and since the session " +
				"started, the thresholds, the alerts and the connection state. session_id is optional and defaults to " +
				"the most recently active session of that host. With no live session the result has " +
				"connection_state \"no_session\" and a reason: connect to the host in the hufu-ssh window first. " +
				"Samples exist only while hufu-ssh is running and that host has a live session; use " +
				"monitor_history to read what was saved to disk.",
			InputSchema: object(map[string]any{
				"host":       str("Server alias from ssh_hosts."),
				"session_id": str("Session id (optional); the host's most recent live session is used when omitted."),
			}, "host"),
		},
		{
			Name: "ssh_sample",
			Description: "Collect health samples on demand when no window session is live: 3 samples 10s apart by " +
				"default, returned with their deltas. Goes through the same approval, timeout, audit and size limits " +
				"as other tools.",
			InputSchema: object(map[string]any{
				"host":       str("Server alias."),
				"samples":    map[string]any{"type": "integer", "description": "How many samples to collect (default 3, at most 10)."},
				"interval_s": map[string]any{"type": "integer", "description": "Seconds between samples (default 10)."},
				"timeout_s":  map[string]any{"type": "integer", "description": "Overall timeout in seconds."},
			}, "host"),
		},
	}
}

// callHealthTool handles ssh_health and ssh_sample. handled is false for every
// other tool name, so the server's dispatch can delegate.
func (s *Server) callHealthTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	switch name {
	case "ssh_health", "ssh_sample":
	default:
		return nil, nil, false
	}
	if s.cfg.Ensure != nil {
		if err := s.cfg.Ensure(ctx); err != nil {
			return textResult(marshal(map[string]any{
				"ok": false,
				"error": map[string]any{
					"code":    proto.ErrUnlockRequired,
					"message": err.Error(),
				},
			}), true), nil, true
		}
	}

	switch name {
	case "ssh_health":
		return s.health(ctx, raw), nil, true
	default:
		return s.sample(ctx, raw), nil, true
	}
}

func (s *Server) health(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host      string `json:"host"`
		SessionID string `json:"session_id"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if a.Host == "" {
		return usageResult("host is required")
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpHealth,
		Source:    proto.SourceMCP,
		Tool:      "ssh_health",
		Host:      a.Host,
		SessionID: a.SessionID,
	})
	return s.renderHealth(resp)
}

func (s *Server) sample(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host     string `json:"host"`
		Samples  int    `json:"samples"`
		Interval int    `json:"interval_s"`
		Timeout  int    `json:"timeout_s"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUsage, "message": rerr.Message},
		}), true)
	}
	if a.Host == "" {
		return usageResult("host is required")
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpSample,
		Source:    proto.SourceMCP,
		Tool:      "ssh_sample",
		SessionID: s.sid,
		Host:      a.Host,
		Samples:   a.Samples,
		Interval:  a.Interval,
		Timeout:   a.Timeout,
	})
	return s.renderHealth(resp)
}

// renderHealth returns the snapshot as JSON, bounded to the tool size limit.
// An error still carries the snapshot when the daemon produced one (a timeout
// after two good samples, say), so the model can use the partial data.
func (s *Server) renderHealth(resp proto.Response) any {
	body := map[string]any{"ok": resp.Error == nil}
	if resp.Health != nil {
		snap := *resp.Health
		// Trim inside the wrapper, not to the wrapper's limit: the envelope and
		// the error text need their own room, or the document overflows again.
		health.TrimSnapshot(&snap, health.MaxToolBytes-2048)
		body["health"] = snap
	}
	if resp.Error != nil {
		body["error"] = map[string]any{"code": resp.Error.Code, "message": resp.Error.Message}
	}
	text := marshal(body)
	if len(text) > health.MaxToolBytes {
		// Nothing left to trim (one huge alert message, say). Cutting a JSON
		// document in half would hand the model something it cannot parse, so
		// fall back to a small, valid answer that says what happened.
		text = marshal(map[string]any{
			"ok":    resp.Error == nil,
			"error": map[string]any{"code": proto.ErrInternal, "message": "health snapshot exceeded the tool size limit"},
			"host":  resp.Host,
		})
	}
	if resp.Error != nil && resp.Health == nil {
		return textResult(text, true)
	}
	return textResult(text, resp.Error != nil)
}

// healthToolJSON is a small helper for tests: it decodes the text content back
// into the snapshot the AI tool returns.
func healthToolJSON(content any) (map[string]any, error) {
	res, ok := content.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected tool result %T", content)
	}
	items, _ := res["content"].([]map[string]any)
	if len(items) == 0 {
		return nil, fmt.Errorf("tool result has no content")
	}
	text, _ := items[0]["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, err
	}
	return out, nil
}
