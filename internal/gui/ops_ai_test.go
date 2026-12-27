package gui

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// setParticipation sets the global AI participation for one test and resets it
// to the default when the test ends.
func setParticipation(t *testing.T, mode string) {
	t.Helper()
	if err := opstools.SetAIParticipation(mode); err != nil {
		t.Fatalf("SetAIParticipation(%q): %v", mode, err)
	}
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
}

// The AI badge of a script card and the detail panel is the script's own
// declaration (for a runbook: the declaration fused with its steps') resolved
// against the global AI participation; nothing about the run logic changes.
func TestOpsSceneAIMark(t *testing.T) {
	setParticipation(t, "")
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "pack-deny.json"), `{
  "schema": 1, "id": "pack-deny", "ai": "deny",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "pack-ask.json"), `{
  "schema": 1, "id": "pack-ask", "ai": "ask",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "pack-allow.json"), `{
  "schema": 1, "id": "pack-allow", "ai": "allow",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "pack-none.json"), `{
  "schema": 1, "id": "pack-none",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	// A runbook declaring no ai at the top but deny on one step is deny.
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "runbooks", "flow-stepdeny.json"), `{
  "schema": 1, "id": "flow-stepdeny",
  "steps": [{"facts": ["os"]}, {"facts": ["pkg"], "ai": "deny"}]
}`)

	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.openOps()

	byID := map[string]opsScene{}
	for _, sc := range a.ops.scripts {
		byID[sc.id] = sc
	}
	// Global default is ask: an undeclared script shows 需人确认, declarations win.
	want := map[string]string{
		"pack-deny":       checks.AIModeDeny,
		"pack-ask":        checks.AIModeAsk,
		"pack-allow":      checks.AIModeAllow,
		"pack-none":       checks.AIModeAsk,
		"flow-stepdeny":   checks.AIModeDeny,
		"ssh-baseline":    checks.AIModeAsk,
		"openssh-upgrade": checks.AIModeAsk,
	}
	for id, mode := range want {
		sc, ok := byID[id]
		if !ok {
			t.Fatalf("script %q is missing: %+v", id, a.ops.scripts)
		}
		if sc.ai != mode {
			t.Errorf("script %q ai = %q, want %q", id, sc.ai, mode)
		}
	}

	// Global allow: an undeclared script becomes AI 可执行, declarations stay.
	setParticipation(t, "allow")
	a.opsReloadScenesIfLoaded()
	for _, sc := range a.ops.scripts {
		byID[sc.id] = sc
	}
	if byID["pack-none"].ai != checks.AIModeAllow || byID["pack-ask"].ai != checks.AIModeAsk ||
		byID["pack-deny"].ai != checks.AIModeDeny {
		t.Fatalf("after global allow: none=%q ask=%q deny=%q",
			byID["pack-none"].ai, byID["pack-ask"].ai, byID["pack-deny"].ai)
	}

	// The labels (zh and en).
	cases := []struct{ mode, zh, en string }{
		{checks.AIModeAllow, "AI 可执行", "AI can run"},
		{checks.AIModeAsk, "需人确认", "Needs human confirmation"},
		{checks.AIModeDeny, "仅人处理", "Human only"},
	}
	for _, c := range cases {
		if got := opsSceneAILabel(c.mode); got != c.zh {
			t.Errorf("opsSceneAILabel(%q) = %q, want %q", c.mode, got, c.zh)
		}
		setLanguage("en")
		got := tr(opsSceneAILabel(c.mode))
		setLanguage("zh")
		if got != c.en {
			t.Errorf("English label for %q = %q, want %q", c.mode, got, c.en)
		}
	}

	// The library cards and the picker both render the badges.
	setLanguage("zh")
	tt := ui.NewTester(a.opsWindowView, 1200, 1600)
	tt.Frame()
	for _, label := range []string{"AI 可执行", "需人确认", "仅人处理"} {
		if !tt.HasText(label) {
			t.Fatalf("the script cards show no %q badge: %v", label, tt.Texts())
		}
	}
	// The session's 脚本 pane picker shows them too.
	a.showScript(tb)
	st := tb.scriptPane.state()
	st.load()
	st.pickOpen = true
	pt := ui.NewTester(scriptViewer(a, tb), 1200, 1800)
	pt.Frame()
	for _, label := range []string{"AI 可执行", "需人确认", "仅人处理"} {
		if !pt.HasText(label) {
			t.Fatalf("the script picker shows no %q badge: %v", label, pt.Texts())
		}
	}
}

