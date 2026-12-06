package gui

import (
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/ai"
)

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

// newTestTerminal builds a terminal on a pipe: output goes in with Feed, as a
// program far away would write it.
func newTestTerminal(t *testing.T) *terminal.Terminal {
	t.Helper()
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	client, server := net.Pipe()
	t.Cleanup(func() { server.Close() })
	term, err := terminal.New(terminal.Options{Conn: client})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() { term.Close() })
	term.Resize(80, 24)
	return term
}

// An over-budget screen must lose its oldest lines: the newest output is what
// the model reads, and the whole block must stay a share of the context.
func TestTerminalContextBlockKeepsNewestOutput(t *testing.T) {
	term := newTestTerminal(t)
	var out strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&out, "%s-%03d\r\n", strings.Repeat("x", 200), i)
	}
	term.Feed([]byte(out.String()))
	term.Feed([]byte("\x1b[31mnewest-line\x1b[0m"))

	block := terminalContextBlock(term, 50)
	if !strings.Contains(block, "newest-line") {
		t.Fatalf("the newest output was cut: %q", block)
	}
	if !strings.Contains(block, "较早内容已截断") {
		t.Fatalf("an over-budget block was not cut: %d bytes", len(block))
	}
	if strings.Contains(block, "xxx-000") {
		t.Fatalf("the oldest output survived the cut")
	}
	if strings.ContainsRune(block, 0x1b) {
		t.Fatalf("the block carries escape sequences: %q", block)
	}
	if len(block) > ai.MaxTerminalBytes+256 {
		t.Fatalf("the block is not bounded: %d bytes", len(block))
	}
}

// A full-screen program has no scrollback to show: its screen must still reach
// the model.
func TestTerminalContextBlockShowsAlternateScreen(t *testing.T) {
	term := newTestTerminal(t)
	term.Feed([]byte("$ vim notes\r\n\x1b[?1049hALT-SCREEN-TEXT"))
	if block := terminalContextBlock(term, 50); !strings.Contains(block, "ALT-SCREEN-TEXT") {
		t.Fatalf("a full-screen program is invisible: %q", block)
	}
}

func TestTerminalContextBlockEmpty(t *testing.T) {
	term := newTestTerminal(t)
	if block := terminalContextBlock(term, 50); block != "" {
		t.Fatalf("empty terminal = %q", block)
	}
}
