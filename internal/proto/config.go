package proto

import "encoding/json"

// OpConfigEdit asks the agent to change its own catalogue: the hosts, groups,
// clusters and forwards of the vault configuration. It is the only way a
// model-facing front end (the MCP server, the in-app AI engine) can change the
// catalogue: the daemon has no vault key of its own, so it hands the edit to
// the running agent, which applies it to a fresh copy of the catalogue, re-seals
// the vault and swaps the live one in — the very read-modify-write the window's
// editors use (agent.UpdateConfig), serialised so two edits cannot lose one.
//
// The request goes through the daemon's approval gate (RequireApproval) and is
// written to the audit trail like every other op. A host edit never carries a
// secret: only an env:/file: reference for a password is accepted.
const OpConfigEdit = "config_edit"

// Configuration edit actions.
const (
	ConfigHostSave      = "host_save"
	ConfigHostDelete    = "host_delete"
	ConfigGroupSave     = "group_save"
	ConfigGroupDelete   = "group_delete"
	ConfigHostMoveGroup = "host_move_group"
	ConfigForwardSave   = "forward_save"
	ConfigForwardDelete = "forward_delete"
	ConfigClusterSave   = "cluster_save"
	ConfigClusterDelete = "cluster_delete"

	// The settings blocks of the vault, saved whole by one action each. They
	// exist so a desktop window that is a mux client of the daemon (or a
	// browser over WebSocket) can change what the in-process window used to
	// change through agent.UpdateConfig: the AI block, the MCP block, the
	// defaults, the notification policy, the monitoring defaults and the
	// global command policy. All of them are admin operations, pass the same
	// approval gate as the catalogue edits and honour if_rev.
	ConfigAISave       = "ai_save"
	ConfigMCPSave      = "mcp_save"
	ConfigDefaultsSave = "defaults_save"
	ConfigNotifySave   = "notify_save"
	ConfigMonitorSave  = "monitor_save"
	ConfigPolicySave   = "policy_save"
	ConfigPolicyDelete = "policy_delete"

	// ConfigHostSetSecret stores one of a host's literal secrets (the login
	// password, the key passphrase, the elevate password) without revealing
	// it again. The value never appears in a log, an audit row, the approval
	// summary or an error message: the edit's Data carries it, the summary
	// says which field was set on which host.
	ConfigHostSetSecret = "host_set_secret"
	// ConfigHostImportSSHConfig imports the hosts of the server machine's
	// ~/.ssh/config into the catalogue (existing aliases are left alone).
	ConfigHostImportSSHConfig = "host_import_sshconfig"

	ConfigActionsAll = "host_save|host_delete|group_save|group_delete|host_move_group|forward_save|forward_delete|cluster_save|cluster_delete|" +
		"ai_save|mcp_save|defaults_save|notify_save|monitor_save|policy_save|policy_delete|" +
		"host_set_secret|host_import_sshconfig"
)

// ConfigEdit is one catalogue edit. An edit changes only what it names: a host
// edit fills in the fields it carries and leaves every other field of the host
// exactly as it was (旧字段不动).
type ConfigEdit struct {
	// Action is one of the Config* constants.
	Action string `json:"action"`
	// Alias is the host alias: the target of host_delete / host_move_group /
	// forward_* and, for host_save, the alias the host is saved under.
	Alias string `json:"alias,omitempty"`
	// From is what is being edited or renamed: the existing alias of a
	// host_save (empty = create a new host) or the existing group name of a
	// group_save (empty = create the group named by Name).
	From string `json:"from,omitempty"`
	// Name is the group or cluster name (for a group_save with From set it is
	// the new name).
	Name string `json:"name,omitempty"`
	// Group is the destination group of a host_move_group ("" = ungrouped).
	Group   string       `json:"group,omitempty"`
	Host    *HostEdit    `json:"host,omitempty"`
	Cluster *ClusterEdit `json:"cluster,omitempty"`
	Forward *ForwardEdit `json:"forward,omitempty"`
	// Data is the payload of the settings-block actions (ai_save, mcp_save,
	// defaults_save, notify_save, monitor_save, policy_save): the JSON object
	// exactly as it appears in the vault under that key (config.AIConfig,
	// config.MCPConfig, config.Defaults, config.NotifyConfig,
	// config.MonitorSettings, config.Policy).
	//
	// Semantics differ per action, matching how its callers write it:
	//
	//   - ai_save, policy_save, defaults_save, notify_save, monitor_save are
	//     PATCHES merged onto the live block: two objects merge key by key
	//     (recursively), while an array or a scalar replaces the old value
	//     whole — so a sent list (policy rules, servers inside defaults, …)
	//     never inherits a field from the element it displaced. A key the
	//     payload omits keeps its current value; a key sent as null or "" clears
	//     it. That is what lets a caller that read config_get (where a literal
	//     secret comes back as "" with <key>_set=true) save the other fields
	//     without having to resend a secret.
	//   - mcp_save is the WHOLE mcp.* block and replaces the live one: "{}"
	//     clears it, servers[] and permissions are not merged key by key. The
	//     one carry-over is a redacted secret: for a server of the same name, a
	//     headers or env value sent as "" keeps the live value (config_get
	//     returns a literal as "" with headers_set/env_set, so echoing the
	//     snapshot back does not wipe it); a key the payload omits is deleted,
	//     a non-empty value replaces the old one. Clearing a header/env secret
	//     is removing the row.
	Data json.RawMessage `json:"data,omitempty"`
	// IfRev is the catalogue revision the caller read before building this
	// edit (the rev field of the hosts / config_edit reply). When set and the
	// catalogue has moved on, the edit is refused with config_stale and
	// nothing is written. Nil means last-write-wins (an older client that
	// never saw a rev keeps working unchanged).
	IfRev *int64 `json:"if_rev,omitempty"`
}

