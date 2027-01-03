package daemon

// The gates around the legacy path and the audit rows of harness steps:
// B1 (an op with no handler is unsupported, usage is for bad arguments), B2
// (a model-facing request without a paired device is held to the same
// capability table a paired ai/mcp device is held to), I2 (a step that audits
// itself writes that row only on the paths that have no request row) and I6
// (forward_start / forward_stop carry the tunnel in the audit detail).

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// W8-B1: an op the table lists but no handler implements, and an op nobody
// knows, both answer unsupported (exit 1) — the same answer the mux gate
// gives. usage stays for a real op with a bad argument.
func TestUnknownOpIsUnsupportedAndUsageIsForArguments(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	for _, op := range []string{"ssh_safe_rm", "ssh_container_list", "host_save", "no_such_op"} {
		resp := s.dispatch(ctx, proto.Request{Op: op})
		if resp.Error == nil || resp.Error.Code != proto.ErrUnsupported {
			t.Fatalf("%s: resp = %+v, want unsupported", op, resp.Error)
		}
		if got := resp.ExitCodeFor(); got != proto.ExitUsage {
			t.Fatalf("%s: exit = %d, want %d (unsupported is usage-class)", op, got, proto.ExitUsage)
		}
	}

	// The batch that used to answer unsupported on the daemon now has a
	// handler: a usage error (or a real answer) proves it reached one.
	for _, op := range []string{"device_list", "policy_list", "script_list", "settings_get"} {
		resp := s.dispatch(ctx, proto.Request{Op: op})
		if resp.Error != nil && resp.Error.Code == proto.ErrUnsupported {
			t.Fatalf("%s: still unsupported on the daemon: %+v", op, resp.Error)
		}
	}

	// A real op with a missing argument is still a usage error.
	if resp := s.dispatch(ctx, proto.Request{Op: proto.OpConfigEdit}); resp.Error == nil || resp.Error.Code != proto.ErrUsage {
		t.Fatalf("config_edit without a payload = %+v, want usage", resp.Error)
	}
	if resp := s.dispatch(ctx, proto.Request{Op: proto.OpScheduleSave}); resp.Error == nil || resp.Error.Code != proto.ErrUsage {
		t.Fatalf("schedule_save without arguments = %+v, want usage", resp.Error)
	}
}

// W8-B2: a local AI / MCP request (claimed source, no paired device) may not
// call the admin, audit, approve, session or forward ops that a paired ai/mcp
// device is refused. read and exec stay available, and the human paths stay
// exactly as they were.
func TestLegacyModelRequestsAreHeldToTheMachineCapTable(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")

	refused := []string{
		"device_list", "device_revoke", "unlock", "vault_lock", "monitor_purge", // admin, human-only
		"config_edit", "schedule_save", "schedule_delete", "policy_save", "host_save", // admin
		"audit_query", "ai_session_read", // audit
		"approval_list", "decide", // approve
		"session_open", "fs_list", // session
		"forward_list", "forward_start", "forward_stop", // forward
		"copilot_send", // read, human-only
	}
	for _, src := range []string{proto.SourceAI, proto.SourceMCP} {
		ctx := withRequestSource(context.Background(), src)
		for _, op := range refused {
			resp := s.dispatch(ctx, proto.Request{Op: op, Source: src})
			if resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
				t.Errorf("%s from %s = %+v, want blocked", op, src, resp.Error)
			}
		}
	}

	// read and exec still reach a model.
	aiCtx := withRequestSource(context.Background(), proto.SourceAI)
	for _, op := range []string{proto.OpHosts, proto.OpAlertsQuery, "job_list", "schedule_list", "policy_list"} {
		if resp := s.dispatch(aiCtx, proto.Request{Op: op, Source: proto.SourceAI}); resp.Error != nil && resp.Error.Code == proto.ErrBlocked {
			t.Errorf("%s from ai was blocked: %+v", op, resp.Error)
		}
	}
	// A removed op is refused to a model (it may not shut the server down).
	if resp := s.dispatch(aiCtx, proto.Request{Op: proto.OpLock, Source: proto.SourceAI}); resp.Error == nil || resp.Error.Code != proto.ErrUnsupported {
		t.Errorf("lock from ai = %+v, want unsupported", resp.Error)
	}

	// The human paths keep their rules: CLI still reaches an admin op (the
	// edit itself is refused for another reason, not blocked).
	cliCtx := withRequestSource(context.Background(), proto.SourceCLI)
	if resp := s.dispatch(cliCtx, proto.Request{Op: "schedule_list", Source: proto.SourceCLI}); !resp.OK {
		t.Errorf("schedule_list from cli = %+v", resp.Error)
	}
	if resp := s.dispatch(cliCtx, proto.Request{Op: proto.OpConfigEdit, Source: proto.SourceCLI}); resp.Error == nil || resp.Error.Code == proto.ErrBlocked {
		t.Errorf("config_edit from cli must not be blocked by the model gate: %+v", resp.Error)
	}

	// On the mux path the real device is checked by muxGate, never the claimed
	// source: a CLI device holding only read is judged by its device.
	devCtx := withDevice(withRequestSource(context.Background(), proto.SourceCLI),
		wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}})
	if perr := legacyModelGate(devCtx, proto.Request{Op: "audit_query"}); perr != nil {
		t.Fatalf("a mux request must be left to muxGate: %+v", perr)
	}
}

