package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/sshconfig"
)

// OpConfigEdit changes the vault catalogue (hosts, groups, clusters, forwards)
// on behalf of a model-facing front end (the MCP server, the in-app AI engine).
//
// The daemon never holds the vault key, so it cannot re-seal the vault itself:
// the agent that owns the key hands this server a writer (Options.OnConfigWrite
// = agent.UpdateConfig), which applies the edit to a fresh copy of the
// catalogue, re-seals the vault and swaps the live catalogue in — serialised,
// so two edits cannot lose one. A daemon built without a writer (the credential-
// free MCP-side server, a unit test) refuses the edit with a clear message.
//
// A catalogue edit changes the user's saved servers, so it passes the same
// approval gate as every other changing op (RequireApproval puts a human in
// front of it) and the call is written to the audit trail by record().

// handleConfigEdit answers OpConfigEdit.
func (s *Server) handleConfigEdit(ctx context.Context, req proto.Request) proto.Response {
	edit := req.Config
	if edit == nil {
		return fail(proto.ErrUsage, "config_edit needs a config payload", req.Host)
	}
	if strings.TrimSpace(edit.Action) == "" {
		return fail(proto.ErrUsage, "config_edit needs an action (one of "+proto.ConfigActionsAll+")", req.Host)
	}
	if s.onConfigWrite == nil {
		return fail(proto.ErrUnsupported,
			"no catalogue writer in this daemon: hosts, groups, clusters and forwards can only be changed by the window process that holds the vault master key (agent.UpdateConfig) — open hufu-ssh and edit the catalogue there", req.Host)
	}
	// A stale edit is refused before anyone is asked to approve it: the rev
	// the caller read is compared with the live catalogue here, and again
	// inside the writer (serialised with every other save).
	if edit.IfRev != nil {
		if cur := s.config().ConfigRev; *edit.IfRev != cur {
			return staleConfigResp(cur, *edit.IfRev, req.Host)
		}
	}
	// A human approves a catalogue edit (the gate never lowers a policy: it
	// only adds the RequireApproval reason on top of the configured ones).
	target := configEditTarget(edit)
	approval, denied := s.gate(ctx, &config.Host{Alias: target}, proto.Approval{
		Op:      proto.OpConfigEdit,
		Command: configEditSummary(edit),
		Source:  sourceFor(ctx, req),
	}, gateForce(req, false), sourceFor(ctx, req))
	if denied != nil {
		return *denied
	}
	var summary string
	var staleAt int64
	// note is what the config_changed event carries besides the rev; the
	// writer publishes it once the save landed (ownConfigWrite for the serve
	// form, writeConfig for a writer from outside).
	note := map[string]any{"action": edit.Action}
	err := s.writeConfig(func(cfg *config.Config) error {
		// The check runs again against the copy being written: another save
		// may have landed between the check above and this serialised write.
		if edit.IfRev != nil && *edit.IfRev != cfg.ConfigRev {
			staleAt = cfg.ConfigRev
			return errConfigStale
		}
		var e error
		summary, e = applyConfigEdit(cfg, edit)
		if e != nil {
			return e
		}
		// The revision itself moves in the writer, once per write that
		// changed the catalogue: configedit does not touch it.
		note["summary"] = summary
		return nil
	}, note)
	if errors.Is(err, errConfigStale) {
		return staleConfigResp(staleAt, *edit.IfRev, req.Host)
	}
	if err != nil {
		code := proto.ErrConfig
		if errors.Is(err, errConfigUsage) {
			code = proto.ErrUsage
		}
		return fail(code, err.Error(), req.Host)
	}
	rev := s.config().ConfigRev
	return proto.Response{
		OK:       true,
		Host:     req.Host,
		Approval: approval,
		Rev:      &rev,
		Config:   &proto.ConfigEditResult{Action: edit.Action, Summary: summary},
	}
}

// errConfigStale is the writer's refusal when the rev moved before the write.
var errConfigStale = errors.New("config edit is stale")

// staleConfigResp is the config_stale reply: the error names both revisions
// and the response carries the current one so the caller can reload and retry.
func staleConfigResp(current, sent int64, host string) proto.Response {
	resp := fail(proto.ErrConfigStale,
		fmt.Sprintf("the catalogue is at rev %d, this edit was built from rev %d: reload and retry", current, sent), host)
	resp.Rev = &current
	return resp
}

