package daemon

// policy_list / policy_save / policy_delete: the global shell command policy
// (defaults.policy of the vault config: which built-in policies are enabled
// and the user's own block/review rules). The window's 命令策略 page used to
// read and write it in-process through agent.UpdateConfig; on the mux path it
// is these three ops.
//
// policy_list is a read (read capability: the policy is not a secret and a
// model may see what it is held to). policy_save and policy_delete are admin
// and delegate to config_edit, so they pass the very same approval gate, the
// same if_rev/rev check and the same audit row as every other catalogue edit.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

// builtinPolicyView is one built-in policy as policy_list returns it.
type builtinPolicyView struct {
	ID      string              `json:"id"`
	Group   string              `json:"group"`
	Title   string              `json:"title"`
	Mode    string              `json:"mode"`
	Rules   []config.PolicyRule `json:"rules"`
	Default bool                `json:"default"`
}

// handlePolicyOp answers policy_list, policy_save and policy_delete.
func (s *Server) handlePolicyOp(ctx context.Context, req proto.Request) proto.Response {
	switch req.Op {
	case proto.OpPolicyList:
		cfg := s.config()
		builtins := config.BuiltinPolicies()
		views := make([]builtinPolicyView, 0, len(builtins))
		for _, bp := range builtins {
			views = append(views, builtinPolicyView{
				ID: bp.ID, Group: bp.Group, Title: bp.Title, Mode: bp.Mode,
				Rules: bp.Rules, Default: bp.Default,
			})
		}
		rev := cfg.ConfigRev
		data, err := json.Marshal(map[string]any{
			"policy":          cfg.Defaults.Policy,
			"enabled":         cfg.Defaults.Policy.EnabledPolicyIDs(),
			"builtin":         views,
			"effective_block": effectiveRules(cfg),
			"rev":             rev,
		})
		if err != nil {
			return fail(proto.ErrInternal, "policy_list: "+err.Error(), req.Host)
		}
		return proto.Response{OK: true, Host: req.Host, Rev: &rev, Data: data}

	case proto.OpPolicySave, proto.OpPolicyDelete:
		return s.policyEdit(ctx, req)
	}
	return fail(proto.ErrUnsupported, "unknown policy op", req.Host)
}

// policyEdit turns policy_save / policy_delete into the matching config_edit
// so both entries share the approval gate, the if_rev check and the revision.
func (s *Server) policyEdit(ctx context.Context, req proto.Request) proto.Response {
	var a struct {
		Policy json.RawMessage `json:"policy"`
		IfRev  *int64          `json:"if_rev"`
	}
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, req.Op+": the arguments are not a JSON object", req.Host)
		}
	}
	edit := &proto.ConfigEdit{Action: proto.ConfigPolicyDelete, IfRev: a.IfRev}
	if req.Op == proto.OpPolicySave {
		data := a.Policy
		if len(data) == 0 || strings.TrimSpace(string(data)) == "null" {
			return fail(proto.ErrUsage, "policy_save needs policy (the command policy object)", req.Host)
		}
		edit.Action = proto.ConfigPolicySave
		edit.Data = data
	}
	r := req
	r.Op = proto.OpConfigEdit
	r.Config = edit
	return s.handleConfigEdit(ctx, r)
}

// effectiveRules is the block/review rule set the daemon enforces right now:
// the enabled built-in policies plus the user's own rules.
func effectiveRules(cfg *config.Config) map[string]any {
	pol := cfg.EffectiveShellPolicy()
	if pol == nil {
		return map[string]any{"block": []any{}, "review": []any{}}
	}
	return map[string]any{
		"block":  append([]any{}, rulesToAny(pol.Block)...),
		"review": append([]any{}, rulesToAny(pol.Review)...),
	}
}

func rulesToAny(rules []shellast.Rule) []any {
	out := make([]any, 0, len(rules))
	for _, r := range rules {
		out = append(out, r)
	}
	return out
}