// W8-I2: a harness step that audits itself (a shell, a tunnel) writes its own
// row only when no connection device is on the context — the mux request is
// audited once, with the device identity, by recordMux.
func TestHarnessAuditRowOnlyWithoutADevice(t *testing.T) {
	if !auditOwnRow(context.Background()) {
		t.Fatal("the legacy/in-process path must own its audit row")
	}
	dev := wire.DeviceIdentity{ID: "dev-1", Name: "alice", Kind: wire.DeviceCLI, Caps: []string{"forward"}}
	if auditOwnRow(withDevice(context.Background(), dev)) {
		t.Fatal("a mux request must leave the row to recordMux")
	}

	s := newTestServer(t, nil, "correct-horse")
	// A tunnel whose row belongs to the mux request writes nothing on Close.
	muxFw := &Forward{srv: s, host: "h1", kind: ForwardLocal, listen: "127.0.0.1:1",
		ownAudit: auditOwnRow(withDevice(context.Background(), dev))}
	before := len(readAuditRows(t, s))
	if err := muxFw.Close(); err != nil {
		t.Fatal(err)
	}
	if got := len(readAuditRows(t, s)); got != before {
		t.Fatalf("Close wrote %d row(s) for a mux tunnel, want 0", got-before)
	}
	// The window's tunnel does write its own "forward stopped" row.
	winFw := &Forward{srv: s, host: "h1", kind: ForwardLocal, listen: "127.0.0.1:2",
		ownAudit: auditOwnRow(context.Background())}
	if err := winFw.Close(); err != nil {
		t.Fatal(err)
	}
	row := lastAuditRow(t, s)
	if row["op"] != "forward" {
		t.Fatalf("the window tunnel's Close row = %v", row)
	}
	if remote, _ := row["remote"].(string); !strings.Contains(remote, "127.0.0.1:2 stopped") {
		t.Fatalf("the window tunnel's Close row = %v", row)
	}
}

