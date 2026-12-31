package opcap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

func allCaps() []string {
	out := make([]string, 0, len(serverauth.AllCaps))
	for _, c := range serverauth.AllCaps {
		out = append(out, string(c))
	}
	return out
}

// TestRequiredTable pins a representative row per capability and the rows most
// likely to be mis-filed by hand: the approval inbox, the audit trail, the
// session family, the two locks and the local-only operations.
func TestRequiredTable(t *testing.T) {
	rows := []struct {
		op        string
		caps      []string
		humanOnly bool
	}{
		// read
		{"hosts", []string{"read"}, false},
		{"health", []string{"read"}, false},
		{"sample", []string{"read"}, false},
		{"monitor_history", []string{"read"}, false},
		{"server_info", []string{"read"}, false},
		{"subscribe", []string{"read"}, false},
		{"unsubscribe", []string{"read"}, false},
		{"alerts_query", []string{"read"}, false},
		{"job_get", []string{"read"}, false},
		{"job_list", []string{"read"}, false},
		{"facts_get", []string{"read"}, false},
		{"check_run", []string{"read"}, false},
		{"runbook_show", []string{"read"}, false},
		{"script_list", []string{"read"}, false},
		{"script_export", []string{"read"}, false},
		{"cluster_diff", []string{"read"}, false},
		{"ssh_container_logs", []string{"read"}, false},
		{"ssh_k8s_describe", []string{"read"}, false},
		{"ssh_compose_logs", []string{"read"}, false},
		{"monitor_subscribe", []string{"read"}, false},
		{"schedule_list", []string{"read"}, false},
		{"policy_list", []string{"read"}, false},
		{"config_get", []string{"read"}, false},
		{"ops_status_get", []string{"read"}, false},
		// exec
		{"exec", []string{"exec"}, false},
		{"upload", []string{"exec"}, false},
		{"download", []string{"exec"}, false},
		{"job_cancel", []string{"exec"}, false},
		{"ssh_safe_config_set", []string{"exec"}, false},
		{"runbook_run", []string{"exec"}, false},
		{"cluster_run", []string{"exec"}, false},
		{"ssh_service_restart", []string{"exec"}, false},
		{"ssh_timer_trigger", []string{"exec"}, false},
		{"ssh_crontab_write", []string{"exec"}, false},
		{"ssh_firewall_write", []string{"exec"}, false},
		{"ssh_container_rm", []string{"exec"}, false},
		{"ssh_image_prune", []string{"exec"}, false},
		{"ssh_k8s_scale", []string{"exec"}, false},
		{"file_rename", []string{"exec"}, false},
		{"batch_upload", []string{"exec"}, false},
		{"ssh_compose_up", []string{"exec"}, false},
		// approve
		{"decide", []string{"approve"}, true},
		{"approval_list", []string{"approve"}, true},
		{"attach", []string{"approve"}, true},
		// audit
		{"audit_query", []string{"audit"}, true},
		{"ai_session_read", []string{"audit"}, true},
		{"ai_session_list", []string{"audit"}, true},
		{"ai_session_delete", []string{"audit"}, true},
		{"ai_session_save", []string{"audit"}, true},
		// session
		{"session_open", []string{"session"}, true},
		{"attach_session", []string{"session"}, true},
		{"session_input", []string{"session"}, true},
		{"session_resize", []string{"session"}, true},
		{"session_lease", []string{"session"}, true},
		{"session_close", []string{"session"}, true},
		{"upload_dir", []string{"session"}, true},
		{"download_dir", []string{"session"}, true},
		{"write_string", []string{"session"}, true},
		{"host_test", []string{"session"}, true},
		{"temp_host_save", []string{"session"}, true},
		{"temp_host_get", []string{"session"}, true},
		{"temp_host_forget", []string{"session"}, true},
		{"temp_host_set_password", []string{"session"}, true},
		{"temp_host_trust", []string{"session"}, true},
		{"fs_list", []string{"session"}, true},
		{"fs_home", []string{"session"}, true},
		{"fs_stat", []string{"session"}, true},
		{"fs_rename", []string{"session"}, true},
		{"fs_mkdir", []string{"session"}, true},
		{"fs_rm", []string{"session"}, true},
		// forward
		{"forward_list", []string{"forward"}, false},
		{"forward_start", []string{"forward"}, true},
		{"forward_stop", []string{"forward"}, true},
		// admin
		{"config_edit", []string{"admin"}, false},
		{"host_save", []string{"admin"}, false},
		{"group_delete", []string{"admin"}, false},
		{"host_move_group", []string{"admin"}, false},
		{"forward_save", []string{"admin"}, false},
		{"forward_delete", []string{"admin"}, false},
		{"script_save", []string{"admin"}, false},
		{"script_import", []string{"admin"}, false},
		{"cluster_delete", []string{"admin"}, false},
		{"policy_save", []string{"admin"}, false},
		{"policy_delete", []string{"admin"}, false},
		{"ops_status_save", []string{"admin"}, false},
		{"ai_memory_save", []string{"admin"}, false},
		{"settings_get", []string{"read"}, true},
		{"settings_set", []string{"admin"}, false},
		{"completer_prefs", []string{"admin"}, false},
		{"completer_abbr_add", []string{"admin"}, false},
		{"completer_abbr_delete", []string{"admin"}, false},
		{"completer_clear_host", []string{"admin"}, false},
		{"completer_import", []string{"admin"}, false},
		{"completer_record_add", []string{"admin"}, false},
		{"completer_state", []string{"read"}, true},
		{"completer_records_get", []string{"read"}, true},
		{"script_show", []string{"read"}, true},
		{"ai_models", []string{"read"}, true},
		{"vault_passwd", []string{"admin"}, true},
		{"device_list", []string{"admin"}, true},
		{"device_revoke", []string{"admin"}, true},
		{"schedule_save", []string{"admin"}, false},
		{"schedule_delete", []string{"admin"}, false},
		{"unlock", []string{"admin"}, true},
		{"vault_lock", []string{"admin"}, true},
		{"monitor_purge", []string{"admin"}, true},
		{"device_list", []string{"admin"}, true},
		{"device_revoke", []string{"admin"}, true},
		// copilot
		{"copilot_send", []string{"read"}, true},
		// the window's preference ops are no longer client-local: the daemon
		// serves them now that the window is a mux client (one protocol).
	}
	for _, r := range rows {
		caps, humanOnly, known := Required(r.op)
		if !known {
			t.Errorf("%s: known=false, want true", r.op)
			continue
		}
		sort.Strings(caps)
		want := append([]string(nil), r.caps...)
		sort.Strings(want)
		if len(caps) != len(want) || (len(want) > 0 && !reflect.DeepEqual(caps, want)) {
			t.Errorf("%s: caps = %v, want %v", r.op, caps, want)
		}
		if humanOnly != r.humanOnly {
			t.Errorf("%s: humanOnly = %v, want %v", r.op, humanOnly, r.humanOnly)
		}
	}
}