// errConfigUsage marks a malformed edit (the caller's mistake) as opposed to a
// catalogue that refused the change (an invalid host, a name clash).
var errConfigUsage = errors.New("config edit usage")

func usageErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errConfigUsage, fmt.Sprintf(format, args...))
}

// configEditTarget names what an edit touches, for the approval dialog: the
// host alias when there is one, else the group / cluster name.
func configEditTarget(e *proto.ConfigEdit) string {
	switch e.Action {
	case proto.ConfigHostSave:
		if a := strings.TrimSpace(e.Alias); a != "" {
			return a
		}
		return strings.TrimSpace(e.From)
	case proto.ConfigHostDelete, proto.ConfigHostMoveGroup,
		proto.ConfigForwardSave, proto.ConfigForwardDelete:
		return strings.TrimSpace(e.Alias)
	case proto.ConfigGroupSave:
		if n := strings.TrimSpace(e.Name); n != "" {
			return n
		}
		return strings.TrimSpace(e.From)
	case proto.ConfigGroupDelete:
		return strings.TrimSpace(e.Name)
	case proto.ConfigClusterSave, proto.ConfigClusterDelete:
		return strings.TrimSpace(e.Name)
	case proto.ConfigPolicySave, proto.ConfigPolicyDelete:
		return "policy"
	case proto.ConfigAISave, proto.ConfigMCPSave, proto.ConfigDefaultsSave,
		proto.ConfigNotifySave, proto.ConfigMonitorSave:
		return "settings"
	case proto.ConfigHostSetSecret, proto.ConfigHostImportSSHConfig:
		return strings.TrimSpace(e.Alias)
	}
	return "catalogue"
}

// configEditSummary is the one line the approval dialog shows.
func configEditSummary(e *proto.ConfigEdit) string {
	switch e.Action {
	case proto.ConfigHostSave:
		if strings.TrimSpace(e.From) == "" {
			return "新增主机 " + strings.TrimSpace(e.Alias)
		}
		return "编辑主机 " + strings.TrimSpace(e.From) + " → " + strings.TrimSpace(e.Alias)
	case proto.ConfigHostDelete:
		return "删除主机 " + strings.TrimSpace(e.Alias)
	case proto.ConfigGroupSave:
		if strings.TrimSpace(e.From) != "" {
			return "重命名分组 " + strings.TrimSpace(e.From) + " → " + strings.TrimSpace(e.Name)
		}
		return "新增分组 " + strings.TrimSpace(e.Name)
	case proto.ConfigGroupDelete:
		return "删除分组 " + strings.TrimSpace(e.Name)
	case proto.ConfigHostMoveGroup:
		dst := strings.TrimSpace(e.Group)
		if dst == "" {
			dst = "未分组"
		}
		return "把主机 " + strings.TrimSpace(e.Alias) + " 移到分组 " + dst
	case proto.ConfigForwardSave:
		return "保存主机 " + strings.TrimSpace(e.Alias) + " 的端口转发"
	case proto.ConfigForwardDelete:
		return "删除主机 " + strings.TrimSpace(e.Alias) + " 的端口转发"
	case proto.ConfigClusterSave:
		return "保存集群 " + strings.TrimSpace(e.Name)
	case proto.ConfigClusterDelete:
		return "删除集群 " + strings.TrimSpace(e.Name)
	case proto.ConfigAISave:
		return "保存 AI 设置"
	case proto.ConfigMCPSave:
		return "保存 MCP 设置"
	case proto.ConfigDefaultsSave:
		return "保存默认设置"
	case proto.ConfigNotifySave:
		return "保存通知设置（webhook）"
	case proto.ConfigMonitorSave:
		return "保存监控默认设置"
	case proto.ConfigPolicySave:
		return "保存命令策略"
	case proto.ConfigPolicyDelete:
		return "删除命令策略（恢复内置默认）"
	case proto.ConfigHostSetSecret:
		// No secret value may appear here: the approval dialog shows this line.
		return "设置主机 " + strings.TrimSpace(e.Alias) + " 的连接口令"
	case proto.ConfigHostImportSSHConfig:
		return "从 ~/.ssh/config 导入主机"
	}
	return e.Action
}

