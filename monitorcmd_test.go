package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseSpan(t *testing.T) {
	ok := map[string]time.Duration{
		"30s": 30 * time.Second,
		"15m": 15 * time.Minute,
		"6h":  6 * time.Hour,
		"1d":  24 * time.Hour,
		"7d":  7 * 24 * time.Hour,
	}
	for in, want := range ok {
		got, err := parseSpan(in)
		if err != nil || got != want {
			t.Fatalf("parseSpan(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "abc", "-1h", "0s"} {
		if _, err := parseSpan(bad); err == nil {
			t.Fatalf("parseSpan(%q) should fail", bad)
		}
	}
}

// captureStdout runs fn with stdout redirected and returns what it printed.
func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	code := fn()
	w.Close()
	os.Stdout = old
	b, _ := io.ReadAll(r)
	r.Close()
	return code, string(b)
}

func TestMonitorUsageIsOneJSONObject(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"monitor"}) })
	if code == 0 {
		t.Fatalf("monitor with no host must fail, got exit 0")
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
	if resp.OK || resp.Error == nil || resp.Error.Code == "" {
		t.Fatalf("response = %+v", resp)
	}

	code, out = captureStdout(t, func() int { return run([]string{"monitor", "history"}) })
	if code == 0 {
		t.Fatal("monitor history with no host must fail")
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
		t.Fatalf("history stdout is not one JSON object: %v (%q)", err, out)
	}
	if resp.OK || resp.Error == nil {
		t.Fatalf("history response = %+v", resp)
	}
}

func TestMonitorBadFlagsEmitUsage(t *testing.T) {
	code, out := captureStdout(t, func() int {
		return run([]string{"monitor", "history", "web", "--step", "nope"})
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (usage)", code)
	}
	if !strings.Contains(out, `"code":"usage"`) {
		t.Fatalf("stdout = %q", out)
	}
}

// With no agent running and autostart disabled the command still answers one
// JSON object with an error and a non-zero exit code (the same path as
// hufu-ssh ping: the CLI has no daemon_unavailable exit unless the dial fails,
// the autostart refusal is unlock_required).
func TestMonitorWithNoAgentEmitsJSONError(t *testing.T) {
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	t.Setenv("HUFU_ENDPOINT", "")
	addr := `\\.\pipe\hufu-ssh-monitor-test-` + time.Now().Format("150405.000000000")
	code, out := captureStdout(t, func() int {
		return run([]string{"monitor", "web", "--endpoint", addr})
	})
	if code == 0 {
		t.Fatal("a missing agent must not exit 0")
	}
	var resp struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if resp.OK || resp.Error == nil || resp.Error.Code == "" {
		t.Fatalf("response = %+v", resp)
	}
}
