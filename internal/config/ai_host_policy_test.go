package config

import (
	"encoding/json"
	"testing"
	"time"
)

// The per-host AI switches keep their defaults and round-trip through JSON:
// an old catalogue with no ai fields stays silent (allow, no confirm, global
// window), while explicit values survive a save.
func TestAIHostPolicyJSONRoundTrip(t *testing.T) {
	// Absent everywhere: ai.policy.confirm_window defaults to 15m.
	c, err := Parse([]byte(`{"hosts": {"dev": {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(c.AI.Policy.ConfirmWindow); got != DefaultAIConfirmWindow {
		t.Fatalf("default ai.policy.confirm_window = %s, want %s", got, DefaultAIConfirmWindow)
	}
	h := c.Hosts["dev"]
	if h.AI != "" || h.AIConfirm || h.AIConfirmWindow != 0 {
		t.Fatalf("absent host AI fields = %+v, want zero values", h)
	}
	if got := c.AIHostConfirmWindow(h); got != DefaultAIConfirmWindow {
		t.Fatalf("effective window = %s, want %s", got, DefaultAIConfirmWindow)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	// The default is materialised on save (like the other ai.policy defaults),
	// while the untouched host fields stay omitted.
	if !json.Valid(data) {
		t.Fatalf("marshalled config is not valid JSON: %s", data)
	}
	var raw struct {
		AI struct {
			Policy map[string]json.RawMessage `json:"policy"`
		} `json:"ai"`
		Hosts map[string]map[string]json.RawMessage `json:"hosts"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if got := string(raw.AI.Policy["confirm_window"]); got != `"15m0s"` {
		t.Fatalf("marshalled confirm_window = %s, want \"15m0s\"", got)
	}
	for _, k := range []string{"ai", "ai_confirm", "ai_confirm_window"} {
		if v, ok := raw.Hosts["dev"][k]; ok {
			t.Fatalf("untouched host field %q was written as %s", k, v)
		}
	}

	// Explicit values round-trip.
	in := `{
	  "ai": {"policy": {"confirm_window": "30m"}},
	  "hosts": {
	    "prod": {"addr": "10.0.0.6:22", "user": "deploy", "auth": {"type": "key", "key": "/k"},
	             "ai": "deny", "ai_confirm": true, "ai_confirm_window": "5m"}
	  }
	}`
	c, err = Parse([]byte(in), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(c.AI.Policy.ConfirmWindow); got != 30*time.Minute {
		t.Fatalf("confirm_window = %s, want 30m", got)
	}
	data, err = c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(again.AI.Policy.ConfirmWindow); got != 30*time.Minute {
		t.Fatalf("confirm_window after round trip = %s, want 30m", got)
	}
	ph := again.Hosts["prod"]
	if ph.AI != HostAIDeny || !ph.AIConfirm || time.Duration(ph.AIConfirmWindow) != 5*time.Minute {
		t.Fatalf("host AI fields after round trip = %+v", ph)
	}
}

func TestAIHostPolicyValidation(t *testing.T) {
	host := func(extra string) string {
		return `{"hosts": {"dev": {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}` + extra + `}}}`
	}
	for _, ai := range []string{"allow", "deny", ""} {
		js := host(``)
		if ai != "" {
			js = host(`,"ai":` + `"` + ai + `"`)
		}
		if _, err := Parse([]byte(js), ""); err != nil {
			t.Errorf("host ai %q should be accepted: %v", ai, err)
		}
	}
	if _, err := Parse([]byte(host(`,"ai":"maybe"`)), ""); err == nil {
		t.Error("host ai \"maybe\" must be rejected")
	}
	if _, err := Parse([]byte(host(`,"ai_confirm_window":"5m"`)), ""); err != nil {
		t.Errorf("valid host ai_confirm_window rejected: %v", err)
	}
	for _, bad := range []string{`"-5s"`, `"25h"`} {
		if _, err := Parse([]byte(host(`,"ai_confirm_window":`+bad)), ""); err == nil {
			t.Errorf("host ai_confirm_window %s must be rejected", bad)
		}
	}

	// Global window: (0, 24h] once given (0 is "unset" and defaults to 15m).
	if _, err := Parse([]byte(`{"ai": {"policy": {"confirm_window": "1h"}}}`), ""); err != nil {
		t.Errorf("valid confirm_window rejected: %v", err)
	}
	for _, bad := range []string{`"-1m"`, `"25h"`} {
		if _, err := Parse([]byte(`{"ai": {"policy": {"confirm_window": `+bad+`}}}`), ""); err == nil {
			t.Errorf("ai.policy.confirm_window %s must be rejected", bad)
		}
	}
}

func TestAIHostPolicyHelpers(t *testing.T) {
	cfg := &Config{AI: &AIConfig{Policy: AIPolicy{ConfirmWindow: Duration(30 * time.Minute)}}}
	if !cfg.AIHostAllowed(nil) || !cfg.AIHostAllowed(&Host{}) || !cfg.AIHostAllowed(&Host{AI: HostAIAllow}) {
		t.Error("empty/allow must be allowed")
	}
	if cfg.AIHostAllowed(&Host{AI: HostAIDeny}) {
		t.Error("ai=deny must not be allowed")
	}
	if cfg.AIHostNeedsConfirm(nil) || cfg.AIHostNeedsConfirm(&Host{}) {
		t.Error("confirm must default to off")
	}
	if !cfg.AIHostNeedsConfirm(&Host{AIConfirm: true}) {
		t.Error("ai_confirm=true must need confirmation")
	}

	// Window: host override → ai.policy.confirm_window → 15m.
	if got := cfg.AIHostConfirmWindow(&Host{AIConfirmWindow: Duration(5 * time.Minute)}); got != 5*time.Minute {
		t.Errorf("host override window = %s, want 5m", got)
	}
	if got := cfg.AIHostConfirmWindow(&Host{}); got != 30*time.Minute {
		t.Errorf("global window = %s, want 30m", got)
	}
	noGlobal := &Config{}
	if got := noGlobal.AIHostConfirmWindow(&Host{}); got != DefaultAIConfirmWindow {
		t.Errorf("default window = %s, want %s", got, DefaultAIConfirmWindow)
	}
	var nilCfg *Config
	if got := nilCfg.AIHostConfirmWindow(&Host{}); got != DefaultAIConfirmWindow {
		t.Errorf("nil config window = %s, want %s", got, DefaultAIConfirmWindow)
	}
}