// applyConfigEdit applies one edit to a copy of the catalogue. The caller
// (the agent) re-seals the vault and parses the document again, so a host that
// is not valid fails there with the parser's own words.
func applyConfigEdit(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	if cfg.Hosts == nil {
		cfg.Hosts = map[string]*config.Host{}
	}
	switch e.Action {
	case proto.ConfigHostSave:
		return applyHostSave(cfg, e)
	case proto.ConfigHostDelete:
		return applyHostDelete(cfg, e)
	case proto.ConfigGroupSave:
		return applyGroupSave(cfg, e)
	case proto.ConfigGroupDelete:
		return applyGroupDelete(cfg, e)
	case proto.ConfigHostMoveGroup:
		return applyHostMoveGroup(cfg, e)
	case proto.ConfigForwardSave:
		return applyForwardSave(cfg, e)
	case proto.ConfigForwardDelete:
		return applyForwardDelete(cfg, e)
	case proto.ConfigClusterSave:
		return applyClusterSave(cfg, e)
	case proto.ConfigClusterDelete:
		return applyClusterDelete(cfg, e)
	case proto.ConfigAISave:
		return applyAISave(cfg, e)
	case proto.ConfigMCPSave:
		return applyMCPSave(cfg, e)
	case proto.ConfigDefaultsSave:
		return applyDefaultsSave(cfg, e)
	case proto.ConfigNotifySave:
		return applyNotifySave(cfg, e)
	case proto.ConfigMonitorSave:
		return applyMonitorSave(cfg, e)
	case proto.ConfigPolicySave:
		return applyPolicySave(cfg, e)
	case proto.ConfigPolicyDelete:
		return applyPolicyDelete(cfg, e)
	case proto.ConfigHostSetSecret:
		return applyHostSetSecret(cfg, e)
	case proto.ConfigHostImportSSHConfig:
		return applyHostImportSSHConfig(cfg, e)
	}
	return "", usageErr("unknown config edit action %q (one of %s)", e.Action, proto.ConfigActionsAll)
}