// TestGroupCounts catches a whole line moved into the wrong group, which the
// row table above could miss when it names only a sample.
func TestGroupCounts(t *testing.T) {
	want := map[string]int{
		"read":          36,
		"read+human":    6,
		"exec":          70,
		"approve+human": 3,
		"audit+human":   5,
		"session+human": 21,
		"forward":       1,
		"forward+human": 2,
		"admin":         26,
		"admin+human":   6,
	}
	got := map[string]int{}
	for _, op := range Names() {
		caps, humanOnly, known := Required(op)
		if !known {
			t.Fatalf("%s: Names() lists an unknown op", op)
		}
		key := strings.Join(caps, "+")
		if humanOnly {
			key += "+human"
		}
		if len(caps) == 0 {
			key = "local"
		}
		got[key]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("group counts = %v, want %v", got, want)
	}
}

func TestUnknownAndRemoved(t *testing.T) {
	if _, _, known := Required("no_such_op"); known {
		t.Errorf("Required(no_such_op) is known, want unknown")
	}
	if err := Allowed("no_such_op", serverauth.KindDesktop, allCaps()); err == nil {
		t.Errorf("Allowed(no_such_op) = nil, want an error (fail closed)")
	}
	if !IsRemoved("lock") {
		t.Errorf("lock is not listed as removed")
	}
	if _, _, known := Required("lock"); known {
		t.Errorf("lock must not be in the table")
	}
	err := Allowed("lock", serverauth.KindDesktop, allCaps())
	if err == nil || !strings.Contains(err.Error(), "vault_lock") {
		t.Errorf("Allowed(lock) = %v, want an error naming vault_lock", err)
	}
}

