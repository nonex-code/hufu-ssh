package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func enableRecording(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HUFU_SESSION_RECORD", "1")
	t.Setenv("HUFU_RECORD_DIR", dir)
	return dir
}

// F5.3.1 / F5.3.3: the cast is an asciinema v2 file and secrets are scrubbed
// before they reach it.
func TestCastRecorderWritesRedactedAsciinema(t *testing.T) {
	dir := enableRecording(t)
	rec, err := newCastRecorder(100, 30, func(s string) string {
		return strings.ReplaceAll(s, "hunter2", "***")
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil {
		t.Fatal("recording is disabled")
	}
	rec.output([]byte("login with hunter2\n"))
	rec.close()

	data, err := os.ReadFile(rec.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		t.Fatalf("cast has %d lines:\n%s", len(lines), data)
	}
	var header struct {
		Version int `json:"version"`
		Width   int `json:"width"`
		Height  int `json:"height"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatalf("header: %v (%s)", err, lines[0])
	}
	if header.Version != 2 || header.Width != 100 || header.Height != 30 {
		t.Fatalf("header = %+v", header)
	}
	if strings.Contains(string(data), "hunter2") {
		t.Fatalf("secret reached the cast:\n%s", data)
	}
	var ev []any
	if err := json.Unmarshal([]byte(lines[1]), &ev); err != nil {
		t.Fatalf("event: %v (%s)", err, lines[1])
	}
	if len(ev) != 3 || ev[1] != "o" || !strings.Contains(ev[2].(string), "login with ***") {
		t.Fatalf("event = %#v", ev)
	}
	if filepath.Dir(rec.path) != dir || !strings.HasSuffix(rec.path, ".cast") {
		t.Fatalf("recording path = %q", rec.path)
	}
}

func TestRecordingIsOffByDefault(t *testing.T) {
	t.Setenv("HUFU_SESSION_RECORD", "0")
	t.Setenv("HUFU_RECORD_DIR", t.TempDir())
	rec, err := newCastRecorder(80, 24, nil)
	if err != nil || rec != nil {
		t.Fatalf("recording = %v, err = %v", rec, err)
	}
}

// F5.3.4: expired casts and casts over the total disk budget are removed.
func TestPruneRecordingsEnforcesRetentionAndDiskBudget(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, size int, mod time.Time) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}
	expired := write("old.cast", 10, now.Add(-48*time.Hour))
	older := write("a.cast", 100, now.Add(-2*time.Hour))
	newer := write("b.cast", 100, now.Add(-time.Hour))
	notCast := write("keep.txt", 500, now)

	pruneRecordings(dir, now.Add(-24*time.Hour), 150)

	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatal("expired recording survived")
	}
	if _, err := os.Stat(older); !os.IsNotExist(err) {
		t.Fatal("oldest recording over the budget survived")
	}
	if _, err := os.Stat(newer); err != nil {
		t.Fatalf("newest recording was removed: %v", err)
	}
	if _, err := os.Stat(notCast); err != nil {
		t.Fatalf("non-cast file was removed: %v", err)
	}
}

func TestCastRecorderStopsAtFileLimit(t *testing.T) {
	enableRecording(t)
	t.Setenv("HUFU_RECORD_MAX_BYTES", "400")
	rec, err := newCastRecorder(80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		rec.output([]byte("0123456789abcdef0123456789abcdef\n"))
	}
	rec.close()
	info, err := os.Stat(rec.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 400 {
		t.Fatalf("cast grew past the limit: %d", info.Size())
	}
	data, _ := os.ReadFile(rec.path)
	if !strings.Contains(string(data), "recording truncated") {
		t.Fatalf("no truncation marker:\n%s", data)
	}
}

// F5.3.2: replay hands the cast to an existing player instead of shipping one.
func TestReplayCommandUsesAsciinema(t *testing.T) {
	exe, args, err := replayCommand(func(name string) (string, error) {
		if name != "asciinema" {
			t.Fatalf("looked up %q", name)
		}
		return "/usr/bin/asciinema", nil
	}, "session.cast")
	if err != nil {
		t.Fatal(err)
	}
	if exe != "/usr/bin/asciinema" || strings.Join(args, " ") != "play session.cast" {
		t.Fatalf("command = %q %q", exe, args)
	}

	_, _, err = replayCommand(func(string) (string, error) {
		return "", errors.New("not found")
	}, "session.cast")
	if err == nil || !strings.Contains(err.Error(), "asciinema") {
		t.Fatalf("missing player error = %v", err)
	}
}

// F5.3.3: a secret split across two PTY reads must still be redacted. Chunks
// are decided by the remote PTY, not by us.
func TestCastRecorderRedactsAcrossChunks(t *testing.T) {
	enableRecording(t)
	rec, err := newCastRecorder(80, 24, func(s string) string {
		return strings.ReplaceAll(s, "hunter2", "***")
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil {
		t.Fatal("recording is disabled")
	}
	rec.output([]byte("hunt"))
	rec.output([]byte("er2"))
	rec.output([]byte(" ok\n"))
	rec.close()

	data, err := os.ReadFile(rec.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hunter2") {
		t.Fatalf("split secret reached the cast:\n%s", data)
	}
	if !strings.Contains(string(data), "***") {
		t.Fatalf("redaction marker missing:\n%s", data)
	}
	// And the visible text stays readable: nothing dropped around the secret.
	var visible strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
		var ev []any
		if err := json.Unmarshal([]byte(line), &ev); err != nil || len(ev) != 3 {
			t.Fatalf("event %q: %v", line, err)
		}
		visible.WriteString(ev[2].(string))
	}
	if got := visible.String(); got != "*** ok\n" {
		t.Fatalf("visible output = %q", got)
	}
}