// applyHostSave creates or edits one host. Only the fields the edit carries are
// applied: everything else on an existing host stays exactly as it was.
func applyHostSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	from := strings.TrimSpace(e.From)
	var h *config.Host
	if from == "" {
		if cfg.Hosts[alias] != nil {
			return "", usageErr("host %q already exists", alias)
		}
		h = &config.Host{}
	} else {
		h = cfg.Hosts[from]
		if h == nil {
			return "", usageErr("unknown host %q", from)
		}
		if alias != from && cfg.Hosts[alias] != nil {
			return "", usageErr("host %q already exists", alias)
		}
	}
	if h.Auth.Type == "" {
		h.Auth.Type = "key"
	}
	if ed := e.Host; ed != nil {
		if strings.TrimSpace(ed.Addr) != "" {
			h.Addr = strings.TrimSpace(ed.Addr)
		}
		if ed.Port != 0 {
			h.Port = ed.Port
		}
		if strings.TrimSpace(ed.User) != "" {
			h.User = strings.TrimSpace(ed.User)
		}
		if t := strings.TrimSpace(ed.AuthType); t != "" {
			h.Auth.Type = t
		}
		if ed.Key != "" {
			h.Auth.Key = ed.Key
		}
		if ref := strings.TrimSpace(ed.PasswordRef); ref != "" {
			if !config.IsSecretRef(ref) {
				return "", usageErr("password_ref must be an env:NAME or file:PATH reference, never a literal password")
			}
			h.Auth.Password = ref
		}
		if ref := strings.TrimSpace(ed.PassphraseRef); ref != "" {
			if !config.IsSecretRef(ref) {
				return "", usageErr("passphrase_ref must be an env:NAME or file:PATH reference, never a literal passphrase")
			}
			h.Auth.SetPassphrase(ref)
		}
		if ed.Elevate != nil {
			ev := ed.Elevate
			mode := strings.ToLower(strings.TrimSpace(ev.Mode))
			if mode == "" || mode == "none" {
				h.Elevate = nil
			} else {
				var e config.Elevate
				if h.Elevate != nil {
					e = *h.Elevate
				}
				e.Mode = mode
				e.User = strings.TrimSpace(ev.User)
				if ref := strings.TrimSpace(ev.PasswordRef); ref != "" {
					if !config.IsSecretRef(ref) {
						return "", usageErr("elevate.password_ref must be an env:NAME or file:PATH reference, never a literal password")
					}
					e.SetPassword(ref)
				}
				e.Nopasswd = ev.Nopasswd
				e.WrapShell = ev.WrapShell
				e.Always = ev.Always
				if pty := strings.ToLower(strings.TrimSpace(ev.PTY)); pty != "" {
					e.PTY = pty
				}
				h.Elevate = &e
			}
		}
		if ed.Group != nil {
			h.Group = strings.TrimSpace(*ed.Group)
		}
		if ed.Tags != nil {
			h.Tags = append([]string(nil), (*ed.Tags)...)
		}
		if ed.Notes != nil {
			h.Notes = *ed.Notes
		}
		if ed.Favorite != nil {
			h.Favorite = *ed.Favorite
		}
		if ed.Workdir != nil {
			h.Workdir = strings.TrimSpace(*ed.Workdir)
		}
		if key := strings.TrimSpace(ed.HostKey); key != "" {
			h.HostKey = key
		}
		if ed.AI != nil {
			h.AI = strings.TrimSpace(*ed.AI)
		}
		if ed.AIConfirm != nil {
			h.AIConfirm = *ed.AIConfirm
		}
		if ed.AIConfirmWindow != nil {
			w := strings.TrimSpace(*ed.AIConfirmWindow)
			if w == "" {
				h.AIConfirmWindow = 0
			} else {
				d, derr := time.ParseDuration(w)
				if derr != nil {
					return "", usageErr("ai_confirm_window %q: %v", w, derr)
				}
				h.AIConfirmWindow = config.Duration(d)
			}
		}
	}
	if from != "" && alias != from {
		delete(cfg.Hosts, from)
	}
	cfg.Hosts[alias] = h
	if h.Group != "" {
		cfg.AddGroup(h.Group)
	}
	if from == "" {
		return "saved host " + alias + " (created)", nil
	}
	if alias != from {
		return "saved host " + alias + " (renamed from " + from + ")", nil
	}
	return "saved host " + alias, nil
}

// applyHostDelete removes one host. Its group and other hosts are untouched.
func applyHostDelete(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	if cfg.Hosts[alias] == nil {
		return "", usageErr("unknown host %q", alias)
	}
	delete(cfg.Hosts, alias)
	return "deleted host " + alias, nil
}

// applyGroupSave creates a group (From empty) or renames one (From → Name).
func applyGroupSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return "", usageErr("name is required")
	}
	from := strings.TrimSpace(e.From)
	if from == "" {
		if cfg.GroupExists(name) {
			return "", usageErr("group %q already exists", name)
		}
		cfg.AddGroup(name)
		return "created group " + name, nil
	}
	if err := cfg.RenameGroup(from, name); err != nil {
		return "", usageErr("%s", err.Error())
	}
	return "renamed group " + from + " → " + name, nil
}

// applyGroupDelete removes a group and leaves its hosts ungrouped.
func applyGroupDelete(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return "", usageErr("name is required")
	}
	if !cfg.GroupExists(name) {
		return "", usageErr("unknown group %q", name)
	}
	cfg.DeleteGroup(name)
	return "deleted group " + name + " (its hosts are ungrouped)", nil
}

// applyHostMoveGroup moves one host into a group ("" = ungrouped).
func applyHostMoveGroup(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	h := cfg.Hosts[alias]
	if h == nil {
		return "", usageErr("unknown host %q", alias)
	}
	dst := strings.TrimSpace(e.Group)
	h.Group = dst
	if dst != "" {
		cfg.AddGroup(dst)
		return "moved host " + alias + " to group " + dst, nil
	}
	return "moved host " + alias + " to ungrouped", nil
}

