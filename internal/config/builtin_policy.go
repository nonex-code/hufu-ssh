package config

import "github.com/nonex-code/hufu-ssh/internal/shellast"

// Built-in policy modes, matching the two lists shellast.Policy carries.
const (
	PolicyModeBlock  = "block"
	PolicyModeReview = "review"
)

// BuiltinPolicy is one built-in command policy: a named, user-toggleable set of
// rules that fires in a single mode (block or review). ID is stable and is
// what defaults.policy.enabled stores; Group and Title are for display and are
// written in the operator's language (Chinese) like the rest of the GUI.
type BuiltinPolicy struct {
	ID      string
	Group   string
	Title   string
	Mode    string // PolicyModeBlock or PolicyModeReview
	Rules   []PolicyRule
	Default bool // on when defaults.policy.enabled is null / unset
}

// builtinPolicies is the catalogue, ordered by group for display.
//
// Defaults are deliberately conservative: only the destructive disk/root
// commands are blocked without opt-in. Everything that merely interrupts
// service (reboot, firewall flush, stopping sshd, pruning containers, dropping
// a table, chmod 777) is a review policy the user turns on.
var builtinPolicies = []BuiltinPolicy{
	{
		ID:      "rm-rf-root",
		Group:   "删除破坏",
		Title:   "递归删除根目录（rm -rf /）",
		Mode:    PolicyModeBlock,
		Default: true,
		Rules:   []PolicyRule{{Cmd: "rm", Arg: "-rf", Path: "=/"}},
	},
	{
		ID:      "mkfs",
		Group:   "磁盘与文件系统",
		Title:   "格式化文件系统（mkfs）",
		Mode:    PolicyModeBlock,
		Default: true,
		Rules:   []PolicyRule{{Cmd: "mkfs*"}},
	},
	{
		ID:      "dd-write-device",
		Group:   "磁盘与文件系统",
		Title:   "直接写入磁盘设备（dd of=/dev/…）",
		Mode:    PolicyModeBlock,
		Default: true,
		Rules:   []PolicyRule{{Cmd: "dd", Arg: "of=/dev/"}},
	},
	{
		ID:      "wipefs",
		Group:   "磁盘与文件系统",
		Title:   "擦除文件系统签名（wipefs）",
		Mode:    PolicyModeBlock,
		Default: true,
		Rules:   []PolicyRule{{Cmd: "wipefs"}},
	},
	{
		ID:    "power-control",
		Group: "关机重启",
		Title: "关机或重启系统（reboot / shutdown / poweroff / halt）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{
			{Cmd: "reboot"},
			{Cmd: "shutdown"},
			{Cmd: "poweroff"},
			{Cmd: "halt"},
		},
	},
	{
		ID:    "chmod-777",
		Group: "权限与所有权",
		Title: "放开文件权限（chmod -R 777）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{{Cmd: "chmod", Arg: "777"}},
	},
	{
		ID:    "firewall-flush",
		Group: "远程访问自锁",
		Title: "清空防火墙规则或关闭 ufw（iptables -F / ufw disable）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{
			{Cmd: "iptables", Arg: "-F"},
			{Cmd: "ufw", Arg: "disable"},
		},
	},
	{
		ID:    "sshd-stop",
		Group: "远程访问自锁",
		Title: "停止 sshd（可能断开远程连接）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{
			{Cmd: "systemctl", Arg: "sshd"},
			{Cmd: "service", Arg: "sshd"},
			{Cmd: "pkill", Arg: "sshd"},
			{Cmd: "killall", Arg: "sshd"},
		},
	},
	{
		ID:    "docker-prune",
		Group: "容器与数据库",
		Title: "清理 Docker 资源（docker prune）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{{Cmd: "docker", Arg: "prune"}},
	},
	{
		ID:    "kubectl-delete",
		Group: "容器与数据库",
		Title: "删除 Kubernetes 资源（kubectl delete）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{{Cmd: "kubectl", Arg: "delete"}},
	},
	{
		ID:    "sql-drop-table",
		Group: "容器与数据库",
		Title: "删除数据表（DROP TABLE）",
		Mode:  PolicyModeReview,
		Rules: []PolicyRule{
			{Arg: "DROP TABLE"},
			{Arg: "drop table"},
		},
	},
}

// BuiltinPolicies returns a copy of the built-in policy catalogue.
func BuiltinPolicies() []BuiltinPolicy {
	out := make([]BuiltinPolicy, len(builtinPolicies))
	for i, bp := range builtinPolicies {
		bp.Rules = append([]PolicyRule(nil), bp.Rules...)
		out[i] = bp
	}
	return out
}

// BuiltinPolicyByID looks up one built-in policy by its stable id.
func BuiltinPolicyByID(id string) (BuiltinPolicy, bool) {
	for _, bp := range builtinPolicies {
		if bp.ID == id {
			bp.Rules = append([]PolicyRule(nil), bp.Rules...)
			return bp, true
		}
	}
	return BuiltinPolicy{}, false
}

// defaultPolicyIDs is the set turned on when defaults.policy.enabled is unset
// (nil): the built-in policies flagged Default.
func defaultPolicyIDs() []string {
	var ids []string
	for _, bp := range builtinPolicies {
		if bp.Default {
			ids = append(ids, bp.ID)
		}
	}
	return ids
}

// EnabledPolicyIDs returns the built-in policy ids that are on: the default
// set when p is nil or p.Enabled is nil, and a copy of p.Enabled otherwise
// (an explicit empty slice therefore returns an empty, non-nil slice).
func (p *Policy) EnabledPolicyIDs() []string {
	if p == nil || p.Enabled == nil {
		return defaultPolicyIDs()
	}
	out := make([]string, len(p.Enabled))
	copy(out, p.Enabled)
	return out
}

// EffectiveShellPolicy is the policy the daemon enforces: the enabled built-in
// policies (each entering Block or Review according to its Mode), followed by
// the user's own Block and Review rules, deduplicated within each list. It
// returns nil when nothing is configured and no built-in is on.
func (c *Config) EffectiveShellPolicy() *shellast.Policy {
	var user *Policy
	if c != nil {
		user = c.Defaults.Policy
	}
	enabled := make(map[string]bool)
	for _, id := range user.EnabledPolicyIDs() {
		enabled[id] = true
	}

	out := &shellast.Policy{}
	blockSeen := map[string]bool{}
	reviewSeen := map[string]bool{}
	addRule := func(dst *[]shellast.Rule, seen map[string]bool, r PolicyRule) {
		key := r.Cmd + "\x00" + r.Arg + "\x00" + r.Path
		if seen[key] {
			return
		}
		seen[key] = true
		*dst = append(*dst, shellast.Rule{Cmd: r.Cmd, Arg: r.Arg, Path: r.Path})
	}

	for _, bp := range builtinPolicies {
		if !enabled[bp.ID] {
			continue
		}
		dst, seen := &out.Block, blockSeen
		if bp.Mode == PolicyModeReview {
			dst, seen = &out.Review, reviewSeen
		}
		for _, r := range bp.Rules {
			addRule(dst, seen, r)
		}
	}
	if user != nil {
		for _, r := range user.Block {
			addRule(&out.Block, blockSeen, r)
		}
		for _, r := range user.Review {
			addRule(&out.Review, reviewSeen, r)
		}
	}

	if len(out.Block) == 0 && len(out.Review) == 0 {
		return nil
	}
	return out
}
