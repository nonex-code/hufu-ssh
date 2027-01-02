package config

import (
	"fmt"
	"strings"
	"time"
)

// Per-host AI switches (hosts.<alias>.ai, ai_confirm, ai_confirm_window).
//
// The daemon enforces them for requests whose source is ai or mcp; human CLI
// and GUI requests are untouched. An empty value means "allow", so old
// catalogues keep working unchanged.
const (
	HostAIAllow = "allow"
	HostAIDeny  = "deny"
)

// DefaultAIConfirmWindow is how long a human's yes to「AI 连接时需要确认」
// covers further AI/MCP requests to that host when neither the host nor
// ai.policy.confirm_window sets a window.
const DefaultAIConfirmWindow = 15 * time.Minute

// MaxAIConfirmWindow caps a confirmation window (per host or global).
const MaxAIConfirmWindow = 24 * time.Hour

// validateConfirmWindow accepts a window in (0, 24h].
func validateConfirmWindow(field string, w Duration) error {
	if w <= 0 || time.Duration(w) > MaxAIConfirmWindow {
		return fmt.Errorf("%s must be > 0 and <= 24h (got %s)", field, time.Duration(w))
	}
	return nil
}

// validateHostAIFields checks and normalises the per-host AI switches. It is
// called from prepareHost.
func validateHostAIFields(h *Host) error {
	h.AI = strings.TrimSpace(h.AI)
	switch h.AI {
	case "", HostAIAllow, HostAIDeny:
	default:
		return fmt.Errorf("ai must be \"\", %q or %q (got %q)", HostAIAllow, HostAIDeny, h.AI)
	}
	// Zero inherits ai.policy.confirm_window; anything else must be a valid
	// window on its own.
	if h.AIConfirmWindow != 0 {
		if err := validateConfirmWindow("ai_confirm_window", h.AIConfirmWindow); err != nil {
			return err
		}
	}
	return nil
}

// AIHostAllowed reports whether the AI copilot and MCP may touch h at all:
// only an explicit "deny" turns a host off.
func (c *Config) AIHostAllowed(h *Host) bool {
	return h == nil || h.AI != HostAIDeny
}

// AIHostNeedsConfirm reports whether an AI/MCP request to h needs a human's
// confirmation before it may run.
func (c *Config) AIHostNeedsConfirm(h *Host) bool {
	return h != nil && h.AIConfirm
}

// AIHostConfirmWindow is the effective confirmation window for h: the host
// override, else ai.policy.confirm_window, else DefaultAIConfirmWindow.
func (c *Config) AIHostConfirmWindow(h *Host) time.Duration {
	if h != nil && h.AIConfirmWindow > 0 {
		return time.Duration(h.AIConfirmWindow)
	}
	if c != nil && c.AI != nil && c.AI.Policy.ConfirmWindow > 0 {
		return time.Duration(c.AI.Policy.ConfirmWindow)
	}
	return DefaultAIConfirmWindow
}