// applyForwardSave adds (or replaces) one tunnel line of a host.
func applyForwardSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	h := cfg.Hosts[alias]
	if h == nil {
		return "", usageErr("unknown host %q", alias)
	}
	if e.Forward == nil {
		return "", usageErr("forward is required")
	}
	fw := config.Forward{
		Kind:   strings.ToLower(strings.TrimSpace(e.Forward.Kind)),
		Listen: strings.TrimSpace(e.Forward.Listen),
		Target: strings.TrimSpace(e.Forward.Target),
	}
	if fw.Kind == "" {
		fw.Kind = "local"
	}
	if fw.Listen == "" {
		return "", usageErr("forward.listen is required")
	}
	replaced := false
	for i := range h.Forwards {
		if h.Forwards[i].Kind == fw.Kind && h.Forwards[i].Listen == fw.Listen {
			h.Forwards[i] = fw
			replaced = true
			break
		}
	}
	if !replaced {
		h.Forwards = append(h.Forwards, fw)
	}
	if replaced {
		return "updated forward " + fw.Kind + " " + fw.Listen + " on " + alias, nil
	}
	return "added forward " + fw.Kind + " " + fw.Listen + " on " + alias, nil
}

// applyForwardDelete removes one tunnel line of a host.
func applyForwardDelete(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	h := cfg.Hosts[alias]
	if h == nil {
		return "", usageErr("unknown host %q", alias)
	}
	if e.Forward == nil {
		return "", usageErr("forward is required")
	}
	kind := strings.ToLower(strings.TrimSpace(e.Forward.Kind))
	listen := strings.TrimSpace(e.Forward.Listen)
	if listen == "" {
		return "", usageErr("forward.listen is required")
	}
	kept := h.Forwards[:0]
	removed := false
	for _, fw := range h.Forwards {
		if fw.Listen == listen && (kind == "" || fw.Kind == kind) {
			removed = true
			continue
		}
		kept = append(kept, fw)
	}
	if !removed {
		return "", usageErr("host %q has no forward %s %s", alias, kind, listen)
	}
	h.Forwards = kept
	return "deleted forward " + listen + " on " + alias, nil
}

// applyClusterSave stores (or replaces) one cluster's declaration.
func applyClusterSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return "", usageErr("name is required")
	}
	if e.Cluster == nil {
		return "", usageErr("cluster is required")
	}
	if cfg.Clusters == nil {
		cfg.Clusters = map[string]config.Cluster{}
	}
	cl := e.Cluster
	cfg.Clusters[name] = config.Cluster{
		Members: append([]string(nil), cl.Members...),
		Tags:    append([]string(nil), cl.Tags...),
		Group:   strings.TrimSpace(cl.Group),
		Keyword: strings.TrimSpace(cl.Keyword),
		Roles:   cl.Roles,
		Notes:   strings.TrimSpace(cl.Notes),
	}
	return "saved cluster " + name, nil
}

// applyClusterDelete removes one cluster declaration.
func applyClusterDelete(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		return "", usageErr("name is required")
	}
	if _, ok := cfg.Clusters[name]; !ok {
		return "", usageErr("unknown cluster %q", name)
	}
	delete(cfg.Clusters, name)
	return "deleted cluster " + name, nil
}

// sectionPayload is the JSON payload a settings-block edit carries: the
// object as it appears in the vault under that key (ConfigEdit.Data).
func sectionPayload(e *proto.ConfigEdit, action string) (json.RawMessage, error) {
	data := json.RawMessage(strings.TrimSpace(string(e.Data)))
	if len(data) == 0 {
		return nil, usageErr("%s needs data (the JSON object to save)", action)
	}
	if !json.Valid(data) {
		return nil, usageErr("%s: data is not valid JSON", action)
	}
	return data, nil
}

// isNullJSON reports whether a payload is literally null.
func isNullJSON(data json.RawMessage) bool {
	return strings.TrimSpace(string(data)) == "null"
}

// sentKeys returns which keys a JSON object payload carries, so a merge can
// tell "not sent" from "sent empty".
func sentKeys(data json.RawMessage, action string) (map[string]json.RawMessage, error) {
	if isNullJSON(data) {
		return nil, nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, usageErr("%s: data must be a JSON object", action)
	}
	return keys, nil
}

