package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiPolicyApplies reports whether a request comes from a model-facing entry
// point (the AI copilot or an MCP client) and therefore follows each host's
// 「允许 AI 操作」/「AI 连接时需要确认」 switches. Human CLI and GUI traffic
// keeps its own approval policy and is never filtered here.
func aiPolicyApplies(ctx context.Context, req proto.Request) bool {
	source := sourceFor(ctx, req)
	return source == proto.SourceAI || source == proto.SourceMCP
}

// aiHostGate is the single enforcement point for the per-host AI switches.
// Every host-scoped handler (exec, upload, download, ping, health, sample,
// monitor history/purge) calls it right after resolving the host and returns
// its response when it is non-nil.
//
//   - 「允许 AI 操作」off: the request is refused with ErrBlocked and the
//     message the model sees word for word.
//   - 「AI 连接时需要确认」on and no live lease: a human is asked through the
//     approval hub. A yes opens a lease for the host's confirmation window
//     (audited as 「AI 确认空窗期开启 <alias> N 分钟」); a no, a timeout or no
//     front end at all refuses the request with the same wording the rest of
//     the gate uses.
//
// Human requests (source cli/gui) return nil immediately.
func (s *Server) aiHostGate(ctx context.Context, req proto.Request, h *config.Host) *proto.Response {
	if h == nil || !aiPolicyApplies(ctx, req) {
		return nil
	}
	cfg := s.config()
	if !cfg.AIHostAllowed(h) {
		resp := fail(proto.ErrBlocked,
			fmt.Sprintf("AI 不允许操作主机 %s（服务器管理里「允许 AI 操作」已关闭）", h.Alias), req.Host)
		s.serverLogEvent(logWarn, "aipolicy", "", "AI host denied",
			"host", h.Alias, "source", sourceFor(ctx, req), "op", req.Op)
		return &resp
	}
	if !cfg.AIHostNeedsConfirm(h) {
		return nil
	}
	now := time.Now()
	if s.aiLeaseValid(h.Alias, now) {
		return nil
	}

	window := cfg.AIHostConfirmWindow(h)
	label := confirmWindowLabel(window)
	wait := cfg.ApprovalWait()
	ap := proto.Approval{
		ID:       newID(),
		Op:       req.Op,
		Host:     h.Alias,
		Source:   sourceFor(ctx, req),
		Reason:   fmt.Sprintf("AI 请求连接 %s，需要确认（确认后 %s内不再询问）", h.Alias, label),
		TimeoutS: int(wait.Seconds()),
	}
	actx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	allow, code, by := s.hub.ask(actx, ap)
	if allow {
		approverFrom(ctx).set(by)
	}
	if !allow {
		_, resp := approvalRefusal(code, h.Alias, wait)
		return resp
	}
	until := time.Now().Add(window)
	s.setAILease(h.Alias, until)
	entry := auditForSource(sourceFor(ctx, req), auditEntry{
		Time:      time.Now().UTC().Format(time.RFC3339Nano),
		Op:        "ai_confirm",
		Tool:      req.Tool,
		SessionID: req.SessionID,
		Host:      h.Alias,
		Detail:    fmt.Sprintf("AI 确认空窗期开启 %s %s", h.Alias, label),
		OK:        true,
	})
	// The row names the connection's device and the human who said yes.
	auditDeviceFor(ctx, &entry)
	s.audit.write(entry)
	s.serverLogEvent(logInfo, "aipolicy", "", "AI confirm lease opened",
		"host", h.Alias, "window", window.String(), "source", sourceFor(ctx, req))
	return nil
}

// confirmWindowLabel renders a confirmation window for the approval dialog
// and the audit trail: whole minutes read as「N 分钟」, sub-minute windows as
// 「N 秒」, anything else as a Go duration string.
func confirmWindowLabel(d time.Duration) string {
	if d >= time.Minute {
		if d%time.Minute == 0 {
			return fmt.Sprintf("%d 分钟", int(d/time.Minute))
		}
		return d.String()
	}
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return d.String()
}

