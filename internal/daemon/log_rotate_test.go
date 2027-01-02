package daemon

// W7-B: the log level floor and the log file's rotation. The rotation itself is
// the audit trail's (rotateIfNeeded / pruneArchives in log.go), so these tests
// also pin that the log file and the trail share one policy.

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// HUFU_LOG_LEVEL is a floor: everything below it is dropped before it reaches
// the logger. An unset or unrecognised value means info, which is today's
// behaviour.
func TestLogLevelFloor(t *testing.T) {
	cases := []struct {
		env   string
		level string
		want  bool
	}{
		{"", logDebug, false},
		{"", logInfo, true},
		{"", logWarn, true},
		{"debug", logDebug, true},
		{"debug", logInfo, true},
		{"warn", logInfo, false},
		{"warn", logWarn, true},
		{"warn", logError, true},
		{"WARN", logWarn, true},
		{"error", logWarn, false},
		{"error", logError, true},
		{"nonsense", logInfo, true},
		{"nonsense", logDebug, false},
	}
	for _, c := range cases {
		t.Setenv("HUFU_LOG_LEVEL", c.env)
		if got := logEnabled(c.level); got != c.want {
			t.Fatalf("HUFU_LOG_LEVEL=%q level=%s: enabled=%v, want %v", c.env, c.level, got, c.want)
		}
	}
}

func TestLogLevelDropsLines(t *testing.T) {
	t.Setenv("HUFU_LOG_LEVEL", "warn")
	var buf strings.Builder
	lg := log.New(&buf, "", 0)
	logEvent(lg, logDebug, "daemon", "", "quiet")
	logEvent(lg, logInfo, "daemon", "", "also quiet")
	if buf.Len() != 0 {
		t.Fatalf("lines below the floor were written: %s", buf.String())
	}
	logEvent(lg, logWarn, "daemon", "", "kept")
	if !strings.Contains(buf.String(), `msg="kept"`) {
		t.Fatalf("a line at the floor was dropped: %s", buf.String())
	}
}

// The doctor reports the numbers in force, so LogSettings must read the same
// environment the daemon does.
func TestLogSettingsReportsEnv(t *testing.T) {
	t.Setenv("HUFU_LOG_LEVEL", "error")
	t.Setenv("HUFU_LOG_MAX_BYTES", "1024")
	t.Setenv("HUFU_LOG_ROTATE_HOURS", "6")
	t.Setenv("HUFU_LOG_RETENTION_DAYS", "7")
	level, maxBytes, rotateHours, retentionDays := LogSettings()
	if level != "error" || maxBytes != 1024 || rotateHours != 6 || retentionDays != 7 {
		t.Fatalf("LogSettings = %q %d %d %d", level, maxBytes, rotateHours, retentionDays)
	}
	t.Setenv("HUFU_AUDIT_ROTATE_HOURS", "12")
	t.Setenv("HUFU_AUDIT_RETENTION_DAYS", "5")
	rh, rd := AuditRotation()
	if rh != 12 || rd != 5 {
		t.Fatalf("AuditRotation = %d %d, want 12 5", rh, rd)
	}
}

// A log file that reaches HUFU_LOG_MAX_BYTES is rotated aside instead of
// growing without bound.
func TestLogSinkRotatesAtByteCap(t *testing.T) {
	t.Setenv("HUFU_LOG_MAX_BYTES", "64")
	t.Setenv("HUFU_LOG_ROTATE_HOURS", "24")
	dir := t.TempDir()
	path := filepath.Join(dir, "serve.log")
	sink, err := newLogSink(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	line := strings.Repeat("x", 39) + "\n"
	for i := 0; i < 3; i++ {
		if _, err := sink.Write([]byte(line)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "serve.log.") {
			archives++
		}
	}
	if archives == 0 {
		t.Fatalf("no rotated archive after 3 writes of %d bytes with a 64-byte cap", len(line))
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 64 {
		t.Fatalf("active log is %d bytes, over the 64-byte cap", fi.Size())
	}
}

// The rotation period is the audit trail's too: a file opened in one calendar
// period is renamed aside at the start of the next.
func TestLogSinkRotatesByAge(t *testing.T) {
	t.Setenv("HUFU_LOG_MAX_BYTES", "1048576")
	t.Setenv("HUFU_LOG_ROTATE_HOURS", "24")
	dir := t.TempDir()
	path := filepath.Join(dir, "serve.log")
	sink, err := newLogSink(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	sink.now = func() time.Time { return base }
	if _, err := sink.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	sink.now = func() time.Time { return base.Add(24 * time.Hour) }
	if _, err := sink.Write([]byte("next day\n")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "serve.log.") {
			return
		}
	}
	t.Fatalf("no archive across a day boundary: %v", entries)
}
