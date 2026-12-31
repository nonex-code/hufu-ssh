package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiHostApp is the server manager on a real (temp) vault whose prod host
// carries the given per-host AI switches, with the listed HostInfo the daemon
// reports for it (the effective values).
func aiHostApp(t *testing.T, edit func(h *config.Host), info proto.HostInfo) (*App, *agent.Agent) {
	t.Helper()
	a, ag := confirmAgentApp(t, func(cfg *config.Config) error {
		h := &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		if edit != nil {
			edit(h)
		}
		cfg.Hosts["prod"] = h
		return nil
	})
	a.setHosts([]proto.HostInfo{info})
	return a, ag
}

// wideServersApp selects the host in the wide manager's right-hand pane.
func wideServersApp(t *testing.T, a *App, w, h int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.serversView, w, h)
	tt.Frame()
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("select the prod row: %v", err)
	}
	tt.Frame()
	return tt
}

// TestServerAIPanelInTheDetailPane: the wide manager's right column carries
// the host's AI section — the two switches, the confirmation window showing
// the effective minutes, and the badges that make a host stand out.
func TestServerAIPanelInTheDetailPane(t *testing.T) {
	a, ag := aiHostApp(t, func(h *config.Host) { h.AIConfirm = true },
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key",
			AIConfirm: true, AIConfirmWindow: 900})
	tt := wideServersApp(t, a, 1200, 900)

	for _, want := range []string{"允许 AI 操作", "AI 连接时需要确认", "确认空窗期（分钟）", "保存"} {
		serversPaneRightOf(t, tt, 1200, want)
	}
	// The box shows the effective window (900 s = 15 minutes) and the hint
	// says what an expired window means.
	if got := a.aiHostForm().window; got != "15" {
		t.Fatalf("the window box shows %q, want the effective 15 minutes", got)
	}
	if !tt.HasText("到期后 AI 下一次请求会重新确认") {
		t.Fatalf("the window hint does not say what expiry means: %v", tt.Texts())
	}
	// 需确认 on, AI allowed: one mark, not the other.
	if _, ok := tt.Find("需确认"); !ok {
		t.Fatalf("a host that needs confirmation carries no 需确认 mark: %v", tt.Texts())
	}
	if tt.HasText("AI 不可见") {
		t.Fatalf("an allowed host is marked as hidden from AI: %v", tt.Texts())
	}

	// 「允许 AI 操作」off writes Host.AI = "deny" and the host is marked.
	if err := tt.Click("允许 AI 操作"); err != nil {
		t.Fatalf("uncheck 允许 AI 操作: %v", err)
	}
	waitGone(t, "Host.AI = deny", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && h.AI == config.HostAIDeny
	})
	waitGone(t, "the AI 不可见 mark", func() bool {
		tt.Frame()
		return tt.HasText("AI 不可见")
	})

	// Back on: the switch stores "" (the default, which is allow).
	tt.Frame()
	if err := tt.Click("允许 AI 操作"); err != nil {
		t.Fatalf("re-check 允许 AI 操作: %v", err)
	}
	waitGone(t, "Host.AI back to the default", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && h.AI == ""
	})

	// 「AI 连接时需要确认」off writes Host.AIConfirm = false.
	tt.Frame()
	if err := tt.Click("AI 连接时需要确认"); err != nil {
		t.Fatalf("uncheck AI 连接时需要确认: %v", err)
	}
	waitGone(t, "Host.AIConfirm = false", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && !h.AIConfirm
	})
}

