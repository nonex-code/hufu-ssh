package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

func TestFactsUsageIsOneJSONObject(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"facts"}) })
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (usage)", code)
	}
	var resp struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if resp.OK || resp.Error == nil || resp.Error.Code != "usage" {
		t.Fatalf("response = %+v", resp)
	}
}

// --last never dials: it reads the cached snapshot even with no agent around.
func TestFactsLastReadsCacheWithoutAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HUFU_NO_AUTOSTART", "1")

	snap := facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		CollectedAt:   time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC),
		Host:          "web",
		OS:            facts.OSFact{ID: "debian", VersionID: "12"},
	}
	if _, err := facts.Save("web", snap); err != nil {
		t.Fatal(err)
	}
	code, out := captureStdout(t, func() int { return run([]string{"facts", "web", "--last"}) })
	if code != 0 {
		t.Fatalf("exit = %d, stdout = %s", code, out)
	}
	var got struct {
		OK     bool        `json:"ok"`
		Cached bool        `json:"cached"`
		Facts  facts.Facts `json:"facts"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || !got.Cached || got.Facts.OS.ID != "debian" {
		t.Fatalf("output = %+v", got)
	}
}

func TestFactsLastWithoutCacheIsAnError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	code, out := captureStdout(t, func() int { return run([]string{"facts", "nothing-here", "--last"}) })
	if code == 0 {
		t.Fatalf("missing cache must fail, stdout = %s", out)
	}
	if !strings.Contains(out, `"ok":false`) {
		t.Fatalf("stdout = %s", out)
	}
}

func TestFactsContradictingFlags(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"facts", "web", "--last", "--refresh"}) })
	if code != 1 || !strings.Contains(out, `"code":"usage"`) {
		t.Fatalf("exit=%d out=%s", code, out)
	}
}
