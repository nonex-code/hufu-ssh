package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

func TestExitCodeContract(t *testing.T) {
	cases := map[string]int{
		ErrUsage:               ExitUsage,
		ErrConfig:              ExitUsage,
		ErrUnknownHost:         ExitUsage,
		ErrDaemonDown:          ExitDaemon,
		ErrLocked:              ExitConnect,
		ErrHostKey:             ExitConnect,
		ErrAuth:                ExitConnect,
		ErrConnect:             ExitConnect,
		ErrUnlockRequired:      ExitConnect,
		ErrElevation:           ExitConnect,
		ErrBlocked:             ExitBlocked,
		ErrPathDenied:          ExitBlocked,
		ErrElevDenied:          ExitBlocked,
		ErrApprovalDenied:      ExitBlocked,
		ErrApprovalUnavailable: ExitBlocked,
		ErrTransfer:            ExitTransfer,
		ErrTimeout:             ExitTimeout,
		ErrApprovalTimeout:     ExitTimeout,
	}
	for code, want := range cases {
		resp := Response{Error: &Error{Code: code}}
		if got := resp.ExitCodeFor(); got != want {
			t.Fatalf("%s: exit %d, want %d", code, got, want)
		}
	}
	if got := (Response{}).ExitCodeFor(); got != ExitOK {
		t.Fatalf("ok: exit %d", got)
	}
	rc := 7
	if got := (Response{ExitCode: &rc}).ExitCodeFor(); got != ExitRemote {
		t.Fatalf("remote: exit %d, want %d", got, ExitRemote)
	}
}

func TestRequestSourceDefaultsToCLI(t *testing.T) {
	if got := (Request{}).SourceOrDefault(); got != SourceCLI {
		t.Fatalf("empty source = %q", got)
	}
	for _, src := range []string{SourceAI, SourceCLI, SourceGUI, SourceMCP} {
		if got := (Request{Source: src}).SourceOrDefault(); got != src {
			t.Fatalf("source %q became %q", src, got)
		}
	}
}

func TestHealthSnapshotJSONShape(t *testing.T) {
	ts := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	snap := HealthSnapshot{
		Host:            "web",
		SessionID:       "s1",
		TS:              ts,
		Current:         &health.Sample{Time: ts, CPUPct: 12.5},
		Samples:         []health.Sample{{Time: ts, CPUPct: 12.5}},
		Deltas:          []health.Delta{{Field: "cpu", Current: 12.5, Prev: 11}},
		Thresholds:      health.Thresholds{Warn: 80, Crit: 90},
		ConnectionState: "connected",
	}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, key := range []string{`"host"`, `"session_id"`, `"ts"`, `"current"`, `"samples"`, `"deltas"`, `"thresholds"`, `"connection_state"`} {
		if !strings.Contains(js, key) {
			t.Fatalf("snapshot JSON is missing %s: %s", key, js)
		}
	}
	var back HealthSnapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Host != "web" || back.Current == nil || back.Current.CPUPct != 12.5 || back.ConnectionState != "connected" {
		t.Fatalf("round trip lost data: %+v", back)
	}
	if !back.TS.Equal(ts) {
		t.Fatalf("ts = %v", back.TS)
	}
}

func TestHostInfoCarriesAssets(t *testing.T) {
	h := HostInfo{Alias: "web", Tags: []string{"prod"}, Notes: "primary", Jump: []string{"bastion"}}
	b, _ := json.Marshal(h)
	for _, want := range []string{`"tags":["prod"]`, `"notes":"primary"`, `"jump":["bastion"]`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
}
