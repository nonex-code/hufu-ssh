package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// monitorToolDefs is the MCP side of the monitoring history. ssh_health is
// still "the current value", so only the history reader is new.
func monitorToolDefs() []tool {
	return []tool{
		{
			Name: "monitor_history",
			Description: "Read the saved monitoring history of a configured server: aggregated series (cpu, load, " +
				"memory, swap, disk, inode, network, TCP, processes) with the gaps where the data breaks, plus " +
				"the coverage (first and last sample, stored bytes, run intervals, gaps and a three-state " +
				"verdict: ok, error or not_running). 数据仅在 hufu-ssh 运行且该主机有活跃会话期间记录；空档是正常的。" +
				" Saving is off by default (monitor.save / HUFU_MONITOR_SAVE); a host that never saved answers " +
				"ok:true with coverage.state \"not_running\" and no series. Use ssh_health for the live value.",
			InputSchema: object(map[string]any{
				"host":  str("Server alias from ssh_hosts."),
				"range": str("Named range: realtime | 1h | 24h | 7d | all (default 1h)."),
				"since": str(`How far back to look, e.g. "6h" or "30m" (overrides range).`),
				"until": str(`End of the window: a duration ago like "1h", or an RFC3339 time (default now).`),
				"step":  str(`Bucket width, e.g. "1m" (default chosen from the range).`),
			}, "host"),
		},
	}
}

// callMonitorTool handles monitor_history. handled is false for every other
// tool name, so the server's dispatch can delegate.
func (s *Server) callMonitorTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	if name != "monitor_history" {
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
	return s.monitorHistory(ctx, raw), nil, true
}

func (s *Server) monitorHistory(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host  string `json:"host"`
		Range string `json:"range"`
		Since string `json:"since"`
		Until string `json:"until"`
		Step  string `json:"step"`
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
	req := proto.Request{
		Op:        proto.OpMonitorHistory,
		Source:    proto.SourceMCP,
		Tool:      "monitor_history",
		SessionID: s.sid,
		Host:      a.Host,
		Range:     a.Range,
	}
	now := time.Now()
	if a.Since != "" {
		d, err := mcpSpan(a.Since)
		if err != nil {
			return usageResult(err.Error())
		}
		req.SinceS = now.Add(-d).Unix()
	}
	if a.Until != "" {
		if d, err := mcpSpan(a.Until); err == nil {
			req.UntilS = now.Add(-d).Unix()
		} else if ts, perr := time.Parse(time.RFC3339, a.Until); perr == nil {
			req.UntilS = ts.Unix()
		} else {
			return usageResult("until must be a duration like 1h or an RFC3339 time")
		}
	}
	if a.Step != "" {
		d, err := mcpSpan(a.Step)
		if err != nil || d < time.Second {
			return usageResult("step must be a duration of at least 1s, like 1m")
		}
		req.StepS = int(d / time.Second)
	}
	if req.Range == "" && req.SinceS == 0 {
		req.Range = "1h"
	}
	resp := client.Call(ctx, s.cfg.Endpoint, req)
	return s.renderMonitor(resp)
}

// mcpSpan reads "30m", "6h" or "7d" (days are not a time.ParseDuration unit).
func mcpSpan(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if strings.HasSuffix(v, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(v, "d"), 64)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("bad duration %q", v)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad duration %q", v)
	}
	return d, nil
}

// renderMonitor returns the history as JSON, bounded to the tool size limit
// the way renderHealth bounds a snapshot: trimming happens inside the
// wrapper, and an oversized answer degrades to a small valid object.
func (s *Server) renderMonitor(resp proto.Response) any {
	body := map[string]any{"ok": resp.Error == nil}
	if resp.Monitor != nil {
		hist := *resp.Monitor
		monitor.TrimHistory(&hist, health.MaxToolBytes-2048)
		body["monitor"] = hist
	}
	if resp.Error != nil {
		body["error"] = map[string]any{"code": resp.Error.Code, "message": resp.Error.Message}
	}
	text := marshal(body)
	if len(text) > health.MaxToolBytes {
		text = marshal(map[string]any{
			"ok":    resp.Error == nil,
			"error": map[string]any{"code": proto.ErrInternal, "message": "monitor history exceeded the tool size limit"},
			"host":  resp.Host,
		})
	}
	if resp.Error != nil && resp.Monitor == nil {
		return textResult(text, true)
	}
	return textResult(text, resp.Error != nil)
}
