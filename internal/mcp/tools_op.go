package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// hufu_op is the directory the non-everyday operations moved into when the
// top-level tool list was cut to five tools (mcp/tools.go): health, monitoring
// history, the 16 safe wrappers, the operations platform (facts/check/runbook),
// the changing system/firewall/container/image/compose operations shared with
// the AI copilot (internal/opstools), containers, Kubernetes and
// docker-compose.
//
// This file only adds two things the standalone tools did not have: the group
// label each operation belongs to (opGroups) and the directory lookup/listing
// behaviour. The definitions themselves — names, descriptions and input
// schemas — still come straight from the *ToolDefs() builders through
// opCatalogDefs(), so there is exactly one copy of every description and it
// cannot drift. TestOpDirectoryMatchesToolDefs fails if a builder gains or
// loses a tool without opGroups following it.
//
// Execution is unchanged: an op name is handed to the same handler that served
// it as a standalone tool (callCatalogTool), so the approval gate, dry-run
// default, plan-first behaviour, audit trail and HUFU_AI_PARTICIPATION check
// are the ones those handlers already carry.

// opGroupOrder is the fixed group vocabulary: list order and the value of
// args.group. Anything else is refused.
var opGroupOrder = []string{"health", "monitor", "safe", "ops", "script", "cluster", "host", "forward", "system", "firewall", "container", "image", "file", "k8s", "compose", "batch", "completer", "settings", "ai"}

// opGroups maps each catalog operation name to its group. Names are the
// original tool names, never renamed.
var opGroups = map[string]string{
	// health
	"ssh_health": "health",
	"ssh_sample": "health",
	// monitor
	"monitor_history": "monitor",
	"monitor_purge":   "monitor",
	// safe wrappers (internal/safeops registry)
	"ssh_safe_account":    "safe",
	"ssh_safe_chmod":      "safe",
	"ssh_safe_chown":      "safe",
	"ssh_safe_config_set": "safe",
	"ssh_safe_cron":       "safe",
	"ssh_safe_dd":         "safe",
	"ssh_safe_firewall":   "safe",
	"ssh_safe_kill":       "safe",
	"ssh_safe_mkfs":       "safe",
	"ssh_safe_mount":      "safe",
	"ssh_safe_package":    "safe",
	"ssh_safe_rm":         "safe",
	"ssh_safe_rsync":      "safe",
	"ssh_safe_service":    "safe",
	"ssh_safe_system":     "safe",
	"ssh_safe_write":      "safe",
	// operations platform
	"facts_get":    "ops",
	"check_run":    "ops",
	"runbook_list": "ops",
	"runbook_show": "ops",
	"runbook_run":  "ops",
	// script library (local files: runbooks, policy packs, exports)
	"script_list":   "script",
	"script_save":   "script",
	"script_delete": "script",
	"script_import": "script",
	"script_export": "script",
	// clusters
	"cluster_list":    "cluster",
	"cluster_monitor": "cluster",
	"cluster_diff":    "cluster",
	"cluster_run":     "cluster",
	"cluster_save":    "cluster",
	"cluster_delete":  "cluster",
	// host catalogue (vault config)
	"host_save":       "host",
	"host_delete":     "host",
	"group_save":      "host",
	"group_delete":    "host",
	"host_move_group": "host",
	// host forwards (vault config lines, not an open tunnel)
	"forward_save":   "forward",
	"forward_delete": "forward",
	// system: services, timers, crontab (internal/opstools write ops)
	"ssh_service_start":   "system",
	"ssh_service_stop":    "system",
	"ssh_service_restart": "system",
	"ssh_service_reload":  "system",
	"ssh_service_enable":  "system",
	"ssh_service_disable": "system",
	"ssh_timer_start":     "system",
	"ssh_timer_stop":      "system",
	"ssh_timer_enable":    "system",
	"ssh_timer_disable":   "system",
	"ssh_timer_trigger":   "system",
	"ssh_crontab_write":   "system",
	// firewall (internal/opstools write ops)
	"ssh_firewall_write": "firewall",
	// containers
	"ssh_container_list":    "container",
	"ssh_container_logs":    "container",
	"ssh_container_images":  "container",
	"ssh_container_start":   "container",
	"ssh_container_stop":    "container",
	"ssh_container_restart": "container",
	"ssh_container_rm":      "container",
	// container operations (internal/opstools write ops)
	"ssh_container_create":  "container",
	"ssh_container_import":  "container",
	"ssh_container_upgrade": "container",
	"ssh_container_edit":    "container",
	"ssh_container_commit":  "container",
	"ssh_container_export":  "container",
	// networks / volumes / configs (internal/opstools write ops)
	"ssh_container_network_create": "container",
	"ssh_container_network_rm":     "container",
	"ssh_container_volume_create":  "container",
	"ssh_container_volume_rm":      "container",
	"ssh_container_volume_prune":   "container",
	"ssh_container_config_create":  "container",
	"ssh_container_config_rm":      "container",
	// images (internal/opstools write ops)
	"ssh_image_pull":          "image",
	"ssh_image_build":         "image",
	"ssh_image_prune":         "image",
	"ssh_image_builder_prune": "image",
	"ssh_image_push":          "image",
	"ssh_image_tag":           "image",
	"ssh_image_save":          "image",
	"ssh_image_rm":            "image",
	// kubernetes
	"ssh_k8s_get":             "k8s",
	"ssh_k8s_logs":            "k8s",
	"ssh_k8s_describe":        "k8s",
	"ssh_k8s_scale":           "k8s",
	"ssh_k8s_rollout_restart": "k8s",
	"ssh_k8s_delete":          "k8s",
	// remote files
	"file_mkdir":  "file",
	"file_rename": "file",
	// batch
	"batch_upload": "batch",
	// completer (local: ~/.hufu-ssh/complete)
	"completer_abbr_add":    "completer",
	"completer_abbr_delete": "completer",
	"completer_prefs":       "completer",
	"completer_clear_host":  "completer",
	// window settings whitelist (local: ~/.hufu-ssh/gui.json)
	"settings_get": "settings",
	"settings_set": "settings",
	// AI panel saved sessions (local: ~/.hufu-ssh/ai-sessions)
	"ai_session_list":   "ai",
	"ai_session_delete": "ai",
	// docker-compose
	"ssh_compose_ls":      "compose",
	"ssh_compose_ps":      "compose",
	"ssh_compose_logs":    "compose",
	"ssh_compose_up":      "compose",
	"ssh_compose_down":    "compose",
	"ssh_compose_restart": "compose",
	"ssh_compose_create":  "compose",
}

