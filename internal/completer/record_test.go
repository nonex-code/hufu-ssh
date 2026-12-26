package completer

import "testing"

// isClientForTest is the client-command test the window passes in: the
// registered client-side commands are xup and xdn.
func isClientForTest(word string) bool { return word == "xup" || word == "xdn" }

// TestNormKey is the rule table of plan §2.6 / acceptance §6 #4.
func TestNormKey(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"ls -la", "ls"},
		{"kubectl get pods -n x", "kubectl get"},
		{"FOO=1 ls -l", "ls"},
		{"sudo systemctl restart x", "systemctl restart"},
		{"vim a.txt", "vim a.txt"},
		{"a | b", ""},
		{"a && b", ""},
		{"a; b", ""},
		{"ls > out.txt", ""},
		{"echo 'unfinished", ""},
		{"xup a", ""},
		{"xdn b", ""},
		{"", ""},
		{"   ", ""},
		{"env FOO=1 sudo kubectl get pods", "kubectl get"},
		{"nohup tail -f /var/log/syslog", "tail"},
		{"FOO=1 sudo ls -l", "ls"},
	}
	for _, tt := range cases {
		if got := normKey(tt.line, isClientForTest); got != tt.want {
			t.Errorf("normKey(%q) = %q, want %q", tt.line, got, tt.want)
		}
	}
}

// TestNormKeyWithoutClientCommands: without a registry every plain line keys
// as a command, which is what the store does on its own.
func TestNormKeyWithoutClientCommands(t *testing.T) {
	if got := normKey("xup a", nil); got != "xup a" {
		t.Fatalf("normKey(xup a, nil) = %q, want %q", got, "xup a")
	}
	// The exported wrapper is the same function.
	if got := NormKey("kubectl get pods -n x", nil); got != "kubectl get" {
		t.Fatalf("NormKey = %q, want %q", got, "kubectl get")
	}
}

func TestIsEnvAssign(t *testing.T) {
	for _, w := range []string{"FOO=1", "a=b", "_x= ", "PATH=/usr/bin"} {
		if !isEnvAssign(w) {
			t.Errorf("isEnvAssign(%q) = false, want true", w)
		}
	}
	for _, w := range []string{"=1", "ls", "1A=x", "a-b=1", "a.b=1"} {
		if isEnvAssign(w) {
			t.Errorf("isEnvAssign(%q) = true, want false", w)
		}
	}
}