// mergeJSONValue deep-merges patch onto base: two JSON objects merge key by
// key (recursively), and any other value — array, scalar, null — replaces
// base's. It is how a settings-block save is applied: an omitted key keeps its
// current value, a sent array replaces the whole list.
func mergeJSONValue(base, patch json.RawMessage) json.RawMessage {
	tb := strings.TrimSpace(string(base))
	tp := strings.TrimSpace(string(patch))
	if strings.HasPrefix(tb, "{") && strings.HasPrefix(tp, "{") {
		var bm, pm map[string]json.RawMessage
		if json.Unmarshal([]byte(tb), &bm) == nil && json.Unmarshal([]byte(tp), &pm) == nil {
			for k, v := range pm {
				if cur, ok := bm[k]; ok {
					bm[k] = mergeJSONValue(cur, v)
				} else {
					bm[k] = v
				}
			}
			if out, err := json.Marshal(bm); err == nil {
				return out
			}
		}
	}
	return json.RawMessage(tp)
}

// saveBlock applies one settings-block patch onto the live block and unmarshals
// the merged document into fresh — a FRESH value of the block's type, never the
// live struct. Unmarshalling a patch straight onto the live struct reuses the
// slice backing arrays, so a new element (a PolicyRule, an MCPServer, …) at the
// index of an old one inherits every field the patch omitted; fresh is what
// makes "a sent list replaces the old list" actually true.
func saveBlock(current any, patch json.RawMessage, fresh any, action string) error {
	cur := json.RawMessage("null")
	if current != nil {
		data, err := json.Marshal(current)
		if err != nil {
			return usageErr("%s: %v", action, err)
		}
		cur = data
	}
	merged := mergeJSONValue(cur, patch)
	if err := json.Unmarshal(merged, fresh); err != nil {
		return usageErr("%s: %v", action, err)
	}
	return nil
}

// objectPatch checks that a settings-block payload is a JSON object.
func objectPatch(data json.RawMessage, action string) error {
	if isNullJSON(data) {
		return usageErr("%s: data must be a JSON object", action)
	}
	_, err := sentKeys(data, action)
	return err
}

// applyAISave saves the ai.* block. The payload is merged onto the live block:
// a key it omits keeps its current value, so a caller that read config_get
// (where a literal api_key comes back as "" with api_key_set=true) can save
// the other fields without clearing the key. Sending "api_key":"" clears it.
//
// The merge works on the JSON shape rather than on the struct because
// AIConfig keeps the written api_key form (an env:NAME reference) beside the
// resolved one and restores it when marshalled; a fresh AIConfig built from
// the merged document makes the writer store the new written form.
func applyAISave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigAISave)
	if err != nil {
		return "", err
	}
	if err := objectPatch(data, proto.ConfigAISave); err != nil {
		return "", err
	}
	var cur any
	if cfg.AI != nil {
		cur = cfg.AI
	}
	var next config.AIConfig
	if err := saveBlock(cur, data, &next, proto.ConfigAISave); err != nil {
		return "", err
	}
	cfg.AI = &next
	return "saved ai settings", nil
}

// applyMCPSave saves the mcp.* block (servers, permissions, limits). Unlike the
// other settings blocks this one is a WHOLE-BLOCK REPLACE: the payload is the
// complete mcp.* block and is decoded into a fresh config.MCPConfig, so "{}"
// clears the block (deleting the last server works without saying "servers":[]),
// servers[] never reuse an old element's url/headers, and the permissions map
// is replaced rather than merged. Callers save the whole block (the window's
// MCP page marshals it), and a key-by-key merge would make removing a server
// or a permission impossible to express.
//
// The one thing carried over from the live block is a literal secret the
// caller could not have read back: for a server of the same name, a header or
// env value sent as "" keeps the old value (config_get redacts a literal to ""
// with headers_set/env_set, so echoing the snapshot back does not wipe it).
// A key the payload does NOT contain is deleted, and a non-empty value
// replaces the old one — clearing a secret is deleting the row.
func applyMCPSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigMCPSave)
	if err != nil {
		return "", err
	}
	if err := objectPatch(data, proto.ConfigMCPSave); err != nil {
		return "", err
	}
	var next config.MCPConfig
	if err := json.Unmarshal(data, &next); err != nil {
		return "", usageErr("mcp_save: %v", err)
	}
	keepMcpSecrets(cfg.MCP.Servers, next.Servers)
	cfg.MCP = next
	return "saved mcp settings", nil
}

