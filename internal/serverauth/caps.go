// Package serverauth is the single source of the server/client trust model:
// the server's Ed25519 identity (key, self-signed certificate, SPKI pin), the
// one-time pairing secret, the mutual-TLS configuration, the per-IP pairing
// throttle and the seven device capabilities.
//
// The capability constants live here and nowhere else: internal/wire and the
// server both import this package instead of defining their own copy, so
// "what a device may do" has exactly one definition (design round #187).
package serverauth

import (
	"fmt"
	"sort"
	"strings"
)

// Cap is one device capability. These seven values are the whole set: read,
// exec, session, forward, approve, audit, admin.
type Cap string

// The seven capabilities, final (design round #187, #185, #190).
const (
	// CapRead: read-only queries (info, history, facts, inventory, diffs).
	CapRead Cap = "read"
	// CapExec: run a command or a flow on a host. It does NOT imply session.
	CapExec Cap = "exec"
	// CapSession: open or watch an interactive shell (and the file panel that
	// rides on its connection). Never granted to a machine kind.
	CapSession Cap = "session"
	// CapForward: start, list or stop a port forward. Never granted to a
	// machine kind.
	CapForward Cap = "forward"
	// CapApprove: answer an approval request, and list the inbox. Never
	// granted to a machine kind, so an AI can never approve its own request.
	CapApprove Cap = "approve"
	// CapAudit: read the audit trail and AI transcripts. Never granted to a
	// machine kind.
	CapAudit Cap = "audit"
	// CapAdmin: change the catalogue, policies, schedules, devices, unlock.
	// Never granted to a machine kind.
	CapAdmin Cap = "admin"
)

// AllCaps is every capability in its canonical order.
var AllCaps = []Cap{CapRead, CapExec, CapSession, CapForward, CapApprove, CapAudit, CapAdmin}

// Device kinds. The kind is part of what the pairing issued, not a request
// field: a machine kind is what keeps an AI process away from the human-only
// capabilities below.
//
// There are five: the design's four (desktop, cli, mcp, agent) plus ai, the
// in-app Copilot loop. ai is a machine kind exactly like mcp — both are
// refused the human-only capabilities — and keeping them apart is what lets
// the audit trail say which of the two acted. This list is the one definition
// of what a kind means; internal/wire mirrors the strings in its hello frame
// and a cross-package test locks the two lists together.
const (
	KindDesktop = "desktop"
	KindCLI     = "cli"
	KindMCP     = "mcp"
	KindAI      = "ai"
	KindAgent   = "agent"
)

// AllKinds is the five paired-device kinds in canonical order. It is the one
// list in the tree: internal/wire keeps its own strings for the hello frame
// and a cross-package test compares them against this. The local IPC
// connection reports a transport pseudo-kind ("local") in hello; it is not a
// device kind, never enters the server's device ledger and is never passed to
// ValidateCaps, so it is deliberately absent here.
var AllKinds = []string{KindDesktop, KindCLI, KindMCP, KindAI, KindAgent}

// knownKinds is the closed set of device kinds. An unknown kind is refused
// rather than treated as human: a typo must not quietly hand out admin.
var knownKinds = map[string]bool{
	KindDesktop: true,
	KindCLI:     true,
	KindMCP:     true,
	KindAI:      true,
	KindAgent:   true,
}

// humanOnly is the set a machine device (kind mcp or ai) may never hold.
var humanOnly = map[Cap]bool{
	CapApprove: true,
	CapAudit:   true,
	CapSession: true,
	CapForward: true,
	CapAdmin:   true,
}

// HumanOnlyCaps lists the capabilities a machine kind can never hold, in the
// canonical order.
func HumanOnlyCaps() []Cap {
	return []Cap{CapSession, CapForward, CapApprove, CapAudit, CapAdmin}
}

// IsMachineKind reports whether kind is an AI or MCP device.
func IsMachineKind(kind string) bool { return kind == KindMCP || kind == KindAI }

// KnownKind reports whether kind is one of the five device kinds.
func KnownKind(kind string) bool { return knownKinds[kind] }

// ValidCap reports whether c is one of the seven capabilities.
func ValidCap(c Cap) bool {
	for _, k := range AllCaps {
		if k == c {
			return true
		}
	}
	return false
}

// NormalizeCaps trims and lower-cases each value and removes duplicates,
// keeping the canonical capability order (unknown values sort last, so
// ValidateCaps can still name them).
func NormalizeCaps(caps []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(caps))
	for _, raw := range caps {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	rank := func(s string) int {
		for i, k := range AllCaps {
			if string(k) == s {
				return i
			}
		}
		return len(AllCaps)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return out[i] < out[j]
	})
	return out
}

// ValidateCaps checks a device's capability list before it is trusted: the
// kind must be known, every value must be one of the seven, and a machine
// kind (mcp, ai) must not hold a human-only capability. It is the one
// implementation of that rule in the repository.
func ValidateCaps(kind string, caps []string) error {
	if !KnownKind(kind) {
		return fmt.Errorf("unknown device kind %q (want %s, %s, %s, %s or %s)",
			kind, KindDesktop, KindCLI, KindMCP, KindAI, KindAgent)
	}
	for _, raw := range caps {
		c := Cap(strings.ToLower(strings.TrimSpace(raw)))
		if !ValidCap(c) {
			return fmt.Errorf("unknown capability %q", raw)
		}
		if IsMachineKind(kind) && humanOnly[c] {
			return fmt.Errorf("a %s device may not hold %q", kind, c)
		}
	}
	return nil
}

// HasCap reports whether caps contains c. It never normalises: the device's
// list is validated once, when it is loaded.
func HasCap(caps []string, c Cap) bool {
	for _, raw := range caps {
		if Cap(raw) == c {
			return true
		}
	}
	return false
}