// TestAllowedOutcomes is the four answers the accept loop can get: allowed, a
// missing capability, a machine kind on a human-only operation, and a removed
// or unknown operation.
func TestAllowedOutcomes(t *testing.T) {
	// allowed: a human cli device with what the op needs.
	if err := Allowed("exec", serverauth.KindCLI, []string{"exec"}); err != nil {
		t.Errorf("Allowed(exec, cli, [exec]) = %v, want nil", err)
	}
	if err := Allowed("audit_query", serverauth.KindDesktop, []string{"audit"}); err != nil {
		t.Errorf("Allowed(audit_query, desktop, [audit]) = %v, want nil", err)
	}
	// a machine kind with read and exec may read and run, and nothing else.
	if err := Allowed("hosts", serverauth.KindMCP, []string{"read", "exec"}); err != nil {
		t.Errorf("Allowed(hosts, mcp, [read exec]) = %v, want nil", err)
	}
	// missing capability.
	if err := Allowed("exec", serverauth.KindDesktop, []string{"read"}); err == nil {
		t.Errorf("Allowed(exec, desktop, [read]) = nil, want an error")
	}
	// machine kind on a human-only op: refused even when the caps were handed
	// over as if they were a human's.
	for _, op := range []string{"decide", "approval_list", "audit_query", "ai_session_read", "unlock", "vault_lock", "session_open", "attach_session", "fs_rm", "forward_start", "forward_stop", "copilot_send"} {
		for _, kind := range []string{serverauth.KindMCP, serverauth.KindAI} {
			if err := Allowed(op, kind, allCaps()); err == nil {
				t.Errorf("Allowed(%s, %s, all caps) = nil, want an error", op, kind)
			}
		}
	}
	// a human kind with the right caps is allowed on those same ops.
	for _, op := range []string{"decide", "audit_query", "unlock", "session_open", "forward_stop"} {
		if err := Allowed(op, serverauth.KindDesktop, allCaps()); err != nil {
			t.Errorf("Allowed(%s, desktop, all caps) = %v, want nil", op, err)
		}
	}
	// an empty kind is refused rather than treated as a human.
	if err := Allowed("exec", "  ", []string{"exec"}); err == nil {
		t.Errorf("Allowed(exec, empty kind) = nil, want an error")
	}
	// the kind is trimmed and lowered before the machine-kind check.
	if err := Allowed("decide", " MCP ", allCaps()); err == nil {
		t.Errorf("Allowed(decide, MCP with spaces) = nil, want an error")
	}
}

