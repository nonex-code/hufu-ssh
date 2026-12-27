package config

import (
	"strings"
	"testing"
)

// ai.policy.participation (issue #44 phase 2) defaults to ask — the AI plans
// and dry-runs, a human executes — survives a marshal/parse round trip, and
// refuses anything outside allow/ask/deny at load time.
func TestAIPolicyParticipationDefaultsAndValidation(t *testing.T) {
	cfg, err := Parse([]byte(`{}`), "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.AI.Policy.Participation != AIParticipationAsk {
		t.Fatalf("default ai.policy.participation = %q, want %q", cfg.AI.Policy.Participation, AIParticipationAsk)
	}
	for _, mode := range []string{AIParticipationAllow, AIParticipationAsk, AIParticipationDeny} {
		cfg, err := Parse([]byte(`{"ai": {"policy": {"participation": "`+mode+`"}}}`), "")
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if cfg.AI.Policy.Participation != mode {
			t.Fatalf("mode %q was stored as %q", mode, cfg.AI.Policy.Participation)
		}
		// The stored setting round-trips through Marshal, so the vault keeps
		// it across saves.
		b, err := cfg.Marshal()
		if err != nil {
			t.Fatalf("marshal %q: %v", mode, err)
		}
		if !strings.Contains(string(b), `"participation": "`+mode+`"`) && !strings.Contains(string(b), `"participation":"`+mode+`"`) {
			t.Fatalf("marshalled config lost participation %q:\n%s", mode, b)
		}
		again, err := Parse(b, "")
		if err != nil {
			t.Fatalf("re-parse %q: %v", mode, err)
		}
		if again.AI.Policy.Participation != mode {
			t.Fatalf("participation %q became %q after a round trip", mode, again.AI.Policy.Participation)
		}
	}
	for _, bad := range []string{"always", "never", "ALLOW", ""} {
		if bad == "" {
			continue // empty means "not set" and takes the default
		}
		if _, err := Parse([]byte(`{"ai": {"policy": {"participation": "`+bad+`"}}}`), ""); err == nil {
			t.Errorf("unknown participation %q was accepted", bad)
		}
	}
}
