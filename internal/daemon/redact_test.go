package daemon

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestRedactLiteralSecrets(t *testing.T) {
	s := &Server{secrets: []string{"hunter2", "s3cr3t"}}
	got := s.redact("password=hunter2 token=s3cr3t")
	if strings.Contains(got, "hunter2") || strings.Contains(got, "s3cr3t") {
		t.Fatalf("literal secret survived: %q", got)
	}
}

// F5.4.2: token patterns are recognised only when the operator turns them on.
func TestRedactTokenPatternsDefaultOff(t *testing.T) {
	in := "Authorization: Bearer abcdefghijklmnop AKIAABCDEFGHIJKLMNOP"
	s := &Server{}
	if got := s.redact(in); got != in {
		t.Fatalf("patterns are on by default: %q", got)
	}
	s.redactTokens = true
	got := s.redact(in)
	if strings.Contains(got, "abcdefghijklmnop") || strings.Contains(got, "AKIAABCDEFGHIJKLMNOP") {
		t.Fatalf("token survived: %q", got)
	}
	if !strings.Contains(got, "Bearer ***") || !strings.Contains(got, "AKIA****************") {
		t.Fatalf("unexpected redaction: %q", got)
	}
}

func TestRedactAWSSecretKey(t *testing.T) {
	s := &Server{redactTokens: true}
	got := s.redact("aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	if strings.Contains(got, "wJalrXUtnFEMI") {
		t.Fatalf("AWS secret survived: %q", got)
	}
	if !strings.Contains(got, "aws_secret_access_key=***") {
		t.Fatalf("unexpected redaction: %q", got)
	}
}

// F5.4.1 / F5.4.3: every field of a response that reaches the AI is scrubbed.
func TestRedactResponseCoversStreamsAndErrors(t *testing.T) {
	s := &Server{secrets: []string{"hunter2"}}
	resp := protoResponseForRedaction()
	s.redactResponse(&resp)
	for field, val := range map[string]string{
		"stdout": resp.Stdout, "stderr": resp.Stderr,
		"local": resp.Local, "remote": resp.Remote,
		"error": resp.Error.Message,
	} {
		if strings.Contains(val, "hunter2") {
			t.Fatalf("%s leaked the secret: %q", field, val)
		}
	}
}

// F5.4.1 regression: a password saved while the daemon runs used to stay out
// of the redaction set until restart. It must be scrubbed from responses,
// logs and the audit trail immediately after SetConfig.
func TestRedactTracksSecretsSavedAtRuntime(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "daemon.log")
	t.Setenv("HUFU_LOG_FILE", logPath)
	parse := func(pass string) *config.Config {
		cfg, err := config.Parse([]byte(`{"hosts": {"a": {"addr": "127.0.0.1:22", "user": "u", "auth": {"type": "password", "password": "`+pass+`"}}}}`), dir)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	s, err := New(Options{
		Config:    parse("startup-secret"),
		Logger:    log.New(io.Discard, "", 0),
		AuditPath: filepath.Join(dir, "audit.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown) // close HUFU_LOG_FILE so TempDir cleanup can remove it
	if got := s.redact("startup-secret"); strings.Contains(got, "startup-secret") {
		t.Fatalf("startup secret not redacted: %q", got)
	}

	s.SetConfig(parse("rotated-secret"))

	if got := s.redact("password=rotated-secret"); strings.Contains(got, "rotated-secret") {
		t.Fatalf("secret saved at runtime was not redacted: %q", got)
	}
	s.audit.write(auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano), Op: "exec",
		Command: "echo rotated-secret", OK: true,
	})
	data, err := os.ReadFile(s.audit.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "rotated-secret") {
		t.Fatalf("runtime secret reached the audit trail: %s", data)
	}

	s.serverLogEvent(logInfo, "daemon", "req-1", "request", "command", "echo rotated-secret")
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logged), "rotated-secret") {
		t.Fatalf("runtime secret reached the daemon log: %s", logged)
	}
	if !strings.Contains(string(logged), "***") {
		t.Fatalf("daemon log did not carry the redaction marker: %s", logged)
	}
}

func protoResponseForRedaction() (r proto.Response) {
	r.Stdout = "hunter2"
	r.Stderr = "hunter2"
	r.Local = "/tmp/hunter2"
	r.Remote = "/srv/hunter2"
	r.Error = &proto.Error{Message: "hunter2"}
	return r
}
