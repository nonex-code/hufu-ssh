package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// cmdMonitor serves the two monitoring commands:
//
//	hufu-ssh monitor <host>                      current health (same payload as ssh_health)
//	hufu-ssh monitor history <host> [--since 6h] [--until 1h] [--step 1m] [--range 24h]
//
// Every reply is one JSON object on stdout, the same contract as the other
// agent-facing commands; --json is accepted and changes nothing.
func cmdMonitor(args []string) int {
	if len(args) > 0 && args[0] == "history" {
		return cmdMonitorHistory(args[1:])
	}
	spec := map[string]bool{"endpoint": true, "json": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpHealth, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpHealth, proto.ErrUsage, "usage: hufu-ssh monitor <host> [--endpoint ADDR]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHealth, proto.ErrConfig, err.Error())
	}
	return emit(callAgent(context.Background(), ep, proto.Request{
		Op: proto.OpHealth, Host: f.pos[0], Source: proto.SourceCLI, Tool: "monitor",
	}))
}

func cmdMonitorHistory(args []string) int {
	spec := map[string]bool{
		"endpoint": true, "json": false, "since": true, "until": true,
		"step": true, "range": true, "purge": false,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpMonitorHistory, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpMonitorHistory, proto.ErrUsage,
			"usage: hufu-ssh monitor history <host> [--since 6h] [--step 1m] [--range 1h|24h|7d|all]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpMonitorHistory, proto.ErrConfig, err.Error())
	}
	now := time.Now()
	if f.bool("purge") {
		// Deleting history is its own op (OpMonitorPurge): it goes through
		// the approval gate, unlike the read-only history query.
		return emit(callAgent(context.Background(), ep, proto.Request{
			Op: proto.OpMonitorPurge, Host: f.pos[0],
			Source: proto.SourceCLI, Tool: "monitor_history",
		}))
	}
	req := proto.Request{
		Op: proto.OpMonitorHistory, Host: f.pos[0],
		Source: proto.SourceCLI, Tool: "monitor_history",
		Range: f.str("range", ""),
	}
	if v := f.str("since", ""); v != "" {
		d, err := parseSpan(v)
		if err != nil {
			return failResp(proto.OpMonitorHistory, proto.ErrUsage, err.Error())
		}
		req.SinceS = now.Add(-d).Unix()
	}
	if v := f.str("until", ""); v != "" {
		if d, err := parseSpan(v); err == nil {
			req.UntilS = now.Add(-d).Unix()
		} else if ts, perr := time.Parse(time.RFC3339, v); perr == nil {
			req.UntilS = ts.Unix()
		} else {
			return failResp(proto.OpMonitorHistory, proto.ErrUsage, "--until needs a duration like 1h or an RFC3339 time")
		}
	}
	if v := f.str("step", ""); v != "" {
		d, err := parseSpan(v)
		if err != nil || d < time.Second {
			return failResp(proto.OpMonitorHistory, proto.ErrUsage, "--step needs a duration of at least 1s, like 1m")
		}
		req.StepS = int(d / time.Second)
	}
	// With no range and no --since the answer covers the last hour, the range
	// a history question usually means.
	if req.Range == "" && req.SinceS == 0 {
		req.Range = "1h"
	}
	return emit(callAgent(context.Background(), ep, req))
}

// parseSpan reads a duration like 30s, 15m, 6h, 7d. Days are not a
// time.ParseDuration unit, so a trailing d is converted here.
func parseSpan(v string) (time.Duration, error) {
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
