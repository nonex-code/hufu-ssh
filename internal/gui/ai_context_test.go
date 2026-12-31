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

// aiContextApp is a window whose active tab has a terminal with the given
// output, and AI settings handed in directly: a headless window has no agent
// to read them from.
func aiContextApp(t *testing.T, feed string) *App {
	t.Helper()
	term := newTestTerminal(t)
	if feed != "" {
		term.Feed([]byte(feed))
	}
	tb := &terminalTab{id: 1, host: "prod", term: asTermWidget(term)}
	a := readyApp(demoHosts...)
	a.copilotOn = true
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	cfg := &config.AIConfig{Context: config.AIContext{
		IncludeServerInfo: true,
		IncludeHealth:     true,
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

// TestAIContextHasNoRecentOutputBlock: the screen's recent lines are not a
// context block any more — a turn asks terminal_exec and gets the command's
// output back instead. The terminal state block (busy / size / screen_tail /
// alt_screen), which include_server_info turns on, is still there.
func TestAIContextHasNoRecentOutputBlock(t *testing.T) {
	var feed strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&feed, "line-%03d\r\n", i)
	}
	feed.WriteString("user@h:~$ ")
	a := aiContextApp(t, feed.String())
	got := a.aiContextText()
	for _, gone := range []string{"最近终端输出", "```text"} {
		if strings.Contains(got, gone) {
			t.Fatalf("the context still carries the screen's lines (%q):\n%s", gone, got)
		}
	}
	for _, want := range []string{"## 当前终端状态", "busy: no", "size: 80x24", "screen_tail: user@h:~$"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the terminal state block lost %q:\n%s", want, got)
		}
	}
}

// TestAIContextStaysInBudgetAndScrubs: every block the window still sends is
// bounded by its own share (the host notes are cut, the health summary is cut),
// so a huge answer cannot push the context past its budget, the blocks the user
// asked for are all kept, and the secrets are scrubbed.
func TestAIContextStaysInBudgetAndScrubs(t *testing.T) {
	a := aiContextApp(t, "")
	tb := a.tabs[0]
	tb.health = &proto.HealthSnapshot{Host: "prod", Reason: strings.Repeat("r", 3000), Status: "warn"}
	demo := demoHosts[0]
	demo.Notes = "hunter2 " + strings.Repeat("n", 4096)
	a.setHosts([]proto.HostInfo{demo})
	a.aiConfigFn = func() (*config.AIConfig, []string, bool) {
		return &config.AIConfig{Context: config.AIContext{
			IncludeServerInfo: true,
			IncludeHealth:     true,
		}}, []string{"hunter2"}, true
	}

	got := a.aiContextText()
	for _, want := range []string{"## 活跃主机", "## 当前终端状态", "## 健康摘要"} {
		if !strings.Contains(got, want) {
			t.Fatalf("context is missing %q:\n%s", want, got)
		}
	}
	if len(got) > ai.MaxContextBytes-2048 {
		t.Fatalf("context = %d bytes, over MaxContextBytes-2048", len(got))
	}
	if strings.Contains(got, "hunter2") {
		t.Fatal("a secret survived the redaction")
	}
}
