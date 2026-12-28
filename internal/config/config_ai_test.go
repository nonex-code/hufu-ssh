package config

import (
	"strings"
	"testing"
)

// TestOldRecentOutputKeysStillLoad: an older config file that still writes the
// retired recent-output keys under ai.context must keep loading — the keys are
// ignored, not an error — the two context switches that remain are untouched,
// and the next save drops the retired keys.
func TestOldRecentOutputKeysStillLoad(t *testing.T) {
	src := `{
  "ai": {
    "context": {
      "include_recent_output": true,
      "recent_lines": 50,
      "include_server_info": true,
      "include_health": true
    }
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatalf("an old config with the retired keys must still load: %v", err)
	}
	if cfg.AI == nil || !cfg.AI.Context.IncludeServerInfo || !cfg.AI.Context.IncludeHealth {
		t.Fatalf("ai.context = %+v, want both remaining switches kept", cfg.AI)
	}
	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"include_recent_output", "recent_lines"} {
		if strings.Contains(string(data), gone) {
			t.Fatalf("a retired key was written back (%s):\n%s", gone, data)
		}
	}
	if !strings.Contains(string(data), `"include_server_info": true`) {
		t.Fatalf("the remaining switch was lost:\n%s", data)
	}

	// A fresh config carries no line count either (the old default of 50 is
	// gone with the keys).
	def, err := Parse([]byte(`{"ai":{}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	defData, err := def.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(defData), "recent_lines") || strings.Contains(string(defData), "include_recent_output") {
		t.Fatalf("a fresh config carries a retired key:\n%s", defData)
	}
}
