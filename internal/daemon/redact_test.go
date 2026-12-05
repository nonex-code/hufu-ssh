package daemon

import (
	"strings"
	"testing"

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

func protoResponseForRedaction() (r proto.Response) {
	r.Stdout = "hunter2"
	r.Stderr = "hunter2"
	r.Local = "/tmp/hunter2"
	r.Remote = "/srv/hunter2"
	r.Error = &proto.Error{Message: "hunter2"}
	return r
}