// keepMcpSecrets carries a redacted header or env value over from the live
// block when the payload sends "" for the same server (matched by name) and
// the same key: "" means "unchanged" (the caller only ever saw a masked value
// from config_get), a missing key means the row was deleted, and a non-empty
// value is the new secret.
func keepMcpSecrets(oldServers, nextServers []config.MCPServer) {
	if len(oldServers) == 0 || len(nextServers) == 0 {
		return
	}
	old := make(map[string]*config.MCPServer, len(oldServers))
	for i := range oldServers {
		old[oldServers[i].Name] = &oldServers[i]
	}
	for i := range nextServers {
		o := old[nextServers[i].Name]
		if o == nil {
			continue
		}
		s := &nextServers[i]
		for k, v := range s.Headers {
			if v != "" {
				continue
			}
			if ov := o.Headers[k]; ov != "" {
				s.Headers[k] = ov
			}
		}
		if len(s.Env) == 0 {
			continue
		}
		oldEnv := map[string]string{}
		for _, kv := range o.Env {
			if k, v, ok := cutEnvEntry(kv); ok && k != "" && v != "" {
				oldEnv[k] = v
			}
		}
		for j, kv := range s.Env {
			k, v, ok := cutEnvEntry(kv)
			if !ok || k == "" || v != "" {
				continue
			}
			if ov := oldEnv[k]; ov != "" {
				s.Env[j] = k + "=" + ov
			}
		}
	}
}

// applyDefaultsSave saves the defaults.* block, merged field by field onto the
// live block (a nested object merges too; a list or scalar replaces).
func applyDefaultsSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigDefaultsSave)
	if err != nil {
		return "", err
	}
	if err := objectPatch(data, proto.ConfigDefaultsSave); err != nil {
		return "", err
	}
	var next config.Defaults
	if err := saveBlock(cfg.Defaults, data, &next, proto.ConfigDefaultsSave); err != nil {
		return "", err
	}
	cfg.Defaults = next
	return "saved defaults", nil
}

// applyNotifySave saves the notify.* block (the outbound webhook policy).
//
//	"webhook":null removes it.
func applyNotifySave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigNotifySave)
	if err != nil {
		return "", err
	}
	if isNullJSON(data) {
		cfg.Notify = nil
		return "removed notify settings", nil
	}
	if err := objectPatch(data, proto.ConfigNotifySave); err != nil {
		return "", err
	}
	var cur any
	if cfg.Notify != nil {
		cur = cfg.Notify
	}
	var next config.NotifyConfig
	if err := saveBlock(cur, data, &next, proto.ConfigNotifySave); err != nil {
		return "", err
	}
	cfg.Notify = &next
	return "saved notify settings", nil
}

// applyMonitorSave saves the defaults.health.monitor block. A null payload
// clears the block (back to the built-in defaults).
func applyMonitorSave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigMonitorSave)
	if err != nil {
		return "", err
	}
	if isNullJSON(data) {
		cfg.Defaults.Health.Monitor = nil
		return "cleared monitor defaults", nil
	}
	if err := objectPatch(data, proto.ConfigMonitorSave); err != nil {
		return "", err
	}
	var cur any
	if cfg.Defaults.Health.Monitor != nil {
		cur = cfg.Defaults.Health.Monitor
	}
	var next config.MonitorSettings
	if err := saveBlock(cur, data, &next, proto.ConfigMonitorSave); err != nil {
		return "", err
	}
	cfg.Defaults.Health.Monitor = &next
	return "saved monitor defaults", nil
}

// applyPolicySave saves the global command policy (defaults.policy): the
// enabled built-in policy ids and the user-defined block/review rules.
//
// The block and review lists are replaced whole: a rule in the new list never
// inherits cmd/arg/path from the rule that sat at the same index before
// (policyData in the window sends every field for the same reason; this side
// no longer depends on that).
func applyPolicySave(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	data, err := sectionPayload(e, proto.ConfigPolicySave)
	if err != nil {
		return "", err
	}
	if err := objectPatch(data, proto.ConfigPolicySave); err != nil {
		return "", err
	}
	var cur any
	if cfg.Defaults.Policy != nil {
		cur = cfg.Defaults.Policy
	}
	var next config.Policy
	if err := saveBlock(cur, data, &next, proto.ConfigPolicySave); err != nil {
		return "", err
	}
	cfg.Defaults.Policy = &next
	return "saved command policy", nil
}

