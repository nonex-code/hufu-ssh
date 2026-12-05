package daemon

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// F7.2.2: a log line carries level, module and a request id, so one call can
// be followed through the daemon.
func TestStructuredLogFields(t *testing.T) {
	var buf strings.Builder
	lg := log.New(&buf, "", 0)
	logEvent(lg, logInfo, "daemon", "req-123", "request", "op", "exec", "ok", true)
	got := buf.String()
	for _, want := range []string{
		"level=info",
		"module=daemon",
		"req=req-123",
		`msg="request"`,
		`op="exec"`,
		`ok="true"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("log line missing %q: %s", want, got)
		}
	}
}

func TestStructuredLogOmitsEmptyRequestID(t *testing.T) {
	var buf strings.Builder
	logEvent(log.New(&buf, "", 0), logWarn, "", "", "hello")
	got := buf.String()
	if strings.Contains(got, "req=") {
		t.Fatalf("empty request id was logged: %s", got)
	}
	if !strings.Contains(got, "module=daemon") {
		t.Fatalf("default module missing: %s", got)
	}
}

func TestStructuredLogSanitisesKeys(t *testing.T) {
	var buf strings.Builder
	logEvent(log.New(&buf, "", 0), logInfo, "daemon", "r1", "m", "bad key", "v")
	if !strings.Contains(buf.String(), `bad_key="v"`) {
		t.Fatalf("key was not sanitised: %s", buf.String())
	}
}

func TestServerLogEventRedactsValues(t *testing.T) {
	var buf strings.Builder
	s := &Server{log: log.New(&buf, "", 0), secrets: []string{"hunter2"}}
	s.serverLogEvent(logInfo, "daemon", "r1", "request", "command", "echo hunter2")
	got := buf.String()
	if strings.Contains(got, "hunter2") {
		t.Fatalf("secret reached the log: %s", got)
	}
	if !strings.Contains(got, "***") {
		t.Fatalf("redaction marker missing: %s", got)
	}
}

func TestRequestIDContext(t *testing.T) {
	ctx := withRequestID(context.Background(), "abc")
	if got := requestIDFromContext(ctx); got != "abc" {
		t.Fatalf("request id = %q", got)
	}
	if got := requestIDFromContext(context.Background()); got != "" {
		t.Fatalf("empty context id = %q", got)
	}
}

func TestDaemonLogFileIsHonoured(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "hufu.log")
	t.Setenv("HUFU_LOG_FILE", logPath)
	payload, err := config.EmptyPayload()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(payload, dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, Logger: log.New(io.Discard, "", 0), AuditPath: filepath.Join(dir, "audit.log")})
	if err != nil {
		t.Fatal(err)
	}
	s.serverLogEvent(logInfo, "daemon", "req-1", "request", "op", "exec")
	s.Shutdown()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"level=info", "module=daemon", "req=req-1", `msg="request"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("log file missing %q:\n%s", want, data)
		}
	}
}
