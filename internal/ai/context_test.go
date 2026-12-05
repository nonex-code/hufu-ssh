package ai

import (
	"strings"
	"testing"
)

func TestTruncateContextKeepsRunes(t *testing.T) {
	in := strings.Repeat("汉", 20)
	got := TruncateContext(in, 25)
	if !strings.HasSuffix(got, "上下文已截断）") {
		t.Fatalf("missing marker: %q", got)
	}
	if strings.Contains(got, "\ufffd") {
		t.Fatalf("split a rune: %q", got)
	}
}

func TestSessionTurnPromptIncludesContext(t *testing.T) {
	s := &Session{
		systemPrompt: "base",
		ctxProvider:  func() string { return "host: prod" },
	}
	got := s.turnPrompt()
	if !strings.Contains(got, "base") || !strings.Contains(got, "当前上下文") || !strings.Contains(got, "host: prod") {
		t.Fatalf("prompt = %q", got)
	}
}
