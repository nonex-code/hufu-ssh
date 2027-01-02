package proto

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
	ConfigActionsAll    = "host_save|host_delete|group_save|group_delete|host_move_group|forward_save|forward_delete|cluster_save|cluster_delete"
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

// ConfigEditResult is what the daemon answers for OpConfigEdit: the action
// applied and a one-line summary of what changed.
type ConfigEditResult struct {
	Action  string `json:"action"`
	Summary string `json:"summary"`
}