// TestTableIntegrity checks the whole table: every capability is one of the
// seven from serverauth, a local operation needs nothing, and a human-only row
// really is refused to both machine kinds.
func TestTableIntegrity(t *testing.T) {
	for _, op := range Names() {
		caps, humanOnly, known := Required(op)
		if !known {
			t.Fatalf("%s: unknown", op)
		}
		for _, c := range caps {
			if !serverauth.ValidCap(serverauth.Cap(c)) {
				t.Errorf("%s: capability %q is not one of the seven", op, c)
			}
		}
		if IsLocal(op) {
			if len(caps) != 0 || humanOnly {
				t.Errorf("%s: local op has caps %v / humanOnly %v, want neither", op, caps, humanOnly)
			}
			continue
		}
		if len(caps) == 0 {
			t.Errorf("%s: server op needs no capability", op)
		}
		if humanOnly {
			for _, kind := range []string{serverauth.KindMCP, serverauth.KindAI} {
				if err := Allowed(op, kind, allCaps()); err == nil {
					t.Errorf("%s: human-only op allowed for %s", op, kind)
				}
			}
		} else {
			if err := Allowed(op, serverauth.KindDesktop, caps); err != nil {
				t.Errorf("%s: human desktop with its own caps refused: %v", op, err)
			}
		}
		if err := Allowed(op, serverauth.KindDesktop, nil); err == nil {
			t.Errorf("%s: allowed with no capabilities at all", op)
		}
	}
}

// TestTopicRequired pins the per-topic capability of a subscription. The
// subscribe operation itself only needs read, so this table is what keeps a
// reader out of the approval inbox and the audit trail.
func TestTopicRequired(t *testing.T) {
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
	for topic, cap := range want {
		got, ok := TopicRequired(topic)
		if !ok || got != cap {
			t.Errorf("TopicRequired(%q) = (%q, %v), want (%q, true)", topic, got, ok, cap)
		}
	}
	if _, ok := TopicRequired("no_such_topic"); ok {
		t.Errorf("TopicRequired(no_such_topic) is known, want unknown (fail closed)")
	}
	if len(want) != 8 {
		t.Fatalf("test lists %d topics, want 8", len(want))
	}
}

func TestLocalOps(t *testing.T) {
	// There are no client-local operations left in the table: every op the
	// window used to answer in-process (its preferences, the completer store,
	// the settings whitelist) is served by the daemon now, so the desktop over
	// local IPC and the browser over WebSocket read and write the same state.
	for _, op := range []string{
		"settings_get", "settings_set",
		"completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host",
	} {
		if IsLocal(op) {
			t.Errorf("%s is marked local, want a server op", op)
		}
		if _, _, known := Required(op); !known {
			t.Errorf("%s is missing from the table", op)
		}
	}
	for _, op := range []string{"hosts", "exec", "audit_query", "vault_lock"} {
		if IsLocal(op) {
			t.Errorf("%s is marked local, want a server op", op)
		}
	}
}

