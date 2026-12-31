// Package opcap is the one table that says which of the seven device
// capabilities each operation needs (design round #150, #185, #188, #199).
//
// It holds no capability names of its own: the seven values come from
// internal/serverauth, which is the single definition of what a capability is
// and which kinds may hold it. opcap only maps an operation name onto them, so
// the server's accept loop can ask one question — may this device call this
// operation — and fail closed when the table has never heard of an operation.
//
// # Fail closed
//
// Required returns known=false for an operation that is not in the table and
// Allowed returns an error for it: a caller must refuse an unknown operation
// rather than let it through by default. A typo in a permission table that
// lets everything through is worse than an outage, because nothing reports it.
//
// # Human-only operations
//
// A machine device (kind mcp or ai) may never hold the human-only
// capabilities, so it can never pass the capability check for an operation
// needing one of them. The human-only rule on the operation is the second
// lock: operations such as the approval inbox, the audit trail, unlock and the
// interactive session are refused to a machine kind even if a buggy caller
// handed its capabilities over as if they were a human's.
//
// # Pre-auth operations
//
// hello and pair are answered before any device is authenticated, so they are
// deliberately not in this table: a capability check must never be the thing
// that decides whether a connection may say hello. An accept loop answers
// IsPreAuth operations first, then authenticates the device, and only then
// asks Allowed. The legacy local IPC connection reports the transport
// pseudo-kind local with all seven capabilities; it is not a device ledger
// entry and is never passed to serverauth.ValidateCaps.
//
// # What this package does not decide
//
// It answers "may this device call this operation" and nothing more. Whether
// an operation needs an approval, whether the host policy allows a command and
// what the audit trail records are other packages' business.
package opcap

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// The seven capabilities, by their single definition in internal/serverauth.
// Aliases only: opcap never defines a value of its own.
const (
	capRead    = serverauth.CapRead
	capExec    = serverauth.CapExec
	capSession = serverauth.CapSession
	capForward = serverauth.CapForward
	capApprove = serverauth.CapApprove
	capAudit   = serverauth.CapAudit
	capAdmin   = serverauth.CapAdmin
)

// rule is what one operation needs.
type rule struct {
	caps      []serverauth.Cap
	humanOnly bool
	// local marks an operation the client answers itself: it never reaches the
	// server, so no capability check applies. It is in the table only so the
	// catalogue stays closed (the op groups in internal/mcp list the same
	// names, and a test compares the two).
	local bool
}

func readCap() rule      { return rule{caps: []serverauth.Cap{capRead}} }
func readHuman() rule    { return rule{caps: []serverauth.Cap{capRead}, humanOnly: true} }
func execCap() rule      { return rule{caps: []serverauth.Cap{capExec}} }
func approveCap() rule   { return rule{caps: []serverauth.Cap{capApprove}, humanOnly: true} }
func auditCap() rule     { return rule{caps: []serverauth.Cap{capAudit}, humanOnly: true} }
func sessionCap() rule   { return rule{caps: []serverauth.Cap{capSession}, humanOnly: true} }
func forwardCap() rule   { return rule{caps: []serverauth.Cap{capForward}} }
func forwardHuman() rule { return rule{caps: []serverauth.Cap{capForward}, humanOnly: true} }
func adminCap() rule     { return rule{caps: []serverauth.Cap{capAdmin}} }
func adminHuman() rule   { return rule{caps: []serverauth.Cap{capAdmin}, humanOnly: true} }
func localOp() rule      { return rule{local: true} }

// Removed lists operations that existed on the protocol 1 wire path and are
// gone in protocol 2. They are not unknown by accident: lock used to shut the
// whole daemon down, and vault_lock (admin, human-only) replaced it. A caller
// answers one with proto.ErrUnsupported.
var Removed = []string{"lock"}

// IsRemoved reports whether op was removed from the wire protocol.
func IsRemoved(op string) bool {
	for _, r := range Removed {
		if r == op {
			return true
		}
	}
	return false
}