// W8-I6: forward_start and forward_stop carry the tunnel (id, rule, host) in
// the audit row's detail, and the row is one per action with the device
// identity of the connection that made it.
func TestForwardOpsAuditDetailOnTheMuxPath(t *testing.T) {
	s, _, _ := forwardTestServer(t)
	mc := forwardConn("conn-1")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	ctx = withDevice(ctx, mc.dev)
	ctx, _ = withApproverSlot(ctx)

	startReq := proto.Request{Op: "forward_start", Host: "h1"}
	startRaw := forwardRaw(t, map[string]any{
		"host": "h1", "kind": "local", "listen": "127.0.0.1:8080", "target": "10.0.0.5:80",
	})
	resp, detail := s.muxDispatch(ctx, mc, "r1", startReq, startRaw)
	if !resp.OK || resp.ForwardID == "" {
		t.Fatalf("forward_start = %+v", resp)
	}
	for _, want := range []string{resp.ForwardID, "127.0.0.1:8080", "10.0.0.5:80", "started"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("forward_start detail = %q, want %q in it", detail, want)
		}
	}
	s.recordMux(ctx, mc, startReq, resp, detail, "req-1")
	row := lastAuditRow(t, s)
	if row["op"] != "forward_start" || row["device_id"] != mc.dev.ID || row["ok"] != true {
		t.Fatalf("forward_start audit row = %v", row)
	}
	if d, _ := row["detail"].(string); !strings.Contains(d, resp.ForwardID) {
		t.Fatalf("audit detail = %v, want the forward id %s", row["detail"], resp.ForwardID)
	}
	if got := countAuditOp(t, s, "forward_start"); got != 1 {
		t.Fatalf("forward_start rows = %d, want 1", got)
	}

	stopReq := proto.Request{Op: "forward_stop", Host: "h1"}
	stopRaw, _ := json.Marshal(map[string]any{"args": map[string]any{"forward_id": resp.ForwardID}})
	resp, detail = s.muxDispatch(ctx, mc, "r2", stopReq, stopRaw)
	if !resp.OK {
		t.Fatalf("forward_stop = %+v", resp)
	}
	for _, want := range []string{resp.ForwardID, "127.0.0.1:8080", "stopped"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("forward_stop detail = %q, want %q in it", detail, want)
		}
	}
	s.recordMux(ctx, mc, stopReq, resp, detail, "req-2")
	row = lastAuditRow(t, s)
	if row["op"] != "forward_stop" || row["device_id"] != mc.dev.ID {
		t.Fatalf("forward_stop audit row = %v", row)
	}
	if got := countAuditOp(t, s, "forward_stop"); got != 1 {
		t.Fatalf("forward_stop rows = %d, want 1", got)
	}

	// forward_list has nothing to name in its detail.
	listResp, listDetail := s.muxDispatch(ctx, mc, "r3", proto.Request{Op: "forward_list"}, nil)
	if !listResp.OK || listDetail != "" {
		t.Fatalf("forward_list = %+v detail=%q, want ok with no detail", listResp, listDetail)
	}
}

// W8-B3: the subscription topic table and the wire's topic list name the same
// eight topics, each with the capability it is documented to need. A topic the
// wire knows but the table does not would fail closed for every subscriber; a
// topic the table knows but the wire does not is dead weight.
func TestTopicCapsAndWireTopicsAgree(t *testing.T) {
	want := map[string]string{
		"approvals": "approve",
		"audit":     "audit",
		"sessions":  "session",
		"forwards":  "forward",
		"alerts":    "read",
		"monitor":   "read",
		"jobs":      "read",
		"config":    "read",
	}
	if len(wire.Topics) != len(want) {
		t.Fatalf("wire.Topics has %d entries, the table has %d", len(wire.Topics), len(want))
	}
	seen := map[string]bool{}
	for _, topic := range wire.Topics {
		seen[topic] = true
		need, known := opcap.TopicRequired(topic)
		if !known {
			t.Errorf("wire topic %q has no capability in opcap.TopicRequired", topic)
			continue
		}
		if need != want[topic] {
			t.Errorf("topic %q needs %q, want %q", topic, need, want[topic])
		}
	}
	for topic := range want {
		if !seen[topic] {
			t.Errorf("topic %q is in the table but not in wire.Topics", topic)
		}
	}
	for _, topic := range []string{"", "nope", "approval", "alerts2", "Approvals"} {
		if _, known := opcap.TopicRequired(topic); known {
			t.Errorf("unknown topic %q is accepted by TopicRequired (want fail closed)", topic)
		}
	}
}
