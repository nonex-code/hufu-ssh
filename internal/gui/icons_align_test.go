package gui

import (
	"os"
	"strings"
	"testing"
)

// TestMenuItemIconsAreDistinct covers the icon alignment pass: the assets,
// script, completion, inbox and assistant buttons each carry a glyph that
// says what they are, a renamed assistant key leaves no old key behind, and no
// two pages share a mark (two buttons with one icon read as one button).
func TestMenuItemIconsAreDistinct(t *testing.T) {
	for _, name := range []string{"stack", "script", "keyboard", "inbox", "bot"} {
		if _, ok := iconSet[name]; !ok {
			t.Errorf("icon %q is missing from the icon set", name)
		}
	}
	if _, ok := iconSet["log"]; ok {
		t.Error(`icon "log" still exists; the robot head is "bot" now`)
	}

	want := map[string]string{
		pageSettings:  "gear",
		pageServers:   "stack",
		pageOps:       "script",
		pagePolicy:    "shield",
		pageActivity:  "audit",
		pageCompleter: "keyboard",
		pageHelp:      "help",
		pageCopilot:   "bot",
		pageServer:    "server",
		pageInbox:     "inbox",
		pageMonitor:   "gauge",
	}
	for _, id := range pageIDs {
		glyph, ok := want[id]
		if !ok {
			continue
		}
		if got := pageIcon(id); got != glyph {
			t.Errorf("pageIcon(%q) = %q, want %q", id, got, glyph)
		}
	}

	seen := map[string]string{}
	for _, id := range pageIDs {
		glyph := pageIcon(id)
		if _, ok := iconSet[glyph]; !ok {
			t.Errorf("page %q uses icon %q, which is not in the icon set", id, glyph)
		}
		if other, dup := seen[glyph]; dup {
			t.Errorf("pages %q and %q share the icon %q", other, id, glyph)
		}
		seen[glyph] = id
	}
}

// TestUpdateAndAssistantIconWiring pins the two call sites that do not go
// through pageIcon: the update banner asks for a download (an update to
// install) instead of a bare up arrow, and the script mode button on the
// session strip no longer borrows the robot head.
func TestUpdateAndAssistantIconWiring(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(raw)
	}

	views := read("views.go")
	if !strings.Contains(views, `stripButton(c, t, "update", "download"`) {
		t.Error(`the 有新版本 button must use the "download" icon`)
	}
	if strings.Contains(views, `"update", "arrow-up"`) {
		t.Error(`the 有新版本 button still uses "arrow-up"`)
	}

	aipanel := read("aipanel.go")
	if strings.Contains(aipanel, `icon("log")`) {
		t.Error(`aipanel.go still asks for icon("log")`)
	}
	if strings.Count(aipanel, `icon("bot")`) != 2 {
		t.Errorf(`aipanel.go should ask for icon("bot") twice, found %d`, strings.Count(aipanel, `icon("bot")`))
	}

	terminal := read("terminal.go")
	if strings.Contains(terminal, `"log", tr("脚本")`) {
		t.Error(`the script mode button still uses the "log" icon`)
	}
	if !strings.Contains(terminal, `modeButton(c, t, "script", tr("脚本")`) {
		t.Error(`the script mode button must use the "script" icon`)
	}
}