// PreAuth lists the operations a connection may send before any device is
// authenticated. They are not in the table on purpose: the accept loop answers
// them first (see the package comment) and only then asks Allowed, so a
// capability mistake can never close the door on hello or open the door to
// anything else.
var PreAuthOps = []string{"hello", "pair"}

// IsPreAuth reports whether op is answered before authentication.
func IsPreAuth(op string) bool {
	for _, p := range PreAuthOps {
		if p == op {
			return true
		}
	}
	return false
}

// IsLocal reports whether op is answered by the client itself and never sent
// to the server.
func IsLocal(op string) bool {
	r, ok := table[op]
	return ok && r.local
}

// table maps every operation name to its rule. It is built once, at start.
var table = buildTable()

// buildTable lays the catalogue out by capability, one group per capability,
// so a line added to the wrong group is visible in the diff.
func buildTable() map[string]rule {
	t := make(map[string]rule, 160)
	add := func(r rule, ops ...string) {
		for _, op := range ops {
			if _, dup := t[op]; dup {
				panic("opcap: operation listed twice: " + op)
			}
			t[op] = r
		}
	}

	// read — the wire operations that only look, then the catalogue's readers.
	add(readCap(),
		"hosts", "ping", "health", "sample", "server_info", "subscribe", "unsubscribe",
		"alerts_query", "job_get", "job_list",
		"ssh_health", "ssh_sample", "monitor_history",
		"facts_get", "check_run", "runbook_list", "runbook_show",
		"script_list", "script_export",
		"cluster_list", "cluster_monitor", "cluster_diff",
		"ssh_container_list", "ssh_container_logs", "ssh_container_images",
		"ssh_k8s_get", "ssh_k8s_logs", "ssh_k8s_describe",
		"ssh_compose_ls", "ssh_compose_ps", "ssh_compose_logs",
		"monitor_subscribe", "schedule_list", "policy_list",
		// one protocol: the sanitized catalogue view and the ops workbench
		// status are reads (secrets only ever come back as references).
		"config_get", "ops_status_get",
	)

	// exec — anything that runs a command on a host or moves bytes.
	add(execCap(),
		"exec", "upload", "download", "job_cancel",
		"ssh_safe_account", "ssh_safe_chmod", "ssh_safe_chown", "ssh_safe_config_set",
		"ssh_safe_cron", "ssh_safe_dd", "ssh_safe_firewall", "ssh_safe_kill",
		"ssh_safe_mkfs", "ssh_safe_mount", "ssh_safe_package", "ssh_safe_rm",
		"ssh_safe_rsync", "ssh_safe_service", "ssh_safe_system", "ssh_safe_write",
		"runbook_run", "cluster_run",
		"ssh_service_start", "ssh_service_stop", "ssh_service_restart",
		"ssh_service_reload", "ssh_service_enable", "ssh_service_disable",
		"ssh_timer_start", "ssh_timer_stop", "ssh_timer_enable",
		"ssh_timer_disable", "ssh_timer_trigger",
		"ssh_crontab_write", "ssh_firewall_write",
		"ssh_container_start", "ssh_container_stop", "ssh_container_restart",
		"ssh_container_rm", "ssh_container_create", "ssh_container_import",
		"ssh_container_upgrade", "ssh_container_edit", "ssh_container_commit",
		"ssh_container_export",
		"ssh_container_network_create", "ssh_container_network_rm",
		"ssh_container_volume_create", "ssh_container_volume_rm", "ssh_container_volume_prune",
		"ssh_container_config_create", "ssh_container_config_rm",
		"ssh_image_pull", "ssh_image_build", "ssh_image_prune", "ssh_image_builder_prune",
		"ssh_image_push", "ssh_image_tag", "ssh_image_save", "ssh_image_rm",
		"ssh_k8s_scale", "ssh_k8s_rollout_restart", "ssh_k8s_delete",
		"file_mkdir", "file_rename", "batch_upload",
		"ssh_compose_up", "ssh_compose_down", "ssh_compose_restart", "ssh_compose_create",
	)

	// approve — the approval inbox and its answer. attach is the legacy front
	// end stream, which carries approval events only.
	add(approveCap(), "decide", "approval_list", "attach")

	// audit — the audit trail and the AI transcripts behind it.
	add(auditCap(), "audit_query", "ai_session_read", "ai_session_save", "ai_session_list", "ai_session_delete")

	// session — an interactive shell and the file panel that rides on it. The
	// temporary connection table and the connection test are here too: they
	// dial a host (or describe one to dial), which is the session capability's
	// business and is refused to a machine kind — a model that could register
	// a temporary host could reach a host the catalogue hides from it.
	add(sessionCap(),
		"session_open", "attach_session", "session_input", "session_resize",
		"session_lease", "session_close",
		"fs_list", "fs_stat", "fs_rename", "fs_mkdir", "fs_rm", "fs_home",
		"upload_dir", "download_dir", "write_string",
		"host_test",
		"temp_host_save", "temp_host_get", "temp_host_forget",
		"temp_host_set_password", "temp_host_trust",
	)

	// forward — listing a tunnel is reading; starting or stopping one is not.
	add(forwardCap(), "forward_list")
	add(forwardHuman(), "forward_start", "forward_stop")

	// admin — the catalogue, the flows, the schedules, the device ledger and the two
	// vault locks. policy_save/policy_delete (design #123), schedule_save/
	// schedule_delete (the scheduler pair) and device_list/device_revoke (#121)
	// are named by the design before their implementation lands: reserving the
	// name here means such an op is refused for the missing capability instead
	// of being unknown, and device list/revoke stays out of a machine kind.
	add(adminCap(),
		"config_edit",
		"host_save", "host_delete", "group_save", "group_delete", "host_move_group",
		"forward_save", "forward_delete",
		"script_save", "script_delete", "script_import",
		"cluster_save", "cluster_delete",
		"policy_save", "policy_delete", "schedule_save", "schedule_delete",
		// the window's own preferences and the ops workbench status are
		// server-side state now that the window is a mux client: changing
		// them is admin, never a machine kind (a paired ai/mcp device never
		// holds admin).
		"settings_set", "completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host",
		"completer_import", "completer_record_add",
		"ops_status_save", "ai_memory_save",
	)
	add(adminHuman(), "unlock", "vault_lock", "vault_passwd", "monitor_purge", "device_list", "device_revoke")

	// copilot_send drives the server-side Copilot loop with the server's model
	// key, so a machine kind is kept out of it: an AI must not puppet the
	// Copilot (that is how two model loops end up talking to each other).
	// settings_get reads the window's own preferences on the server machine:
	// a human reader's right, never a machine's. completer_state is the same
	// kind of read (the stored command history is the user's own), and so is
	// completer_records_get — the raw history records behind it — while
	// script_show reads one of the user's own script documents whole.
	// ai_models spends the server's model key on a listing, so it sits beside
	// copilot_send: read, human-only.
	add(readHuman(), "copilot_send", "settings_get", "completer_state", "completer_records_get", "script_show", "ai_models")

	return t
}