// HostEdit is the part of one host a host_save changes. Scalar fields are
// applied only when set; the pointer fields distinguish "not given" (nil, left
// alone) from "cleared" (an empty value).
type HostEdit struct {
	Addr        string    `json:"addr,omitempty"`
	Port        int       `json:"port,omitempty"`
	User        string    `json:"user,omitempty"`
	AuthType    string    `json:"auth_type,omitempty"`    // key | password
	Key         string    `json:"key,omitempty"`          // path of the private key (auth_type=key)
	PasswordRef string    `json:"password_ref,omitempty"` // env:NAME | file:PATH only, never a literal password
	Group       *string   `json:"group,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	Notes       *string   `json:"notes,omitempty"`
	Favorite    *bool     `json:"favorite,omitempty"`
	Workdir     *string   `json:"workdir,omitempty"`
	// PassphraseRef is an env:NAME / file:PATH reference for the key
	// passphrase (a literal typed by the human goes through the
	// host_set_secret action, so no plaintext secret rides a host_save).
	PassphraseRef string `json:"passphrase_ref,omitempty"`
	// Elevate replaces the host's privilege block whole (mode, user, the
	// password reference, nopasswd, wrap_shell, pty, always); mode "none" (or
	// "") removes the block. The elevate password is only accepted as a
	// reference here — a literal goes through host_set_secret's
	// elevate_password.
	Elevate *ElevateEdit `json:"elevate,omitempty"`
	// HostKey pins (or changes) the host key: a SHA256 fingerprint, "tofu",
	// "known_hosts" or "insecure". Set by the trust dialog (first use or a
	// key that changed) and by the editor.
	HostKey string `json:"host_key,omitempty"`
	// AI is the per-host「允许 AI 操作」switch: "allow" or "deny" ("" = the
	// default, allow); AIConfirm asks a human once per window before the AI
	// may connect, and AIConfirmWindow ("15m", "0s" = inherit) overrides the
	// global confirmation window.
	AI              *string `json:"ai,omitempty"`
	AIConfirm       *bool   `json:"ai_confirm,omitempty"`
	AIConfirmWindow *string `json:"ai_confirm_window,omitempty"`
}

// ClusterEdit is the whole declaration of one cluster as cluster_save stores
// it (the edit replaces the named cluster's declaration).
type ClusterEdit struct {
	Members []string          `json:"members,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	Group   string            `json:"group,omitempty"`
	Keyword string            `json:"keyword,omitempty"`
	Roles   map[string]string `json:"roles,omitempty"`
	Notes   string            `json:"notes,omitempty"`
}

// ForwardEdit is one tunnel line of a host (a forward_save adds or replaces
// the entry with the same kind+listen; a forward_delete removes it).
type ForwardEdit struct {
	Kind   string `json:"kind"` // local | remote | dynamic
	Listen string `json:"listen"`
	Target string `json:"target,omitempty"`
}

// ElevateEdit is the whole privilege block of one host as host_save stores it
// (elevate.mode, .user, .password, .nopasswd, .wrap_shell, .pty, .always).
// PasswordRef is an env:NAME / file:PATH reference; a literal elevate password
// is written by the host_set_secret action instead.
type ElevateEdit struct {
	Mode        string `json:"mode"` // none | sudo | su
	User        string `json:"user,omitempty"`
	PasswordRef string `json:"password_ref,omitempty"`
	Nopasswd    bool   `json:"nopasswd,omitempty"`
	WrapShell   bool   `json:"wrap_shell,omitempty"`
	PTY         string `json:"pty,omitempty"` // auto | always | never
	Always      bool   `json:"always,omitempty"`
}

// ConfigEditResult is what the daemon answers for OpConfigEdit: the action
// applied and a one-line summary of what changed.
type ConfigEditResult struct {
	Action  string `json:"action"`
	Summary string `json:"summary"`
}
