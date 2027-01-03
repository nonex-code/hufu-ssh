package daemon

// config_get is the read-only, redacted view of the vault catalogue a mux
// client (the desktop window over local IPC, the browser over WebSocket, a
// paired device over TLS) reads instead of the in-process *config.Config the
// window used to hold: defaults (policy, bookmarks, groups, audit_log, …),
// hosts, clusters, ai.*, mcp.*, notify.*, monitor.* and the catalogue revision.
//
// # Secrets only ever travel as references
//
// A literal secret (a host password, a key passphrase, an elevate password,
// an AI api_key, a webhook URL, an MCP header or env value) is never sent
// back: it comes out as "" and the sibling "<key>_set": true says that a value
// is set. An env:NAME / file:PATH reference is returned as written, because a
// reference is what the user wrote and what a save expects back.
//
// config_get needs only the read capability, so a paired ai/mcp device may
// call it — which is exactly why the redaction must be absolute, and why the
// write side (config_edit's settings actions) merges onto the live block: a
// caller that echoes back a masked secret as "" and omits it keeps it.

import (
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiMemoryViewMax caps the memory text config_get returns (and ai_memory_save
// accepts): the memory file is a handful of notes, not a dump.
const aiMemoryViewMax = 1 << 20

// handleConfigGet answers config_get: the sanitized catalogue and its rev.
func (s *Server) handleConfigGet(req proto.Request) proto.Response {
	cfg := s.config()
	doc, err := configView(cfg)
	if err != nil {
		return fail(proto.ErrInternal, "config_get: "+err.Error(), req.Host)
	}
	rev := cfg.ConfigRev
	return proto.Response{OK: true, Host: req.Host, Rev: &rev, Data: doc}
}

// configView builds the JSON document config_get answers with.
func configView(cfg *config.Config) (json.RawMessage, error) {
	out := map[string]any{}

	defaults := map[string]any{}
	if err := roundTripJSON(cfg.Defaults, &defaults); err != nil {
		return nil, err
	}
	out["defaults"] = defaults
	out["policy"] = defaults["policy"]
	if health, ok := defaults["health"].(map[string]any); ok {
		out["monitor"] = health["monitor"]
	}

	hosts := make(map[string]any, len(cfg.Hosts))
	aliases := make([]string, 0, len(cfg.Hosts))
	for alias := range cfg.Hosts {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		h := cfg.Hosts[alias]
		if h == nil {
			continue
		}
		m, err := sanitizedHost(alias, h)
		if err != nil {
			return nil, err
		}
		hosts[alias] = m
	}
	out["hosts"] = hosts

	clusters := map[string]any{}
	if err := roundTripJSON(cfg.Clusters, &clusters); err != nil {
		return nil, err
	}
	out["clusters"] = clusters

	if cfg.AI != nil {
		ai := map[string]any{}
		if err := roundTripJSON(cfg.AI, &ai); err != nil {
			return nil, err
		}
		redactLiteralSecret(ai, "api_key")
		out["ai"] = ai
	} else {
		out["ai"] = nil
	}
	out["ai_memory"] = aiMemoryView(cfg)

	mcp := map[string]any{}
	if err := roundTripJSON(cfg.MCP, &mcp); err != nil {
		return nil, err
	}
	redactMcpSecrets(mcp)
	out["mcp"] = mcp

	if cfg.Notify != nil {
		notify := map[string]any{}
		if err := roundTripJSON(cfg.Notify, &notify); err != nil {
			return nil, err
		}
		if hook, ok := notify["webhook"].(map[string]any); ok {
			redactLiteralSecret(hook, "url")
		}
		out["notify"] = notify
	} else {
		out["notify"] = nil
	}

	out["rev"] = cfg.ConfigRev
	return json.Marshal(out)
}

// aiMemoryView is the AI long-term memory block config_get carries beside the
// ai.* settings: whether it is on, the resolved path on the server machine,
// and the text of the file itself (capped, "" when the file does not exist).
// The memory file is plain notes for the model, not a secret.
func aiMemoryView(cfg *config.Config) map[string]any {
	v := map[string]any{"enabled": false, "path": "", "text": ""}
	if cfg == nil || cfg.AI == nil {
		return v
	}
	v["enabled"] = cfg.AI.Memory.Enabled
	p := strings.TrimSpace(cfg.AI.Memory.Path)
	v["path"] = p
	if p == "" {
		return v
	}
	if data, err := os.ReadFile(p); err == nil {
		if len(data) > aiMemoryViewMax {
			data = data[:aiMemoryViewMax]
		}
		v["text"] = string(data)
	}
	return v
}

// sanitizedHost renders one host the way it may leave the daemon: the vault's
// own JSON shape, with every literal secret replaced by "" and a sibling
// "<key>_set": true. Used by config_get and the temporary-host ops.
func sanitizedHost(alias string, h *config.Host) (map[string]any, error) {
	m := map[string]any{}
	if err := roundTripJSON(h, &m); err != nil {
		return nil, err
	}
	m["alias"] = alias
	if auth, ok := m["auth"].(map[string]any); ok {
		redactLiteralSecret(auth, "password")
		redactLiteralSecret(auth, "passphrase")
	}
	if elev, ok := m["elevate"].(map[string]any); ok {
		redactLiteralSecret(elev, "password")
	}
	return m, nil
}

// redactLiteralSecret replaces a literal secret with "" and records
// "<key>_set": true. A reference (env:NAME / file:PATH) is left as written.
func redactLiteralSecret(m map[string]any, key string) {
	v, ok := m[key]
	if !ok {
		return
	}
	s, _ := v.(string)
	if s == "" || config.IsSecretRef(s) {
		return
	}
	m[key] = ""
	m[key+"_set"] = true
}

// redactMcpSecrets scrubs the per-server header values and env entries of the
// mcp block: an external MCP server's headers usually carry a bearer token and
// its env entries carry keys, so both follow the same rule as a host password
// (an env:/file: reference survives, a literal comes back empty).
func redactMcpSecrets(mcp map[string]any) {
	servers, _ := mcp["servers"].([]any)
	for _, item := range servers {
		srv, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if headers, ok := srv["headers"].(map[string]any); ok {
			set := map[string]any{}
			for k, v := range headers {
				s, _ := v.(string)
				if s == "" || config.IsSecretRef(s) {
					continue
				}
				headers[k] = ""
				set[k] = true
			}
			if len(set) > 0 {
				srv["headers_set"] = set
			}
		}
		if env, ok := srv["env"].([]any); ok {
			anySet := false
			for i, raw := range env {
				s, _ := raw.(string)
				k, v, found := cutEnvEntry(s)
				if !found || v == "" || config.IsSecretRef(v) {
					continue
				}
				env[i] = k + "="
				anySet = true
			}
			if anySet {
				srv["env_set"] = true
			}
		}
	}
}

// cutEnvEntry splits "KEY=value" the way an MCP env entry is written.
func cutEnvEntry(s string) (key, value string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// roundTripJSON marshals v and unmarshals it into out: the one copy of the
// vault's JSON shape, so config_get cannot drift from what the vault holds
// (and a field with a custom MarshalJSON — Auth, Elevate, AIConfig — is
// rendered the way the vault stores it).
func roundTripJSON(v any, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