// TestServerAIWindowSavesMinutes: the minutes box writes Host.AIConfirmWindow
// (seconds inside), an empty box goes back to inheriting the global default
// (0), and a number the config would refuse is stopped on the page.
func TestServerAIWindowSavesMinutes(t *testing.T) {
	a, ag := aiHostApp(t, func(h *config.Host) { h.AIConfirm = true },
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key",
			AIConfirm: true, AIConfirmWindow: 900})
	tt := wideServersApp(t, a, 1200, 900)

	a.aiHostForm().window = "30"
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	waitGone(t, "a 30 minute window", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && time.Duration(h.AIConfirmWindow) == 30*time.Minute
	})

	// 留空 = 继承全局默认, stored as 0.
	tt.Frame()
	a.aiHostForm().window = ""
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存 (empty): %v", err)
	}
	waitGone(t, "the window back to the global default", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && h.AIConfirmWindow == 0
	})

	// A box that is not a number, and one outside (0, 24h], are refused on the
	// page: the vault is not touched.
	for _, tc := range []struct{ text, want string }{
		{"abc", "空窗期要写整数分钟"},
		{"0", "空窗期需大于 0 且不超过 1440 分钟"},
		{"2000", "空窗期需大于 0 且不超过 1440 分钟"},
	} {
		tt.Frame()
		a.aiHostForm().window = tc.text
		tt.Frame()
		if err := tt.Click("保存"); err != nil {
			t.Fatalf("click 保存 (%q): %v", tc.text, err)
		}
		tt.Frame()
		if !tt.HasText(tc.want) {
			t.Fatalf("%q: the page does not say %q: %v", tc.text, tc.want, tt.Texts())
		}
		if h := ag.Config().Hosts["prod"]; h.AIConfirmWindow != 0 {
			t.Fatalf("%q was written to the config: %v", tc.text, h.AIConfirmWindow)
		}
	}
}

// TestServerAIWindowNeedsConfirmOn: with 「AI 连接时需要确认」off the window box
// and 保存 do nothing — no window applies to a host that never asks.
func TestServerAIWindowNeedsConfirmOn(t *testing.T) {
	a, ag := aiHostApp(t, nil, proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22",
		Auth: "key", AIConfirm: false, AIConfirmWindow: 900})
	tt := wideServersApp(t, a, 1200, 900)
	a.aiHostForm().window = "45"
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	tt.Frame()
	time.Sleep(150 * time.Millisecond)
	if h := ag.Config().Hosts["prod"]; h.AIConfirmWindow != 0 {
		t.Fatalf("the window was written while 需要确认 is off: %v", h.AIConfirmWindow)
	}
}

// TestServerAIPanelInTheNarrowRow: a narrow window keeps one list; the open row
// panel carries the same two switches and the same window box, under the row's
// own key prefix.
func TestServerAIPanelInTheNarrowRow(t *testing.T) {
	a, ag := aiHostApp(t, func(h *config.Host) { h.AIConfirm = true },
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key",
			AIConfirm: true, AIConfirmWindow: 900})
	tt := ui.NewTester(a.serversView, 900, 800)
	tt.Frame()
	openRowInTable(t, tt, "prod")
	for _, want := range []string{"允许 AI 操作", "AI 连接时需要确认", "确认空窗期（分钟）", "保存"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the narrow row panel misses %q: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("需确认"); !ok {
		t.Fatalf("the narrow row carries no 需确认 mark: %v", tt.Texts())
	}

	if err := tt.Click("允许 AI 操作"); err != nil {
		t.Fatalf("uncheck 允许 AI 操作: %v", err)
	}
	waitGone(t, "Host.AI = deny from the narrow row", func() bool {
		h := ag.Config().Hosts["prod"]
		return h != nil && h.AI == config.HostAIDeny
	})
	waitGone(t, "the AI 不可见 mark in the narrow row", func() bool {
		tt.Frame()
		return tt.HasText("AI 不可见")
	})
}

// TestServerAIEnglishHasNoChinese: the AI section is translated like the rest
// of the window.
func TestServerAIEnglishHasNoChinese(t *testing.T) {
	a, _ := aiHostApp(t, func(h *config.Host) { h.AIConfirm = true },
		proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key",
			AIConfirm: true, AIConfirmWindow: 900})
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	setLanguage("en")
	tt := wideServersApp(t, a, 1200, 900)
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English AI section leaked Chinese: %q", text)
		}
	}
	for _, want := range []string{"Allow AI operations", "Confirm AI connections", "Confirmation window (minutes)", "Save"} {
		if !tt.HasText(want) {
			t.Errorf("the English AI section is missing %q: %v", want, tt.Texts())
		}
	}
}

