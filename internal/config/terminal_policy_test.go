package config

import "testing"

// ai.policy.terminal defaults to fill — the mode that puts the text on the
// input line and leaves Enter to the human — and anything else the cockpit
// would not understand is refused at load time.
func TestAIPolicyTerminalDefaultsAndValidation(t *testing.T) {
	cfg, err := Parse([]byte(`{}`), "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.AI.Policy.Terminal != TerminalFill {
		t.Fatalf("default ai.policy.terminal = %q, want %q", cfg.AI.Policy.Terminal, TerminalFill)
	}
	for _, mode := range []string{TerminalFill, TerminalExecute, TerminalOff} {
		cfg, err := Parse([]byte(`{"ai": {"policy": {"terminal": "`+mode+`"}}}`), "")
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if cfg.AI.Policy.Terminal != mode {
			t.Fatalf("mode %q was stored as %q", mode, cfg.AI.Policy.Terminal)
		}
	}
	if _, err := Parse([]byte(`{"ai": {"policy": {"terminal": "run"}}}`), ""); err == nil {
		t.Fatal("an unknown terminal mode was accepted")
	}
}
