package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// settingsAgentApp opens the settings page of one section on a real (temp)
// vault, so the config the page edits is the one the page reads back.
func settingsAgentApp(t *testing.T, tab string, edit func(cfg *config.Config) error) (*App, *agent.Agent) {
	t.Helper()
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(edit); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	attachTestServer(t, a, ep)
	a.settingsTab = tab
	return a, ag
}

// #507 P1-2⑦: 测试连接 said what it found in a line at the top of the MCP
// settings page, away from the button — and away from the card it was about.
// The answer now lands inside that server's own card.
func TestMCPSettingsTestAnswerLandsInItsCard(t *testing.T) {
	a, ag := settingsAgentApp(t, "mcp", func(cfg *config.Config) error {
		cfg.MCP.Servers = []config.MCPServer{{
			Name: "alpha", Enabled: true, Transport: "stdio", Command: "npx",
			Timeout: config.Duration(30 * time.Second),
		}}
		return nil
	})
	tt := ui.NewTester(a.settingsView, 900, 1200)
	tt.Frame()

	// The answer 测试连接 records is drawn by the card of that server.
	a.mcpTestAnswer("alpha", 4)
	tt.Frame()
	const note = "alpha：4 个工具"
	if !tt.HasText(note) {
		t.Fatalf("the 测试连接 answer is not on screen: %v", tt.Texts())
	}
	noteRect := mustFind(t, tt, note)
	btn := mustFind(t, tt, "测试连接")
	perm := mustFind(t, tt, "工具权限")
	if noteRect.Y <= btn.Y {
		t.Errorf("the answer (y=%.0f) is not under the 测试连接 button (y=%.0f)", noteRect.Y, btn.Y)
	}
	if noteRect.Y >= perm.Y {
		t.Errorf("the answer (y=%.0f) is not inside the server card, it is below the next section (y=%.0f)",
			noteRect.Y, perm.Y)
	}

	// An answer for another server is not this card's: with two servers the
	// answer names the one it belongs to and only that card draws it.
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.MCP.Servers = append(cfg.MCP.Servers, config.MCPServer{
			Name: "beta", Enabled: true, Transport: "stdio", Command: "npx",
			Timeout: config.Duration(30 * time.Second),
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The embedded test agent publishes no config topic event (only the serve
	// form does), so the window rereads the catalogue itself.
	a.refreshCatalogue()
	a.mcpTestAnswer("beta", 2)
	tt.Frame()
	if tt.HasText(note) {
		t.Fatalf("the old answer stayed on screen: %v", tt.Texts())
	}
	const betaNote = "beta：2 个工具"
	betaRect := mustFind(t, tt, betaNote)
	perm = mustFind(t, tt, "工具权限")
	if betaRect.Y >= perm.Y {
		t.Errorf("the second server's answer (y=%.0f) is outside the server cards (y=%.0f)",
			betaRect.Y, perm.Y)
	}
}

// #510 P2-4: ✕ dropped an MCP server on one press. It now asks once more in
// the card of that server, and 取消 leaves the configuration as it was.
func TestMCPSettingsDeleteAsksOnceMore(t *testing.T) {
	a, ag := settingsAgentApp(t, "mcp", func(cfg *config.Config) error {
		cfg.MCP.Servers = []config.MCPServer{{
			Name: "alpha", Enabled: true, Transport: "stdio", Command: "npx",
			Timeout: config.Duration(30 * time.Second),
		}}
		return nil
	})
	tt := ui.NewTester(a.settingsView, 900, 1200)
	tt.Frame()
	names := func() []string {
		var out []string
		for _, s := range ag.Config().MCP.Servers {
			out = append(out, s.Name)
		}
		return out
	}

	if err := tt.Click("✕"); err != nil {
		t.Fatalf("click ✕: %v", err)
	}
	tt.Frame()
	if got := names(); len(got) != 1 {
		t.Fatalf("✕ dropped the server without asking: %v", got)
	}
	const ask = "确认删除 MCP 服务器 alpha？"
	if !tt.HasText(ask) {
		t.Fatalf("the second confirmation is missing: %v", tt.Texts())
	}
	askRect := mustFind(t, tt, ask)
	perm := mustFind(t, tt, "工具权限")
	if askRect.Y >= perm.Y {
		t.Errorf("the confirmation (y=%.0f) is not inside the server cards (y=%.0f)", askRect.Y, perm.Y)
	}

	// 取消 drops the confirmation and keeps the server.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if got := names(); len(got) != 1 {
		t.Fatalf("取消 dropped the server anyway: %v", got)
	}
	if tt.HasText(ask) {
		t.Fatalf("取消 left the confirmation on screen: %v", tt.Texts())
	}

	// A second ✕ and its 确认删除 remove it.
	if err := tt.Click("✕"); err != nil {
		t.Fatalf("click ✕ again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	tt.Frame()
	if got := names(); len(got) != 0 {
		t.Fatalf("确认删除 left the server in the config: %v", got)
	}
}

// #510 P2-4: ✕ dropped an AI model on one press. It now asks once more inside
// the model's own card, and 取消 leaves the model list alone.
func TestAIModelDeleteAsksOnceMore(t *testing.T) {
	a, ag := settingsAgentApp(t, "ai", func(cfg *config.Config) error {
		cfg.AI.Models = []config.AIModel{{ID: "m1"}, {ID: "m2"}}
		cfg.AI.ActiveModel = "m1"
		return nil
	})
	tt := ui.NewTester(a.settingsView, 900, 2000)
	tt.Frame()
	ids := func() []string {
		var out []string
		for _, m := range ag.Config().AI.Models {
			out = append(out, m.ID)
		}
		return out
	}

	if err := tt.Click("✕"); err != nil {
		t.Fatalf("click ✕: %v", err)
	}
	tt.Frame()
	if got := ids(); len(got) != 2 {
		t.Fatalf("✕ dropped a model without asking: %v", got)
	}
	const ask = "确认删除模型 m1？"
	if !tt.HasText(ask) {
		t.Fatalf("the second confirmation is missing: %v", tt.Texts())
	}
	askRect := mustFind(t, tt, ask)
	section := mustFind(t, tt, "模型管理")
	temp := mustFind(t, tt, "Temp")
	if askRect.Y <= section.Y || askRect.Y >= temp.Y {
		t.Errorf("the confirmation (y=%.0f) is not inside the model's card (y=%.0f..%.0f)",
			askRect.Y, section.Y, temp.Y)
	}

	// 取消 keeps the model.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if got := ids(); len(got) != 2 {
		t.Fatalf("取消 dropped the model anyway: %v", got)
	}
	if tt.HasText(ask) {
		t.Fatalf("取消 left the confirmation on screen: %v", tt.Texts())
	}

	// 确认删除 removes it and hands the active role to the remaining model.
	if err := tt.Click("✕"); err != nil {
		t.Fatalf("click ✕ again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	tt.Frame()
	if got := ids(); len(got) != 1 || got[0] != "m2" {
		t.Fatalf("models after 确认删除 = %v, want m2 only", got)
	}
	if got := ag.Config().AI.ActiveModel; got != "m2" {
		t.Fatalf("active model = %q, want m2", got)
	}
}