// aiHostAgent builds a window with one tab on prod and a temp-vault agent whose
// prod host carries the given AI switches, for the two terminal tools that
// never reach the daemon.
func aiHostAgent(t *testing.T, edit func(h *config.Host)) (*App, *fakeShell) {
	t.Helper()
	a, _, sh, _, _ := newAITerminalApp(t)
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		h := &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		if edit != nil {
			edit(h)
		}
		cfg.Hosts["prod"] = h
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	attachTestServer(t, a, ep)
	return a, sh
}

// TestTerminalToolsRefuseAHostAIHidden: terminal_fill and terminal_exec write
// into a live shell and so never reach the daemon's gate; a host with
// 「允许 AI 操作」off is refused here, in the daemon's own words, and not a byte
// reaches the shell.
func TestTerminalToolsRefuseAHostAIHidden(t *testing.T) {
	resetAIHostLeases()
	t.Cleanup(resetAIHostLeases)
	a, sh := aiHostAgent(t, func(h *config.Host) { h.AI = config.HostAIDeny })
	a.aiTermMode = aiTerminalExecute
	asked := 0
	a.approveTerminal = func(string, string) bool { asked++; return true }

	const refused = "AI 不允许操作主机 prod（服务器管理里「允许 AI 操作」已关闭）"
	if _, err := a.aiTerminalFill("ls"); err == nil || !strings.Contains(err.Error(), refused) {
		t.Fatalf("terminal_fill error = %v, want %q", err, refused)
	}
	if _, err := a.aiTerminalExec(context.Background(), "ls", time.Second); err == nil || !strings.Contains(err.Error(), refused) {
		t.Fatalf("terminal_exec error = %v, want %q", err, refused)
	}
	if asked != 0 {
		t.Fatalf("the exec approval was asked %d times for a host the AI may not touch", asked)
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("bytes reached a denied host's shell: %q", got)
	}
}

// TestTerminalToolsAskOncePerConfirmWindow: 「AI 连接时需要确认」asks a human
// before the first write, sends once allowed, does not ask again inside the
// window, and asks again after it expires.
func TestTerminalToolsAskOncePerConfirmWindow(t *testing.T) {
	resetAIHostLeases()
	t.Cleanup(resetAIHostLeases)
	a, sh := aiHostAgent(t, func(h *config.Host) {
		h.AIConfirm = true
		h.AIConfirmWindow = config.Duration(time.Minute)
	})
	asked := 0
	allow := false
	old := confirmTerminalHost
	confirmTerminalHost = func(_ *App, host, window string) bool {
		if host != "prod" || window != "1 分钟" {
			t.Errorf("the prompt named %q / %q, want prod / 1 分钟", host, window)
		}
		asked++
		return allow
	}
	t.Cleanup(func() { confirmTerminalHost = old })

	if _, err := a.aiTerminalFill("ls"); err == nil || !strings.Contains(err.Error(), "用户 denied：AI 连接需要确认") {
		t.Fatalf("a denied confirmation must refuse the write, got %v", err)
	}
	if asked != 1 {
		t.Fatalf("asked %d times, want 1", asked)
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("a denied write reached the shell: %q", got)
	}

	allow = true
	if _, err := a.aiTerminalFill("ls -la"); err != nil {
		t.Fatalf("fill after the human said yes: %v", err)
	}
	if asked != 2 {
		t.Fatalf("asked %d times, want 2", asked)
	}
	if _, err := a.aiTerminalFill("pwd"); err != nil {
		t.Fatalf("fill inside the open window: %v", err)
	}
	if asked != 2 {
		t.Fatalf("an open lease asked again: %d prompts", asked)
	}

	// The window runs out: the next request asks a human once more.
	aiHostLeaseOpen("prod", time.Now().Add(-time.Second))
	allow = false
	if _, err := a.aiTerminalFill("id"); err == nil || !strings.Contains(err.Error(), "用户 denied：AI 连接需要确认") {
		t.Fatalf("an expired window must ask again, got %v", err)
	}
	if asked != 3 {
		t.Fatalf("asked %d times after the window expired, want 3", asked)
	}
}
