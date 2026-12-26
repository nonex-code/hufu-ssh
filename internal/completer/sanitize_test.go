package completer

import (
	"strings"
	"testing"
)

// TestSanitizeMasksCredentialShapes is acceptance §6 #7's "token=xxx -> ***".
func TestSanitizeMasksCredentialShapes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"curl https://x?token=abc123", "curl https://x?token=***"},
		{"export API_KEY=abc123", "export API_KEY=***"},
		{"mysql --password=password123", "mysql --password=***"},
		{"curl -H 'Authorization: Bearer eyJabcdefgh12345' https://x", "curl -H 'Authorization: Bearer ***' https://x"},
		{"aws s3 ls --key-id AKIAABCDEFGHIJKLMNOP", "aws s3 ls --key-id AKIA****************"},
		{"aws_secret_access_key=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "aws_secret_access_key=***"},
		{"ls -la /etc", "ls -la /etc"},
	}
	for _, tt := range cases {
		if got := Sanitize(tt.in, nil, true); got != tt.want {
			t.Errorf("Sanitize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestSanitizeMasksLiteralSecrets: the vault's literal secrets are masked
// whatever the pattern setting is, the same way the daemon does it.
func TestSanitizeMasksLiteralSecrets(t *testing.T) {
	secrets := []string{"hunter2", "correct horse", "", "hunter2"}
	in := "mysql -phunter2 --pw='correct horse' ls"
	for _, patterns := range []bool{true, false} {
		got := Sanitize(in, secrets, patterns)
		if strings.Contains(got, "hunter2") || strings.Contains(got, "correct horse") {
			t.Errorf("patterns=%v: secret survived: %q", patterns, got)
		}
		if !strings.Contains(got, "***") {
			t.Errorf("patterns=%v: no mask in %q", patterns, got)
		}
	}
}

// TestSanitizePatternsCanBeTurnedOff: prefs.sanitize=false keeps a key=value
// line as typed while literal secrets still go.
func TestSanitizePatternsCanBeTurnedOff(t *testing.T) {
	in := "curl --token abc123"
	if got := Sanitize(in, nil, false); got != in {
		t.Fatalf("patterns off changed the line: %q", got)
	}
	if got := Sanitize("", nil, true); got != "" {
		t.Fatalf("empty line changed: %q", got)
	}
}
