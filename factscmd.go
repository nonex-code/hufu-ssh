package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// writeJSONLine prints one JSON object on stdout, unescaped, the same
// contract as emit. It is used by the commands that answer with their own
// payload (facts, check, safe list, run) instead of a proto.Response; the
// exit codes still come from the proto constants so the table stays one table.
func writeJSONLine(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return proto.ExitUsage
	}
	return proto.ExitOK
}

// collectFacts runs one facts.CollectCommand over an ordinary OpExec. A
// policy block, a denied approval or a remote failure is not a collection, so
// ok is false and the caller emits the daemon's response (which keeps the
// exit code, e.g. 5 for blocked).
func collectFacts(ctx context.Context, ep ipc.Endpoint, host, tool string) (facts.Facts, proto.Response, bool) {
	resp := callAgent(ctx, ep, proto.Request{
		Op:      proto.OpExec,
		Host:    host,
		Source:  proto.SourceCLI,
		Tool:    tool,
		Command: []string{facts.CollectCommand},
		Timeout: 60,
	})
	if resp.Error != nil {
		return facts.Facts{}, resp, false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return facts.Facts{}, resp, false
	}
	snap := facts.Parse(resp.Stdout, time.Now())
	snap.Host = host
	return snap, resp, true
}

// cmdFacts is `hufu-ssh facts <host> [--refresh|--last] [--endpoint ADDR]`.
// A collection is an ordinary proto.OpExec, so policy, approval and audit keep
// their single path; the marker blocks are parsed on the client and cached
// under ~/.hufu-ssh/facts/<host>.json. --last reads that cache without
// contacting the host.
func cmdFacts(args []string) int {
	spec := map[string]bool{"endpoint": true, "refresh": false, "last": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh facts <host> [--refresh|--last] [--endpoint ADDR]")
	}
	if f.bool("last") && f.bool("refresh") {
		return failResp(proto.OpExec, proto.ErrUsage, "--last and --refresh contradict each other")
	}
	host := f.pos[0]
	if f.bool("last") {
		cached, err := facts.Load(host)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, "no cached facts for "+host+": "+err.Error())
		}
		return writeJSONLine(map[string]any{
			"ok":           true,
			"host":         host,
			"cached":       true,
			"facts":        cached,
			"collected_at": cached.CollectedAt,
		})
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	snap, resp, ok := collectFacts(context.Background(), ep, host, "facts")
	if !ok {
		return emit(resp)
	}
	out := map[string]any{
		"ok":           true,
		"host":         host,
		"cached":       false,
		"facts":        snap,
		"collected_at": snap.CollectedAt,
	}
	if saved, err := facts.Save(host, snap); err == nil {
		out["saved"] = saved
	} else {
		out["save_error"] = err.Error()
	}
	return writeJSONLine(out)
}
