package opstools

import (
	"context"
	"fmt"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The host catalogue (伺服器管理页 / 设置) as shared operations: add or edit a
// host, delete one, create / rename / delete a group, move a host between
// groups, add or remove a tunnel line of a host, and save or delete a cluster
// declaration.
//
// These change this machine's vault catalogue, not a remote host: the edit is
// sent to the daemon as proto.OpConfigEdit, which hands it to the agent that
// holds the vault key. The agent applies it to a fresh copy of the catalogue,
// re-seals the vault and swaps the live one in — the very read-modify-write the
// window's editors use. The request carries RequireApproval, so the daemon puts
// a human in front of a catalogue change and writes it to the audit trail.
//
// Gate: plan-first (dry_run defaults to true; nothing is sent without
// confirm=true and dry_run=false) and the AI participation gate
// (DecideWrite with AIParticipation): deny refuses everything, ask allows only
// the dry run, allow sends the edit.
//
// Two things this deliberately never does: it stores no secret (auth is a
// type plus a key path, or an env:/file: reference for a password — a literal
// password is refused), and it never touches the vault file itself or the
// AI/MCP policy sections of the configuration (participation, approval,
// api_key, mcp servers are not catalogue edits; see AI_WRITES.md).

// configEditResult turns the daemon's answer to OpConfigEdit into a Result.
func configEditCall(ctx context.Context, d Deps, name, host string, edit *proto.ConfigEdit, plan []string, extra map[string]any, execute bool) Result {
	out := map[string]any{
		"ok":      true,
		"tool":    name,
		"dry_run": !execute,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	if host != "" {
		out["host"] = host
	}
	if !execute {
		out["plan"] = plan
		out["approval_required"] = true
		out["note"] = writePlanNote
		return Result{Value: out}
	}
	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	resp := d.Call(ctx, proto.Request{
		Op:              proto.OpConfigEdit,
		Host:            host,
		Source:          d.Source,
		Tool:            name,
		SessionID:       d.SessionID,
		RequireApproval: true,
		Config:          edit,
	})
	if resp.Error != nil {
		return errorResult(resp.Error.Code, resp.Error.Message)
	}
	out["plan"] = plan
	out["approval"] = resp.Approval
	out["approval_required"] = true
	if resp.Config != nil {
		out["action"] = resp.Config.Action
		out["summary"] = resp.Config.Summary
	}
	return Result{Value: out}
}

// ── host_save ──────────────────────────────────────────────────────────────

// hostSave answers host_save: create a host (from empty) or edit one (from =
// the existing alias; alias = the alias it is saved under). Only the fields the
// call carries are changed — every other field of an existing host stays as it
// was.
func hostSave(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Alias       string    `json:"alias"`
		From        string    `json:"from"`
		Addr        string    `json:"addr"`
		Port        int       `json:"port"`
		User        string    `json:"user"`
		AuthType    string    `json:"auth_type"`
		Key         string    `json:"key"`
		PasswordRef string    `json:"password_ref"`
		Group       *string   `json:"group"`
		Tags        *[]string `json:"tags"`
		Notes       *string   `json:"notes"`
		Favorite    *bool     `json:"favorite"`
		Workdir     *string   `json:"workdir"`
		Confirm     bool      `json:"confirm"`
		DryRun      *bool     `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		return Usage("alias is required")
	}
	if strings.TrimSpace(a.PasswordRef) != "" && !looksLikeSecretRef(a.PasswordRef) {
		return Usage("password_ref must be an env:NAME or file:PATH reference (a literal password is never stored by a tool)")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{
		Action: proto.ConfigHostSave,
		Alias:  alias,
		From:   strings.TrimSpace(a.From),
		Host: &proto.HostEdit{
			Addr:        strings.TrimSpace(a.Addr),
			Port:        a.Port,
			User:        strings.TrimSpace(a.User),
			AuthType:    strings.TrimSpace(a.AuthType),
			Key:         a.Key,
			PasswordRef: strings.TrimSpace(a.PasswordRef),
			Group:       a.Group,
			Tags:        a.Tags,
			Notes:       a.Notes,
			Favorite:    a.Favorite,
			Workdir:     a.Workdir,
		},
	}
	if edit.From == "" && (a.Addr == "" || a.User == "") {
		return Usage("a new host needs addr and user (and an auth: auth_type=key + key, or auth_type=password + password_ref)")
	}
	from := edit.From
	action := "新增主机"
	if from != "" {
		action = "编辑主机 " + from
		if alias != from {
			action += " 并改名 → " + alias
		}
	}
	plan := []string{action + "：" + alias}
	if from == "" {
		plan = append(plan, "写入 vault 的主机目录（经 daemon 的审批闸门并写入审计）")
	} else {
		plan = append(plan, "只改本次给出的字段，其余字段保持原样")
	}
	if a.Group != nil && strings.TrimSpace(*a.Group) != "" {
		plan = append(plan, "分组："+strings.TrimSpace(*a.Group))
	}
	extra := map[string]any{"alias": alias, "from": nil}
	if from != "" {
		extra["from"] = from
	}
	return configEditCall(ctx, d, name, alias, edit, plan, extra, execute)
}

// looksLikeSecretRef reports whether v is an env:NAME or file:PATH reference
// (the only password forms a tool may store). It mirrors config.IsSecretRef
// without importing the config package.
func looksLikeSecretRef(v string) bool {
	v = strings.TrimSpace(v)
	return strings.HasPrefix(v, "env:") && len(v) > len("env:") ||
		strings.HasPrefix(v, "file:") && len(v) > len("file:")
}

// ── host_delete ────────────────────────────────────────────────────────────

// hostDelete answers host_delete: remove one host from the catalogue.
func hostDelete(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Alias   string `json:"alias"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		return Usage("alias is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: alias}
	plan := []string{"删除主机 " + alias, "从 vault 的主机目录里移除（它的认证、提权口令与隧道配置一起消失，不可恢复；正在运行的会话不会断开）"}
	extra := map[string]any{"alias": alias}
	return configEditCall(ctx, d, name, alias, edit, plan, extra, execute)
}

// ── group_save ─────────────────────────────────────────────────────────────

// groupSave answers group_save: create a group (no from) or rename one
// (from = the existing name, name = the new name).
func groupSave(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Name    string `json:"name"`
		From    string `json:"from"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	groupName := strings.TrimSpace(a.Name)
	if groupName == "" {
		return Usage("name is required")
	}
	from := strings.TrimSpace(a.From)
	if from == groupName {
		return Usage("from and name are the same group")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigGroupSave, Name: groupName, From: from}
	var plan []string
	if from == "" {
		plan = []string{"新增分组 " + groupName, "写入 vault 配置的分组顺序（经 daemon 的审批闸门并写入审计）"}
	} else {
		plan = []string{"重命名分组 " + from + " → " + groupName, "分组顺序与组内主机的 group 字段一起改"}
	}
	extra := map[string]any{"name": groupName, "from": nil}
	if from != "" {
		extra["from"] = from
	}
	return configEditCall(ctx, d, name, groupName, edit, plan, extra, execute)
}

// ── group_delete ───────────────────────────────────────────────────────────

// groupDelete answers group_delete: remove a group; its hosts become ungrouped.
func groupDelete(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Name    string `json:"name"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	groupName := strings.TrimSpace(a.Name)
	if groupName == "" {
		return Usage("name is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigGroupDelete, Name: groupName}
	plan := []string{"删除分组 " + groupName, "组内主机不会被删除，只是变成未分组"}
	extra := map[string]any{"name": groupName}
	return configEditCall(ctx, d, name, groupName, edit, plan, extra, execute)
}

// ── host_move_group ────────────────────────────────────────────────────────

// hostMoveGroup answers host_move_group: move one host into a group ("" = it
// becomes ungrouped).
func hostMoveGroup(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Alias   string `json:"alias"`
		Group   string `json:"group"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		return Usage("alias is required")
	}
	dst := strings.TrimSpace(a.Group)
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigHostMoveGroup, Alias: alias, Group: dst}
	where := dst
	if where == "" {
		where = "未分组"
	}
	plan := []string{"把主机 " + alias + " 移到 " + where}
	if dst != "" {
		plan = append(plan, "分组 "+dst+" 若不存在会同时加进分组顺序")
	}
	extra := map[string]any{"alias": alias, "group": dst}
	return configEditCall(ctx, d, name, alias, edit, plan, extra, execute)
}

// ── forward_save / forward_delete ──────────────────────────────────────────

// forwardSave answers forward_save: add (or replace) one tunnel line of a host.
// It only edits the host's saved forwards; it never opens a tunnel — a port
// forward is opened by the window and is not reachable over the request
// protocol by design.
func forwardSave(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Alias   string `json:"alias"`
		Kind    string `json:"kind"`
		Listen  string `json:"listen"`
		Target  string `json:"target"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		return Usage("alias is required")
	}
	kind := strings.ToLower(strings.TrimSpace(a.Kind))
	if kind == "" {
		kind = "local"
	}
	if kind != "local" && kind != "remote" && kind != "dynamic" {
		return Usage(fmt.Sprintf("unknown forward kind %q (want local, remote or dynamic)", a.Kind))
	}
	listen := strings.TrimSpace(a.Listen)
	if listen == "" {
		return Usage("listen is required")
	}
	target := strings.TrimSpace(a.Target)
	if kind != "dynamic" && target == "" {
		return Usage("target is required for a " + kind + " forward")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{
		Action:  proto.ConfigForwardSave,
		Alias:   alias,
		Forward: &proto.ForwardEdit{Kind: kind, Listen: listen, Target: target},
	}
	plan := []string{"保存主机 " + alias + " 的隧道行：" + kind + " " + listen + " → " + target,
		"只写 vault 里的 forwards 配置，不会现在就打开隧道（隧道只能由窗口打开）"}
	extra := map[string]any{"alias": alias, "kind": kind, "listen": listen, "target": target}
	return configEditCall(ctx, d, name, alias, edit, plan, extra, execute)
}

// forwardDelete answers forward_delete: remove one tunnel line of a host.
func forwardDelete(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Alias   string `json:"alias"`
		Kind    string `json:"kind"`
		Listen  string `json:"listen"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		return Usage("alias is required")
	}
	listen := strings.TrimSpace(a.Listen)
	if listen == "" {
		return Usage("listen is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{
		Action:  proto.ConfigForwardDelete,
		Alias:   alias,
		Forward: &proto.ForwardEdit{Kind: strings.ToLower(strings.TrimSpace(a.Kind)), Listen: listen},
	}
	plan := []string{"删除主机 " + alias + " 的隧道行 " + listen, "只改 vault 里的 forwards 配置"}
	extra := map[string]any{"alias": alias, "listen": listen}
	return configEditCall(ctx, d, name, alias, edit, plan, extra, execute)
}

// ── cluster_save / cluster_delete ──────────────────────────────────────────

// clusterSave answers cluster_save: store (or replace) one cluster declaration.
func clusterSave(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Name    string            `json:"name"`
		Members []string          `json:"members"`
		Tags    []string          `json:"tags"`
		Group   string            `json:"group"`
		Keyword string            `json:"keyword"`
		Roles   map[string]string `json:"roles"`
		Notes   string            `json:"notes"`
		Confirm bool              `json:"confirm"`
		DryRun  *bool             `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	cname := strings.TrimSpace(a.Name)
	if cname == "" {
		return Usage("name is required")
	}
	if len(a.Members) == 0 && len(a.Tags) == 0 &&
		strings.TrimSpace(a.Group) == "" && strings.TrimSpace(a.Keyword) == "" {
		return Usage("a cluster needs members or at least one selector (tags, group or keyword)")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{
		Action: proto.ConfigClusterSave,
		Name:   cname,
		Cluster: &proto.ClusterEdit{
			Members: a.Members,
			Tags:    a.Tags,
			Group:   strings.TrimSpace(a.Group),
			Keyword: strings.TrimSpace(a.Keyword),
			Roles:   a.Roles,
			Notes:   strings.TrimSpace(a.Notes),
		},
	}
	plan := []string{"保存集群 " + cname, fmt.Sprintf("成员 %d 个（显式）；选择器 tags=%v group=%q keyword=%q", len(a.Members), a.Tags, strings.TrimSpace(a.Group), strings.TrimSpace(a.Keyword))}
	extra := map[string]any{"name": cname, "members": a.Members}
	return configEditCall(ctx, d, name, cname, edit, plan, extra, execute)
}

// clusterDelete answers cluster_delete: remove one cluster declaration.
func clusterDelete(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Name    string `json:"name"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	cname := strings.TrimSpace(a.Name)
	if cname == "" {
		return Usage("name is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigClusterDelete, Name: cname}
	plan := []string{"删除集群 " + cname, "只删除集群声明，主机本身不受影响"}
	extra := map[string]any{"name": cname}
	return configEditCall(ctx, d, name, cname, edit, plan, extra, execute)
}

// hostOp runs the catalogue operations.
func hostOp(ctx context.Context, d Deps, name string, data []byte) Result {
	switch name {
	case "host_save":
		return hostSave(ctx, d, name, data)
	case "host_delete":
		return hostDelete(ctx, d, name, data)
	case "group_save":
		return groupSave(ctx, d, name, data)
	case "group_delete":
		return groupDelete(ctx, d, name, data)
	case "host_move_group":
		return hostMoveGroup(ctx, d, name, data)
	case "forward_save":
		return forwardSave(ctx, d, name, data)
	case "forward_delete":
		return forwardDelete(ctx, d, name, data)
	case "cluster_save":
		return clusterSave(ctx, d, name, data)
	case "cluster_delete":
		return clusterDelete(ctx, d, name, data)
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// hostSchema is the input schema of the nine catalogue operations.
func hostSchema(name string) map[string]any {
	switch name {
	case "host_save":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"alias":        map[string]any{"type": "string", "description": "主机别名（新增时必须是未被占用的名字；编辑时可改名）"},
				"from":         map[string]any{"type": "string", "description": "要编辑的现有主机别名；留空 = 新增主机"},
				"addr":         map[string]any{"type": "string", "description": "地址 host:port（新增必填；编辑时给了才改）"},
				"port":         map[string]any{"type": "integer", "description": "端口（给了才改；留空沿用地址里的端口）"},
				"user":         map[string]any{"type": "string", "description": "登录用户（新增必填）"},
				"auth_type":    map[string]any{"type": "string", "enum": []any{"key", "password"}, "description": "认证方式：key（私钥）或 password"},
				"key":          map[string]any{"type": "string", "description": "私钥路径（auth_type=key）"},
				"password_ref": map[string]any{"type": "string", "description": "口令引用，只接受 env:NAME 或 file:PATH（不接受明文口令；明文永远不由工具写入）"},
				"group":        map[string]any{"type": "string", "description": "分组名（给了才改；空字符串 = 移出分组）"},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "标签列表（给了才改；[] = 清空）"},
				"notes":        map[string]any{"type": "string", "description": "备注（给了才改；空字符串 = 清空）"},
				"favorite":     map[string]any{"type": "boolean", "description": "是否收藏（给了才改）"},
				"workdir":      map[string]any{"type": "string", "description": "远端登录后的默认目录（给了才改）"},
				"confirm":      confirmProp(),
				"dry_run":      dryRunProp(),
			},
			"required": []any{"alias"},
		}
	case "host_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"alias":   map[string]any{"type": "string", "description": "要删除的主机别名"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"alias"},
		}
	case "group_save":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "分组名（重命名时是新名字）"},
				"from":    map[string]any{"type": "string", "description": "要重命名的现有分组名；留空 = 新增分组"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"name"},
		}
	case "group_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "要删除的分组名（组内主机变成未分组，不会被删）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"name"},
		}
	case "host_move_group":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"alias":   map[string]any{"type": "string", "description": "要移动的主机别名"},
				"group":   map[string]any{"type": "string", "description": "目标分组名；空字符串 = 移出分组"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"alias"},
		}
	case "forward_save":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"alias":   map[string]any{"type": "string", "description": "主机别名"},
				"kind":    map[string]any{"type": "string", "enum": []any{"local", "remote", "dynamic"}, "description": "隧道类型，默认 local"},
				"listen":  map[string]any{"type": "string", "description": "监听地址，例如 127.0.0.1:8080"},
				"target":  map[string]any{"type": "string", "description": "目标地址（local/remote 必填），例如 10.0.0.5:80"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"alias", "listen"},
		}
	case "forward_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"alias":   map[string]any{"type": "string", "description": "主机别名"},
				"kind":    map[string]any{"type": "string", "enum": []any{"local", "remote", "dynamic"}, "description": "隧道类型（可省略：按 listen 匹配）"},
				"listen":  map[string]any{"type": "string", "description": "要删除的隧道监听地址"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"alias", "listen"},
		}
	case "cluster_save":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "集群名"},
				"members": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "显式成员别名列表"},
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "选择器：带这些标签的主机自动成为成员"},
				"group":   map[string]any{"type": "string", "description": "选择器：这个分组的主机自动成为成员"},
				"keyword": map[string]any{"type": "string", "description": "选择器：名字/地址/备注含这个关键字的主机自动成为成员"},
				"roles":   map[string]any{"type": "object", "description": "别名 → 角色名（自由文本，可选）"},
				"notes":   map[string]any{"type": "string", "description": "备注（可选）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"name"},
		}
	case "cluster_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "要删除的集群名"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"name"},
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