// The AI settings page offers the global participation selector, stores the
// choice in the vault config (ai.policy.participation), and the shared ops
// gate reads the same value right away.
func TestAISettingsParticipationPersists(t *testing.T) {
	setParticipation(t, "")
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()
	a.settingsTab = "ai"

	tt := ui.NewTester(a.settingsView, 840, 2000)
	tt.Frame()
	if !tt.HasText("AI 参与程度") || !tt.HasText("ask 只规划") || !tt.HasText("allow 可执行") || !tt.HasText("deny 仅人处理") {
		t.Fatalf("the AI settings page has no participation selector: %v", tt.Texts())
	}
	if got := ag.Config().AI.Policy.Participation; got != "ask" {
		t.Fatalf("default participation = %q, want ask", got)
	}
	if got := opstools.AIParticipation(); got != "ask" {
		t.Fatalf("gate default = %q, want ask", got)
	}

	if err := tt.Click("allow 可执行"); err != nil {
		t.Fatalf("click allow: %v", err)
	}
	if got := ag.Config().AI.Policy.Participation; got != "allow" {
		t.Fatalf("stored participation = %q, want allow", got)
	}
	if got := opstools.AIParticipation(); got != "allow" {
		t.Fatalf("gate participation = %q, want allow", got)
	}

	// A second agent opening the same vault reads the stored value: it
	// reached the vault, not just the running config.
	ag2 := openTestAgent(t, dir, testEndpoint(t))
	if got := ag2.Config().AI.Policy.Participation; got != "allow" {
		t.Fatalf("vault holds participation %q, want allow", got)
	}

	// Switching to deny is reflected at once too.
	tt.Frame()
	if err := tt.Click("deny 仅人处理"); err != nil {
		t.Fatalf("click deny: %v", err)
	}
	if got := ag.Config().AI.Policy.Participation; got != "deny" {
		t.Fatalf("stored participation = %q, want deny", got)
	}
	if got := opstools.AIParticipation(); got != "deny" {
		t.Fatalf("gate participation = %q, want deny", got)
	}
}

// The MCP config the window copies carries HUFU_AI_PARTICIPATION so the
// spawned `hufu-ssh mcp` process (which never opens the vault) runs with the
// configured global participation; with the vault locked it gets the default
// ask rather than an elevated value.
func TestMCPSnippetCarriesParticipation(t *testing.T) {
	setParticipation(t, "")
	a := readyApp()
	if got := a.mcpParticipation(); got != config.AIParticipationAsk {
		t.Fatalf("locked mcpParticipation = %q, want ask", got)
	}
	s := a.mcpSnippet()
	if !strings.Contains(s, `"HUFU_AI_PARTICIPATION": "ask"`) {
		t.Fatalf("locked snippet does not carry the default ask: %s", s)
	}

	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.AI.Policy.Participation = config.AIParticipationAllow
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.ag = ag
	s = a.mcpSnippet()
	if !strings.Contains(s, `"HUFU_AI_PARTICIPATION": "allow"`) {
		t.Fatalf("snippet does not carry the configured participation: %s", s)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		t.Fatalf("snippet is not valid JSON: %v (%s)", err, s)
	}
	ssh, ok := doc.MCPServers["ssh"]
	if !ok || len(ssh.Args) != 1 || ssh.Args[0] != "mcp" || ssh.Env["HUFU_AI_PARTICIPATION"] != "allow" {
		t.Fatalf("snippet server = %+v", ssh)
	}
}