// Required returns which of the seven capabilities op needs, whether the
// operation is refused to a machine kind, and whether the table knows the
// operation at all. unknown (known=false) must be answered with a refusal:
// fail closed.
//
// A local operation (settings_get and friends, answered by the client) has no
// capabilities; the caller never sees one on the wire.
func Required(op string) (caps []string, humanOnly bool, known bool) {
	r, ok := table[op]
	if !ok {
		return nil, false, false
	}
	out := make([]string, 0, len(r.caps))
	for _, c := range r.caps {
		out = append(out, string(c))
	}
	return out, r.humanOnly, true
}

// Allowed answers the one question the accept loop asks: may a device of this
// kind, holding these capabilities, call this operation? A nil error means
// yes.
//
// It refuses, in this order: a removed operation, an operation the table does
// not know, an empty kind, a missing capability, and a machine kind calling a
// human-only operation. The kind is compared case-insensitively after
// trimming; an unknown kind string is not refused here (the caller has
// already authenticated the device through internal/serverauth, which is where
// the five kinds are validated) — only the machine kinds are told apart, and
// that is what the human-only rule turns on.
func Allowed(op, kind string, caps []string) error {
	if IsRemoved(op) {
		return fmt.Errorf("op %q was removed in protocol 2 (use vault_lock)", op)
	}
	r, ok := table[op]
	if !ok {
		return fmt.Errorf("unknown op %q", op)
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return fmt.Errorf("op %q: device kind is required", op)
	}
	for _, want := range r.caps {
		if !serverauth.HasCap(caps, want) {
			return fmt.Errorf("op %q needs capability %q", op, want)
		}
	}
	if r.humanOnly && serverauth.IsMachineKind(k) {
		return fmt.Errorf("op %q is human-only; a %q device may not call it", op, k)
	}
	return nil
}