// approvalRefusal turns the hub's refusal code into the prepared response a
// caller returns. gate() and aiHostGate() share it so both ask the same
// questions in the same words.
func approvalRefusal(code, host string, wait time.Duration) (label string, resp *proto.Response) {
	label = "denied"
	msg := "the user denied this action"
	switch code {
	case proto.ErrApprovalUnavailable:
		label = "unavailable"
		msg = "this host requires human approval, but no front end is attached: open hufu-ssh and unlock it"
	case proto.ErrApprovalTimeout:
		label = "timeout"
		msg = fmt.Sprintf("nobody approved the action within %s", wait)
	case proto.ErrLocked:
		// The vault was locked while the approval waited; the hub closed it
		// (lockVault / abortPending), nobody denied it.
		label = "locked"
		msg = "the vault was locked while this approval was pending; unlock it and try again"
	}
	r := fail(code, msg, host)
	r.Approval = label
	return label, &r
}

// --- confirmation leases ---------------------------------------------------

// aiLeaseValid reports whether alias still has an unexpired confirmation
// lease at now. An expired lease is dropped on the spot.
func (s *Server) aiLeaseValid(alias string, now time.Time) bool {
	s.aiLeaseMu.Lock()
	defer s.aiLeaseMu.Unlock()
	until, ok := s.aiLeases[alias]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(s.aiLeases, alias)
		return false
	}
	return true
}

// setAILease records that alias is confirmed until the given time.
func (s *Server) setAILease(alias string, until time.Time) {
	s.aiLeaseMu.Lock()
	if s.aiLeases == nil {
		s.aiLeases = map[string]time.Time{}
	}
	s.aiLeases[alias] = until
	s.aiLeaseMu.Unlock()
}

// clearStaleAILeases drops the leases whose host disappeared from the
// catalogue or whose AI switch, confirmation flag or effective confirmation
// window changed between old and next. A temporary host (not in the catalogue)
// keeps its lease: saving an unrelated setting must not re-ask for it.
func (s *Server) clearStaleAILeases(old, next *config.Config) {
	s.aiLeaseMu.Lock()
	defer s.aiLeaseMu.Unlock()
	for alias := range s.aiLeases {
		nh := catalogueHost(next, alias)
		if nh == nil {
			if s.tempHost(alias) != nil {
				continue
			}
			delete(s.aiLeases, alias)
			continue
		}
		oh := catalogueHost(old, alias)
		if oh == nil ||
			oh.AI != nh.AI ||
			oh.AIConfirm != nh.AIConfirm ||
			oh.AIConfirmWindow != nh.AIConfirmWindow ||
			old.AIHostConfirmWindow(oh) != next.AIHostConfirmWindow(nh) {
			delete(s.aiLeases, alias)
		}
	}
}

// catalogueHost is the saved host named alias, or nil.
func catalogueHost(c *config.Config, alias string) *config.Host {
	if c == nil {
		return nil
	}
	return c.Hosts[alias]
}

// filterClustersForAI trims the cluster view OpHosts hands to AI/MCP. A host
// whose「允许 AI 操作」is off must not surface as a member, a declared member
// or a role either; a cluster left with no visible member disappears whole.
// Aliases that are not in the catalogue (a declaration naming a host that no
// longer exists) are left as they are — they name no host to hide.
func filterClustersForAI(cfg *config.Config, clusters []proto.ClusterInfo) []proto.ClusterInfo {
	if len(clusters) == 0 {
		return clusters
	}
	allowed := func(alias string) bool {
		return cfg.AIHostAllowed(catalogueHost(cfg, alias))
	}
	out := make([]proto.ClusterInfo, 0, len(clusters))
	for _, cl := range clusters {
		members := make([]string, 0, len(cl.Members))
		for _, m := range cl.Members {
			if allowed(m) {
				members = append(members, m)
			}
		}
		if len(members) == 0 {
			continue
		}
		next := cl
		next.Members = members
		if len(cl.Declared) > 0 {
			declared := make([]string, 0, len(cl.Declared))
			for _, m := range cl.Declared {
				if allowed(m) {
					declared = append(declared, m)
				}
			}
			if len(declared) == 0 {
				declared = nil
			}
			next.Declared = declared
		}
		if len(cl.Roles) > 0 {
			roles := make(map[string]string, len(cl.Roles))
			for alias, role := range cl.Roles {
				if allowed(alias) {
					roles[alias] = role
				}
			}
			if len(roles) == 0 {
				roles = nil
			}
			next.Roles = roles
		}
		out = append(out, next)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