// TestSourceForLocal pins the one place a client may declare its source: a
// local IPC mux connection's hello.client.name, and only between the two human
// sources (gui or cli).
func TestSourceForLocal(t *testing.T) {
	cases := map[string]string{
		"gui":            proto.SourceGUI,
		"GUI":            proto.SourceGUI,
		"  gui  ":        proto.SourceGUI,
		"hufu-gui":       proto.SourceGUI,
		"hufu-gui/0.4.0": proto.SourceGUI,
		"":               proto.SourceCLI,
		"cli":            proto.SourceCLI,
		"hufu-ssh":       proto.SourceCLI,
		"ai":             proto.SourceCLI,
		"mcp":            proto.SourceCLI,
		"server":         proto.SourceCLI,
		"tls":            proto.SourceCLI,
		"desktop":        proto.SourceCLI,
	}
	for name, want := range cases {
		if got := SourceForLocal(name); got != want {
			t.Errorf("SourceForLocal(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestOpGroupsCovered reads internal/mcp's opGroups — the authoritative list of
// catalogue operations — and fails when a name in it is missing from this
// table (or the list shrank, which would mean the test stopped testing).
func TestOpGroupsCovered(t *testing.T) {
	names := opGroupsNames(t)
	if len(names) < 100 {
		t.Fatalf("parsed only %d op groups from internal/mcp/tools_op.go, expected the full catalogue", len(names))
	}
	var missing []string
	for _, name := range names {
		if _, _, known := Required(name); !known {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("%d catalogue operations are missing from the opcap table: %v", len(missing), missing)
	}
}

// opGroupsNames parses the opGroups map out of internal/mcp/tools_op.go. The
// map is unexported, and reaching for it through the package would drag the
// whole MCP server into this test; the source file is the same authority.
func opGroupsNames(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "mcp", "tools_op.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if name.Name != "opGroups" || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					t.Fatalf("opGroups is not a map literal in %s", path)
				}
				for _, elt := range lit.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					bl, ok := kv.Key.(*ast.BasicLit)
					if !ok {
						continue
					}
					s, err := strconv.Unquote(bl.Value)
					if err != nil {
						continue
					}
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// TestPreAuthNotInTable documents the one ordering rule the accept loop must
// keep: hello and pair are answered before a device exists, so they are named
// by IsPreAuth and deliberately absent from the capability table. Asking
// Allowed about them is an unknown op — a refusal — which is why the caller
// must check IsPreAuth first.
func TestPreAuthNotInTable(t *testing.T) {
	for _, op := range []string{"hello", "pair"} {
		if !IsPreAuth(op) {
			t.Errorf("IsPreAuth(%q) = false, want true", op)
		}
		if _, _, known := Required(op); known {
			t.Errorf("%s is in the capability table, want pre-auth only", op)
		}
		if err := Allowed(op, serverauth.KindDesktop, allCaps()); err == nil {
			t.Errorf("Allowed(%q) = nil, want unknown-op refusal", op)
		}
	}
	for _, op := range []string{"exec", "hosts", "audit_query", "unlock"} {
		if IsPreAuth(op) {
			t.Errorf("IsPreAuth(%q) = true, want false", op)
		}
	}
}

// TestSourceFor pins the kind-to-source mapping the accept loop uses instead of
// the Source field a request carries. Every paired device kind must map, the
// local socket is cli, and no device kind may produce the two sources that
// belong to the server itself (server, tls).
func TestSourceFor(t *testing.T) {
	cases := map[string]string{
		serverauth.KindDesktop: proto.SourceGUI,
		serverauth.KindCLI:     proto.SourceCLI,
		serverauth.KindAgent:   proto.SourceCLI,
		serverauth.KindMCP:     proto.SourceMCP,
		serverauth.KindAI:      proto.SourceAI,
		LocalKind:              proto.SourceCLI,
		" DESKTOP ":            proto.SourceGUI,
	}
	for kind, want := range cases {
		if got := SourceFor(kind); got != want {
			t.Errorf("SourceFor(%q) = %q, want %q", kind, got, want)
		}
	}
	if got := SourceFor(wire.DeviceLocal); got != proto.SourceCLI {
		t.Errorf("SourceFor(wire.DeviceLocal) = %q, want %q", got, proto.SourceCLI)
	}
	if wire.DeviceLocal != LocalKind {
		t.Errorf("wire.DeviceLocal = %q but opcap.LocalKind = %q", wire.DeviceLocal, LocalKind)
	}
	// every paired kind is mapped: none of them may fall through to "".
	for _, kind := range serverauth.AllKinds {
		got := SourceFor(kind)
		if got == "" {
			t.Errorf("SourceFor(%q) = empty, want a source", kind)
		}
		if got == proto.SourceServer || got == proto.SourceTLS {
			t.Errorf("SourceFor(%q) = %q; those two sources belong to the server itself", kind, got)
		}
	}
	// the two server-owned sources never come from a device.
	for _, kind := range append(append([]string{}, serverauth.AllKinds...), LocalKind) {
		if got := SourceFor(kind); got == proto.SourceServer || got == proto.SourceTLS {
			t.Errorf("SourceFor(%q) = %q, want a client source", kind, got)
		}
	}
	// fail closed: an unknown or empty kind maps to nothing.
	for _, kind := range []string{"", "  ", "unknown", "root", "desktop2"} {
		if got := SourceFor(kind); got != "" {
			t.Errorf("SourceFor(%q) = %q, want empty (fail closed)", kind, got)
		}
	}
}