// opSummaryMax is the longest summary the directory carries, in characters.
// hufu_op op "help" returns the full description when the summary is not
// enough.
const opSummaryMax = 120

// opCatalogDefs assembles the catalog's definitions from the same builders the
// flat surface uses. Nothing here rewrites a description or a schema.
func opCatalogDefs() []tool {
	defs := make([]tool, 0, len(opGroups))
	defs = append(defs, healthToolDefs()...)
	defs = append(defs, monitorToolDefs()...)
	defs = append(defs, safeToolDefs()...)
	defs = append(defs, opsToolDefs()...)
	defs = append(defs, writeToolDefs()...)
	defs = append(defs, containerToolDefs()...)
	return defs
}

// opEntry is one line of the directory: what op "list" returns.
type opEntry struct {
	Name    string `json:"name"`
	Group   string `json:"group"`
	Summary string `json:"summary"`
}

// opDirectory returns the catalog sorted by operation name.
func opDirectory() []opEntry {
	defs := opCatalogDefs()
	out := make([]opEntry, 0, len(defs))
	for _, d := range defs {
		out = append(out, opEntry{
			Name:    d.Name,
			Group:   opGroups[d.Name],
			Summary: opSummary(d.Description),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// opDefByName returns the original definition of one catalog operation.
func opDefByName(name string) (tool, bool) {
	for _, d := range opCatalogDefs() {
		if d.Name == name {
			return d, true
		}
	}
	return tool{}, false
}

// opSummary is the first sentence of a description, cut to at most
// opSummaryMax characters: the directory stays a directory, not a copy of
// every full description. A sentence ends at a '。' or at a '.' followed by
// whitespace or the end, so a dot inside a path or a version number
// (./.hufu/runbooks, 9.6) does not end it.
func opSummary(desc string) string {
	s := strings.TrimSpace(desc)
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		if r[i] == '。' {
			s = string(r[:i+1])
			break
		}
		if r[i] == '.' && (i+1 == len(r) || unicode.IsSpace(r[i+1])) {
			s = string(r[:i+1])
			break
		}
	}
	return truncateRunes(s, opSummaryMax)
}

// truncateRunes cuts s to at most max characters, marking the cut with an
// ellipsis that counts towards the limit.
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func validOpGroup(g string) bool {
	for _, v := range opGroupOrder {
		if v == g {
			return true
		}
	}
	return false
}

// hufuOpDef is the single entry point for the catalog. It stays terse: the
// detail lives behind op "list" and op "help".
func hufuOpDef() tool {
	return tool{
		Name: "hufu_op",
		Description: "The directory of the other hufu-ssh operations: server health and monitoring history, the safe wrappers " +
			"(ssh_safe_*), the operations platform (facts_get, check_run, runbook_list/show/run), the changing " +
			"system/firewall/container/image/compose operations shared with the AI copilot (services, timers, crontab, " +
			"firewall, container actions, images, networks/volumes/configs, compose create — all plan-first and gated by " +
			"the AI participation setting), the script library (script_list/save/delete/import/export), clusters " +
			"(cluster_list/monitor/diff/run), containers, Kubernetes and docker-compose. With no op (or op \"list\") it " +
			"returns {count, ops:[{name, group, summary}]} sorted by name, optionally filtered with args {group}; with " +
			"op \"help\" and args {name} it returns that operation's full description and input schema " +
			"{name, description, input_schema}; with any other op it runs the operation named, with args exactly as the " +
			"standalone tool took them and the same result. Approval, dry-run defaults, plan-first behaviour, audit and " +
			"the AI participation gate are unchanged.",
		InputSchema: object(map[string]any{
			"op": str("Operation name. Omit or use \"list\" for the catalog; \"help\" (with args {name}) for one operation's full description and input schema."),
			"args": map[string]any{
				"type": "object",
				"description": "Arguments for the operation. For list: {group: \"health|monitor|safe|ops|script|cluster|system|firewall|container|image|k8s|compose\"} to filter. " +
					"For help: {name: \"<operation>\"}.",
			},
		}),
	}
}

// callOpTool serves hufu_op: list, help, or one catalog operation.
func (s *Server) callOpTool(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}
	if rerr := decodeArgs(raw, &p); rerr != nil {
		return nil, rerr
	}
	args := normalizeArgs(p.Args)
	switch op := strings.TrimSpace(p.Op); op {
	case "", "list":
		return opList(args), nil
	case "help":
		return opHelp(args), nil
	default:
		if _, ok := opDefByName(op); !ok {
			return usageResult(fmt.Sprintf("unknown op %q: hufu_op with op \"list\" returns the available operations", op)), nil
		}
		if content, rerr, handled := s.callCatalogTool(ctx, op, args); handled {
			return content, rerr
		}
		// opDefByName found it, so a handler must exist: reaching here means
		// the catalog and the handlers disagree.
		return usageResult(fmt.Sprintf("op %q is listed but has no handler; this is a bug", op)), nil
	}
}

// normalizeArgs turns an absent or null args object into {} so the handlers
// below never have to tell the two apart from an empty object.
func normalizeArgs(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage("{}")
	}
	return raw
}

// opList answers op "" / "list": {count, ops:[{name, group, summary}]} sorted
// by name, filtered by args.group when given.
func opList(raw json.RawMessage) any {
	var a struct {
		Group string `json:"group"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	group := strings.TrimSpace(a.Group)
	if group != "" && !validOpGroup(group) {
		return usageResult(fmt.Sprintf("unknown group %q: use one of %s", group, strings.Join(opGroupOrder, ", ")))
	}
	entries := opDirectory()
	ops := make([]opEntry, 0, len(entries))
	for _, e := range entries {
		if group != "" && e.Group != group {
			continue
		}
		ops = append(ops, e)
	}
	return textResult(marshal(map[string]any{
		"count": len(ops),
		"ops":   ops,
	}), false)
}

// opHelp answers op "help": {name, description, input_schema} — the original
// definition, unchanged.
func opHelp(raw json.RawMessage) any {
	var a struct {
		Name string `json:"name"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return usageResult("hufu_op help needs args.name: the operation name from hufu_op with op \"list\"")
	}
	def, ok := opDefByName(name)
	if !ok {
		return usageResult(fmt.Sprintf("unknown op %q: hufu_op with op \"list\" returns the available operations", name))
	}
	return textResult(marshal(map[string]any{
		"name":         def.Name,
		"description":  def.Description,
		"input_schema": def.InputSchema,
	}), false)
}