// applyPolicyDelete removes the global command policy (back to the built-in
// default set).
func applyPolicyDelete(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	_ = e
	cfg.Defaults.Policy = nil
	return "deleted command policy (back to the built-in defaults)", nil
}

// applyHostSetSecret stores one of a host's literal secrets (the login
// passphrase, the key passphrase, the elevate passphrase). The value arrives
// in ConfigEdit.Data and never leaves this function: the summary — which is
// also what the approval dialog shows and what the audit detail records —
// names only the field and the host ("Password set for h1").
//
// A key that is absent keeps its current secret; a key sent as "" clears it.
func applyHostSetSecret(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	alias := strings.TrimSpace(e.Alias)
	if alias == "" {
		return "", usageErr("alias is required")
	}
	h := cfg.Hosts[alias]
	if h == nil {
		return "", usageErr("unknown host %q", alias)
	}
	data, err := sectionPayload(e, proto.ConfigHostSetSecret)
	if err != nil {
		return "", err
	}
	keys, err := sentKeys(data, proto.ConfigHostSetSecret)
	if err != nil {
		return "", err
	}
	var fields []string
	str := func(key string) (string, bool, error) {
		raw, ok := keys[key]
		if !ok {
			return "", false, nil
		}
		var v string
		if uerr := json.Unmarshal(raw, &v); uerr != nil {
			return "", false, usageErr("%s: %s must be a string", proto.ConfigHostSetSecret, key)
		}
		return v, true, nil
	}
	if v, ok, serr := str("password"); serr != nil {
		return "", serr
	} else if ok {
		h.Auth.SetPassword(v)
		if v != "" {
			// A new login passphrase replaces key authentication: the same
			// thing "改密码" does in the window (setHostPassword).
			h.Auth.Type = "password"
		}
		fields = append(fields, "password")
	}
	if v, ok, serr := str("passphrase"); serr != nil {
		return "", serr
	} else if ok {
		h.Auth.SetPassphrase(v)
		fields = append(fields, "passphrase")
	}
	if v, ok, serr := str("elevate_password"); serr != nil {
		return "", serr
	} else if ok {
		if h.Elevate == nil {
			return "", usageErr("host %q has no elevate block: set elevate.mode first", alias)
		}
		h.Elevate.SetPassword(v)
		fields = append(fields, "elevate.password")
	}
	if len(fields) == 0 {
		return "", usageErr("host_set_secret needs at least one of password, passphrase, elevate.password")
	}
	// The summary never carries a value.
	return "set " + strings.Join(fields, ", ") + " for " + alias, nil
}

// applyHostImportSSHConfig adds the hosts of the server machine's OpenSSH
// config (~/.ssh/config, HUFU_SSH_CONFIG overrides) to the catalogue. An alias
// the catalogue already has is left alone, exactly like the window's import:
// a config line never overwrites an edited entry.
func applyHostImportSSHConfig(cfg *config.Config, e *proto.ConfigEdit) (string, error) {
	_ = e
	entries, err := sshconfig.Load(sshconfig.DefaultPath())
	if err != nil {
		return "", fmt.Errorf("read ssh config: %w", err)
	}
	added, skipped := 0, 0
	for _, en := range entries {
		if _, exists := cfg.Hosts[en.Alias]; exists {
			skipped++
			continue
		}
		key := en.IdentityFile
		if key == "" {
			key = "~/.ssh/id_ed25519"
		}
		cfg.Hosts[en.Alias] = &config.Host{
			Addr:    en.Address(),
			User:    en.User,
			Auth:    config.Auth{Type: "key", Key: key},
			HostKey: config.HostKeyKnownHosts,
			Group:   "ssh-config",
		}
		added++
	}
	if added == 0 && skipped == 0 {
		return "no hosts in ssh config", nil
	}
	return fmt.Sprintf("imported %d host(s) from ssh config (skipped %d existing)", added, skipped), nil
}
