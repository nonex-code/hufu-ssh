package gui

import (
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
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

// aiContextApp is a window whose active tab has a terminal with the given
// output, and AI settings handed in directly: a headless window has no agent
// to read them from.
func aiContextApp(t *testing.T, feed string) *App {
	t.Helper()
	term := newTestTerminal(t)
	if feed != "" {
		term.Feed([]byte(feed))
	}
	tb := &terminalTab{id: 1, host: "prod", term: term}
	a := readyApp(demoHosts...)
	a.aiEng = &ai.Engine{}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	cfg := &config.AIConfig{Context: config.AIContext{
		IncludeServerInfo:   true,
		IncludeRecentOutput: true,
		IncludeHealth:       true,
		RecentLines:         20,
	}}
	a.aiConfigFn = func() (*config.AIConfig, []string, bool) { return cfg, nil, true }
	return a
}

// TestAIContextHasTerminalState: the model is told what the terminal is doing
// right now — busy or not, how big, the last line on it — and that the
// alternate screen cannot be asked about.
func TestAIContextHasTerminalState(t *testing.T) {
	a := aiContextApp(t, "user@h:~$ ")
	got := a.aiContextText()
	for _, want := range []string{
		"## 当前终端状态",
		"busy: no",
		"size: 80x24",
		"screen_tail: user@h:~$",
		"alt_screen: unknown",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("context is missing %q:\n%s", want, got)
		}
	}
}

// TestAIContextCwdUnknownWhenNoOSC7: cwd comes from OSC 7 and most shells do not
// report it. An unknown cwd says so; it is never guessed.
func TestAIContextCwdUnknownWhenNoOSC7(t *testing.T) {
	a := aiContextApp(t, "user@h:~$ ls\n")
	got := a.aiContextText()
	if !strings.Contains(got, "cwd: (unknown") {
		t.Fatalf("no cwd line said to be unknown:\n%s", got)
	}
	if strings.Contains(got, "cwd: /") {
		t.Fatalf("a cwd was invented: %s", got)
	}
	// A shell that does report OSC 7 still gets its real directory.
	b := aiContextApp(t, "\x1b]7;file://host/srv/app\x07user@h:/srv/app$ ")
	if got := b.aiContextText(); !strings.Contains(got, "cwd: /srv/app") {
		t.Fatalf("the reported cwd was dropped:\n%s", got)
	}
}

// TestAIContextBudgetDropsLowPriority: with every block near its share, the
// lowest-priority block (the health summary) is dropped whole and the loss is
// marked, the result stays inside the budget, and the secrets are still
// scrubbed.
func TestAIContextBudgetDropsLowPriority(t *testing.T) {
	a := aiContextApp(t, "")
	tb := a.tabs[0]
	// Blow up the host block with notes, the output block with 20 KB of text.
	var out strings.Builder
	for i := 0; i < 200; i++ {
		out.WriteString(strings.Repeat("x", 100) + "\r\n")
	}
	tb.term.Feed([]byte(out.String()))
	tb.health = &proto.HealthSnapshot{Host: "prod", Reason: strings.Repeat("r", 3000), Status: "warn"}
	demo := demoHosts[0]
	demo.Notes = "hunter2 " + strings.Repeat("n", 4096)
	a.hosts = []proto.HostInfo{demo}
	a.aiConfigFn = func() (*config.AIConfig, []string, bool) {
		return &config.AIConfig{Context: config.AIContext{
			IncludeServerInfo:   true,
			IncludeRecentOutput: true,
			IncludeHealth:       true,
			RecentLines:         500,
		}}, []string{"hunter2"}, true
	}

	got := a.aiContextText()
	if !strings.Contains(got, "## 活跃主机") {
		t.Fatalf("the highest-priority block was dropped:\n%s", got)
	}
	if strings.Contains(got, "## 健康摘要") {
		t.Fatalf("the lowest-priority block survived a blown budget: %d bytes", len(got))
	}
	if len(got) > ai.MaxContextBytes-2048 {
		t.Fatalf("context = %d bytes, over MaxContextBytes-2048", len(got))
	}
	if !strings.HasSuffix(got, "低优先级上下文已省略）") {
		t.Fatalf("the drop was not marked: %q", got[len(got)-60:])
	}
	if strings.Contains(got, "hunter2") {
		t.Fatal("a secret survived the redaction")
	}
}
