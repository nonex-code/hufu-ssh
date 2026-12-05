package gui

import "testing"

func TestLastTerminalLines(t *testing.T) {
	got := lastTerminalLines("a\nb\nc\n", 2)
	if got != "b\nc" {
		t.Fatalf("last lines = %q", got)
	}
	if got := lastTerminalLines("", 10); got != "" {
		t.Fatalf("empty = %q", got)
	}
}

func TestSafeExportName(t *testing.T) {
	if got := safeExportName("prod 巡检/2026"); got == "" || got == "prod 巡检/2026" {
		t.Fatalf("unsafe name = %q", got)
	}
}

func TestRedactSecrets(t *testing.T) {
	got := redactSecrets("token=hunter2 and hunter2", []string{"hunter2", ""})
	if got != "token=*** and ***" {
		t.Fatalf("redacted = %q", got)
	}
}
