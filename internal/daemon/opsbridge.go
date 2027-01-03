package daemon

// The ops the shared implementation package (internal/opstools) owns are
// served here on the mux path: the script library, the window's settings and
// completer store, the AI-session index. The implementations are the ones the
// MCP server and the AI engine already call — one copy, so the daemon, the
// model and the window can never drift apart.
//
// The capability gate has already run on the mux path (opcap): script_list and
// script_export are read, script_save/delete/import are admin, settings_get
// and completer_prefs are human reads, settings_set and the completer writes
// are admin, ai_session_list/delete are audit and human-only.
//
// The source handed to the shared package is the request's source (settled on
// the connection, never the request field), so its AI-participation gate sees
// a human caller (gui/cli) as unrestricted and a model caller as bound by
// ai.policy.participation — the same rule the two in-process faces follow.

import (
	"context"
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// sharedOps are the mux-path op names served by the shared implementation
// package. They are exactly the names opcap lists for this family.
var sharedOps = map[string]bool{
	"script_list": true, "script_save": true, "script_delete": true,
	"script_import": true, "script_export": true,
	"settings_get": true, "settings_set": true,
	"completer_abbr_add": true, "completer_abbr_delete": true,
	"completer_prefs": true, "completer_clear_host": true,
	"ai_session_list": true, "ai_session_delete": true,
}

// handleSharedOp serves one shared-family op through the shared package.
func (s *Server) handleSharedOp(ctx context.Context, req proto.Request) proto.Response {
	args := req.Args
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	deps := opstools.Deps{
		// The shared ops that reach the daemon (host_* / cluster_run / …) would
		// come back through this daemon's own dispatch, with the source on the
		// context already: one path, one policy, one audit row.
		Call:      func(c context.Context, r proto.Request) proto.Response { return s.dispatch(c, r) },
		Source:    sourceFor(ctx, req),
		SessionID: req.SessionID,
	}
	res := opstools.WriteOp(ctx, deps, req.Op, args)
	if res.IsError {
		return fail(sharedResultCode(res), res.ErrText, req.Host)
	}
	data, err := json.Marshal(res.Value)
	if err != nil {
		return fail(proto.ErrInternal, req.Op+": "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// sharedResultCode reads the protocol error code out of a shared-op failure
// (the result's JSON carries the same code the shared package's faces show).
func sharedResultCode(res opstools.Result) string {
	m, ok := res.Value.(map[string]any)
	if !ok {
		return proto.ErrConfig
	}
	e, ok := m["error"].(map[string]any)
	if !ok {
		return proto.ErrConfig
	}
	if code, _ := e["code"].(string); code != "" {
		return code
	}
	return proto.ErrConfig
}
