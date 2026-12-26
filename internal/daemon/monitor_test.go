package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func lastAuditLine(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var out map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &out); err != nil {
		t.Fatalf("audit line: %v", err)
	}
	return out
}

func TestMonitorHistoryWithoutStoreIsNotRunning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	h := newHarness(t)

	resp := h.call(t, proto.Request{Op: proto.OpMonitorHistory, Host: "local", Range: "1h"})
	if resp.Error != nil {
		t.Fatalf("history without a store must not be an error: %+v", resp.Error)
	}
	if resp.Monitor == nil {
		t.Fatal("no monitor payload")
	}
	if resp.Monitor.Coverage.State != monitor.StateNotRunning {
		t.Fatalf("state = %q, want not_running", resp.Monitor.Coverage.State)
	}
	if len(resp.Monitor.Series) != 0 || resp.Monitor.Points != 0 {
		t.Fatalf("a host that never saved must have no series: %+v", resp.Monitor)
	}
	if resp.Action != "" && resp.Action != proto.OpMonitorHistory {
		t.Fatalf("action = %q", resp.Action)
	}
	// Asking for history must not create the directory.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("a read-only history query created %d entries", len(entries))
	}
}

func TestMonitorHistoryUnknownHost(t *testing.T) {
	t.Setenv("HUFU_MONITOR_DIR", t.TempDir())
	h := newHarness(t)
	resp := h.call(t, proto.Request{Op: proto.OpMonitorHistory, Host: "nope"})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestMonitorHistoryReadsWhatTheSamplerSaved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	t.Setenv("HUFU_MONITOR_SAVE", "1")
	h := newHarness(t)

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Current != nil })
	// A second point, so the aggregator has two samples to bucket.
	sh.SampleHealthNow()
	pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Total >= 2 })

	resp := h.call(t, proto.Request{Op: proto.OpMonitorHistory, Host: "local", Range: "1h"})
	if resp.Error != nil {
		t.Fatalf("history = %+v", resp.Error)
	}
	if resp.Monitor == nil || len(resp.Monitor.Series) == 0 {
		t.Fatalf("saved samples must produce series: %+v", resp.Monitor)
	}
	if resp.Monitor.Coverage.Points < 2 {
		t.Fatalf("coverage points = %d", resp.Monitor.Coverage.Points)
	}
	if resp.Monitor.Coverage.State != monitor.StateOK {
		t.Fatalf("state = %q, want ok while the session is live and saving", resp.Monitor.Coverage.State)
	}
	if len(resp.Monitor.Coverage.Runs) == 0 {
		t.Fatal("a saved host must carry its run interval")
	}
	if resp.Monitor.StepS <= 0 {
		t.Fatalf("step_s = %d", resp.Monitor.StepS)
	}
	// The stored shape is the wire shape.
	b, err := json.Marshal(resp.Monitor)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"host"`, `"range"`, `"coverage"`, `"series"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("monitor JSON is missing %s: %s", key, b)
		}
	}

	// Purging empties the store: the panel's clear button is the only caller.
	resp = h.call(t, proto.Request{Op: proto.OpMonitorHistory, Host: "local", Range: "all", MonitorPurge: true})
	if resp.Error != nil {
		t.Fatalf("purge = %+v", resp.Error)
	}
	if resp.Monitor.Coverage.Points != 0 {
		t.Fatalf("purge left %d points", resp.Monitor.Coverage.Points)
	}
}

func TestMonitorSaveOffWritesNoDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	h := newHarness(t)

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Current != nil })

	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("monitor.save=false must not create %s: %v", dir, entries)
	}
}

func TestMonitorHistoryAuditLines(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	t.Setenv("HUFU_MONITOR_SAVE", "1")
	h := newHarness(t)
	auditPath := filepath.Join(filepath.Dir(h.keyPath), "audit.log")

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Current != nil })
	sh.SampleHealthNow()
	pollSnapshot(t, sh, func(s proto.HealthSnapshot) bool { return s.Total >= 2 })

	// Pure sampling goes straight into the store: no audit line per point.
	before := countLines(t, auditPath)
	if after := countLines(t, auditPath); after != before {
		t.Fatalf("sampling wrote %d audit lines", after-before)
	}

	// One explicit history call is exactly one audit line.
	resp := h.call(t, proto.Request{Op: proto.OpMonitorHistory, Host: "local", Range: "1h", Source: proto.SourceCLI})
	if resp.Error != nil {
		t.Fatalf("history = %+v", resp.Error)
	}
	if got := countLines(t, auditPath); got != before+1 {
		t.Fatalf("audit lines = %d, want %d", got, before+1)
	}
	entry := lastAuditLine(t, auditPath)
	if entry["op"] != proto.OpMonitorHistory {
		t.Fatalf("audit op = %v", entry["op"])
	}
	time.Sleep(50 * time.Millisecond)
}
