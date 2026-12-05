package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func TestLoadMemoryMissingAndDisabled(t *testing.T) {
	cfg := config.AIConfig{Memory: config.AIMemory{Enabled: true, Path: filepath.Join(t.TempDir(), "missing.md")}}
	if got, err := LoadMemory(cfg); err != nil || got != "" {
		t.Fatalf("missing memory = %q, %v", got, err)
	}
	cfg.Memory.Enabled = false
	if got, err := LoadMemory(cfg); err != nil || got != "" {
		t.Fatalf("disabled memory = %q, %v", got, err)
	}
}

func TestLoadMemoryTruncatesLinesAndBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.md")
	var b strings.Builder
	for i := 0; i < 250; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMemory(config.AIConfig{Memory: config.AIMemory{Enabled: true, Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "\n") < 200 || !strings.Contains(got, "记忆已截断") {
		t.Fatalf("memory was not truncated: %d bytes", len(got))
	}
}

func TestMemoryPromptEmpty(t *testing.T) {
	if MemoryPrompt("  ") != "" {
		t.Fatal("empty memory must not add a heading")
	}
	if got := MemoryPrompt("a"); !strings.Contains(got, "## 长期记忆") || !strings.Contains(got, "a") {
		t.Fatalf("prompt = %q", got)
	}
}
