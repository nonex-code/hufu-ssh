package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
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

// F5.2.2 / F5.3.1 security: a recording is audit-grade data. The AI can read
// and upload local files, so the recordings directory must be on the same
// protected-path deny-list as the vault and the audit log even when upload
// roots are not configured.
func TestRecordingsAreProtectedPath(t *testing.T) {
	dir := enableRecording(t)
	cast := filepath.Join(dir, "session-1.cast")
	if err := os.WriteFile(cast, []byte(`{"version":2}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts": {"h": {"addr": "192.0.2.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`), cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{
		Config:    cfg,
		VaultPath: filepath.Join(cfgDir, "vault"),
		AuditPath: filepath.Join(cfgDir, "audit.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	if _, err := s.checkLocalPath(cast, nil, true); err == nil {
		t.Fatalf("recording %s was not rejected", cast)
	} else if code, _ := codeOf(err); code != proto.ErrPathDenied {
		t.Fatalf("checkLocalPath code = %q, want %q", code, proto.ErrPathDenied)
	}

	resp := s.handleUpload(context.Background(), proto.Request{
		Op: proto.OpUpload, Source: proto.SourceAI, Host: "h", Local: cast, Remote: "/tmp/x",
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrPathDenied {
		t.Fatalf("upload of a recording = %+v, want %s", resp.Error, proto.ErrPathDenied)
	}
}

// F5.3.3 regression: splitRedacted must not cut a secret. A 200-byte chunk with
// the secret straddling the len(text)-hold boundary exercises the walk-back
// loop, which the small-chunk tests never reach.
func TestSplitRedactedKeepsSecretWholeAcrossChunks(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "supersecret", "***") }
	// Secret starts at 130, so the naive cut at len(text)-64 = 136 lands in
	// the middle of it.
	text := strings.Repeat("a", 130) + "supersecret" + strings.Repeat("b", 60)
	if len(text) <= castRedactHold {
		t.Fatalf("test text is %d bytes, needs > %d", len(text), castRedactHold)
	}

	head, rest := splitRedacted(text, redact, castRedactHold)
	if strings.Contains(head, "supersecret") {
		t.Fatalf("head leaked the secret: %q", head)
	}
	if head+rest != text {
		t.Fatalf("split lost text: got %d bytes, want %d", len(head)+len(rest), len(text))
	}

	// Feed the tail plus a final chunk as the next output, then flush the
	// remainder the way close() does.
	next := rest + "end"
	head2, rest2 := splitRedacted(next, redact, castRedactHold)
	combined := head + head2 + redact(rest2)
	want := redact(text + "end")
	if combined != want {
		t.Fatalf("combined = %q, want %q", combined, want)
	}
	if strings.Contains(combined, "supersecret") {
		t.Fatalf("combined leaked the secret: %q", combined)
	}
}

// F5.3.3: the same boundary path through the recorder, so a regression in
// output()/flushLocked() is also caught, not only the pure split helper.
func TestCastRecorderRedactsLongChunksAtHoldBoundary(t *testing.T) {
	dir := enableRecording(t)
	rec, err := newCastRecorder(100, 30, func(s string) string {
		return strings.ReplaceAll(s, "supersecret", "***")
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil {
		t.Fatal("recording is disabled")
	}
	rec.output([]byte(strings.Repeat("a", 130) + "supersecret"))
	rec.output([]byte(strings.Repeat("b", 60) + "end"))
	rec.close()

	data, err := os.ReadFile(rec.path)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev []any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue // the v2 header is an object, not an event array
		}
		if len(ev) == 3 && ev[1] == "o" {
			s, _ := ev[2].(string)
			out.WriteString(s)
		}
	}
	want := strings.Repeat("a", 130) + "***" + strings.Repeat("b", 60) + "end"
	if out.String() != want {
		t.Fatalf("cast output = %q, want %q", out.String(), want)
	}
	if strings.Contains(out.String(), "supersecret") {
		t.Fatal("cast leaked the secret")
	}
	_ = dir
}