// topicCaps is the capability a subscription topic needs on top of the
// subscribe operation's own read rule: subscribing to approvals is an
// approver's right, the audit trail needs audit, a session's events need
// session, tunnel events need forward, and everything else is reading.
var topicCaps = map[string]serverauth.Cap{
	"approvals": capApprove,
	"audit":     capAudit,
	"sessions":  capSession,
	"forwards":  capForward,
	"alerts":    capRead,
	"monitor":   capRead,
	"jobs":      capRead,
	"config":    capRead,
}

// TopicRequired returns the capability a subscription topic needs, and whether
// the topic is known. A subscribe request must be checked per topic as well as
// by its operation: the operation alone would let a reader subscribe to the
// approval inbox. An unknown topic is refused (fail closed) — a server may not
// guess what a client meant.
func TopicRequired(topic string) (string, bool) {
	c, ok := topicCaps[topic]
	if !ok {
		return "", false
	}
	return string(c), true
}

// Names returns every operation in the table, sorted. It is for tests and for
// the server's catalogue dump; nothing on the hot path calls it.
func Names() []string {
	out := make([]string, 0, len(table))
	for op := range table {
		out = append(out, op)
	}
	sort.Strings(out)
	return out
}

// LocalKind is the transport pseudo-kind a local IPC connection reports: it is
// wire.DeviceLocal and never a device ledger entry (see internal/serverauth).
const LocalKind = "local"

// SourceFor maps an authenticated device kind onto the audit source a request
// from that device is recorded with — and, more importantly, the source the
// approval policy is chosen by.
//
// A request does not get to pick its own source on the network path: the
// server derives it here from the device it authenticated. Without that, a
// paired mcp device could send "source: cli" and land on the human approval
// policy instead of ai.policy.approval.
//
// The values match proto's Source* constants: desktop reports gui, cli, agent
// and the local socket report cli, mcp reports mcp, ai reports ai. An unknown
// kind returns the empty string and the caller must refuse the request: an
// unmapped kind is a bug, not a human.
func SourceFor(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case serverauth.KindDesktop:
		return "gui"
	case serverauth.KindCLI, serverauth.KindAgent, LocalKind:
		return "cli"
	case serverauth.KindMCP:
		return "mcp"
	case serverauth.KindAI:
		return "ai"
	default:
		return ""
	}
}

// LocalClientGUI is the hello.client.name a desktop window's local mux client
// declares so its requests are audited (and policy-checked) as source=gui —
// the very source the in-process window has always reported. "hufu-gui" and
// "hufu-gui/<anything>" are accepted for the same window.
const LocalClientGUI = "gui"

// SourceForLocal decides the source of a local IPC mux connection from the
// client name its hello declared. Only a local transport may consult it: the
// socket's permissions (0700/0600) or the pipe SDDL are the authentication,
// so the machine's own user is on the other end either way.
//
// The choice can only be gui or cli — the two human sources, which follow the
// same approval policy — so a local client cannot claim ai, mcp, server or
// tls. A client that declares nothing (an older mux client, a script) is cli,
// which is what the local socket has always been recorded as.
func SourceForLocal(clientName string) string {
	n := strings.ToLower(strings.TrimSpace(clientName))
	switch {
	case n == LocalClientGUI, n == "hufu-gui", strings.HasPrefix(n, "hufu-gui/"):
		return proto.SourceGUI
	default:
		return proto.SourceCLI
	}
}
