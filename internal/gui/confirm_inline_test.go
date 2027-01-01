package gui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// #513: a destructive action asks once more in place — the confirmation strip
// is drawn where the button was pressed (the row's panel, the form, the pane's
// toolbar), not in a window of its own: the first click arms it, 确认 runs the
// action, 取消 folds it again and nothing happens.

// confirmAgentApp is the window on a real (temp) vault, so a delete that goes
// through UpdateConfig really changes the stored configuration.
func confirmAgentApp(t *testing.T, edit func(cfg *config.Config) error) *App {
	t.Helper()
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(edit); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()
	return a
}

// waitGone polls until cond holds: the delete runs in a goroutine.
func waitGone(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestServerRowDeleteAsksInPlace: 删除 in the row's panel asks in that panel.
func TestServerRowDeleteAsksInPlace(t *testing.T) {
	a := confirmAgentApp(t, func(cfg *config.Config) error {
		cfg.Hosts["prod"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	})
	a.hosts = []proto.HostInfo{{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key"}}
	tt := ui.NewTester(a.serversView, 900, 700)
	tt.Frame()

	openRowInTable(t, tt, "prod")
	btn := mustFind(t, tt, "删除 prod")
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod: %v", err)
	}
	tt.Frame()
	const ask = "将执行：删除连接 prod"
	strip := mustFind(t, tt, ask)
	if strip.Y <= btn.Y {
		t.Errorf("the confirmation (y=%.0f) is not under the button that asked (y=%.0f)", strip.Y, btn.Y)
	}
	if a.hostsUI.delAlias != "prod" {
		t.Fatalf("delAlias = %q, want prod armed", a.hostsUI.delAlias)
	}
	if _, ok := a.ag.Config().Hosts["prod"]; !ok {
		t.Fatal("删除 deleted the host before 确认")
	}
	if a.confirmWin != nil || a.confirmReq != nil {
		t.Fatalf("a confirmation window was opened: %v %v", a.confirmWin, a.confirmReq)
	}

	// 取消 folds it and keeps the host.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || a.hostsUI.delAlias != "" {
		t.Fatalf("取消 left the confirmation armed: %q %v", a.hostsUI.delAlias, tt.Texts())
	}
	if _, ok := a.ag.Config().Hosts["prod"]; !ok {
		t.Fatal("取消 deleted the host")
	}

	// 删除 then 确认删除 removes it.
	if err := tt.Click("删除 prod"); err != nil {
		t.Fatalf("click 删除 prod again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	waitGone(t, "the host to go", func() bool {
		_, ok := a.ag.Config().Hosts["prod"]
		return !ok
	})
}

// TestGroupDissolveAsksInPlace: 解散分组 in the group header's panel asks there.
func TestGroupDissolveAsksInPlace(t *testing.T) {
	a := confirmAgentApp(t, func(cfg *config.Config) error {
		cfg.Defaults.Groups = []string{"生产"}
		cfg.Hosts["prod"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy", Group: "生产",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	})
	a.hosts = []proto.HostInfo{{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key", Group: "生产"}}
	tt := ui.NewTester(a.serversView, 900, 700)
	tt.Frame()

	if err := tt.Click("生产"); err != nil {
		t.Fatalf("open the group panel: %v", err)
	}
	tt.Frame()
	btn := mustFind(t, tt, "解散分组 生产")
	if err := tt.Click("解散分组 生产"); err != nil {
		t.Fatalf("click 解散分组: %v", err)
	}
	tt.Frame()
	const ask = "将执行：解散分组 生产"
	strip := mustFind(t, tt, ask)
	if strip.Y <= btn.Y {
		t.Errorf("the confirmation (y=%.0f) is not under the group's buttons (y=%.0f)", strip.Y, btn.Y)
	}
	if a.hostsUI.delGroup != "生产" {
		t.Fatalf("delGroup = %q, want 生产 armed", a.hostsUI.delGroup)
	}
	if got := a.ag.Config().Defaults.Groups; len(got) != 1 || got[0] != "生产" {
		t.Fatalf("解散分组 dropped the group before 确认: %v", got)
	}

	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || a.hostsUI.delGroup != "" {
		t.Fatalf("取消 left the confirmation armed: %q", a.hostsUI.delGroup)
	}

	if err := tt.Click("解散分组 生产"); err != nil {
		t.Fatalf("click 解散分组 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认解散"); err != nil {
		t.Fatalf("click 确认解散: %v", err)
	}
	waitGone(t, "the group to go", func() bool {
		return len(a.ag.Config().Defaults.Groups) == 0
	})
}

// TestGroupFoldDropsItsArmedConfirm: folding the group takes the armed 解散分组
// with it, as folding a row does (#513 review).
func TestGroupFoldDropsItsArmedConfirm(t *testing.T) {
	a := readyApp(proto.HostInfo{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key", Group: "生产"})
	tt := ui.NewTester(a.serversView, 900, 700)
	tt.Frame()
	if err := tt.Click("生产"); err != nil {
		t.Fatalf("open the group panel: %v", err)
	}
	tt.Frame()
	if err := tt.Click("解散分组 生产"); err != nil {
		t.Fatalf("click 解散分组: %v", err)
	}
	tt.Frame()
	if a.hostsUI.delGroup != "生产" {
		t.Fatalf("delGroup = %q, want 生产 armed", a.hostsUI.delGroup)
	}
	if err := tt.Click("折叠或展开分组 生产"); err != nil {
		t.Fatalf("fold the group: %v", err)
	}
	tt.Frame()
	if a.hostsUI.delGroup != "" {
		t.Fatalf("folding the group left delGroup = %q armed", a.hostsUI.delGroup)
	}
	if _, ok := tt.Find("将执行：解散分组 生产"); ok {
		t.Fatalf("the confirmation survived the fold: %v", tt.Texts())
	}
}

// TestEditorDeleteAsksInPlace: 删除连接 in the connection form asks inside the
// form, above its buttons.
func TestEditorDeleteAsksInPlace(t *testing.T) {
	a := confirmAgentApp(t, func(cfg *config.Config) error {
		cfg.Hosts["prod"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	})
	a.openEditor("prod")
	tt := ui.NewTester(a.editorView, 720, 900)
	tt.Frame()

	btn := mustFind(t, tt, "删除连接")
	if err := tt.Click("删除连接"); err != nil {
		t.Fatalf("click 删除连接: %v", err)
	}
	tt.Frame()
	const ask = "将执行：删除连接 prod"
	strip := mustFind(t, tt, ask)
	if strip.Y >= btn.Y {
		t.Errorf("the confirmation (y=%.0f) is not above the form's buttons (y=%.0f)", strip.Y, btn.Y)
	}
	if _, ok := a.ag.Config().Hosts["prod"]; !ok {
		t.Fatal("删除连接 deleted the host before 确认")
	}

	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || a.draft.delAsk {
		t.Fatalf("取消 left the confirmation armed: %v", a.draft.delAsk)
	}
	if _, ok := a.ag.Config().Hosts["prod"]; !ok {
		t.Fatal("取消 deleted the host")
	}

	if err := tt.Click("删除连接"); err != nil {
		t.Fatalf("click 删除连接 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	waitGone(t, "the host to go", func() bool {
		_, ok := a.ag.Config().Hosts["prod"]
		return !ok
	})
}

// aiHistoryApp is the AI panel on its history tab with two saved conversations.
func aiHistoryApp(t *testing.T) (*App, *aiSessionStore) {
	t.Helper()
	st := newAISessionStore(t.TempDir())
	// s1 is the newer conversation, so it is the first row the list draws.
	for i, id := range []string{"s1", "s2"} {
		if err := st.Save(&aiSessionFile{
			ID: id, Title: "Chat " + id, Updated: time.Now().Add(-time.Duration(i) * time.Hour),
			Messages: []aiStoredMessage{{Role: "user", Text: "hi"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	a := readyApp()
	a.aiPanel.open = true
	a.aiPanel.tab = "history"
	a.aiEng = &ai.Engine{}
	a.aiStore = st
	return a, st
}

// TestAISessionDeleteAsksInPlace: 删除会话 asks under that very row, and
// 删除所选 asks under the selection row — both in the history list, not in a
// window.
func TestAISessionDeleteAsksInPlace(t *testing.T) {
	a, st := aiHistoryApp(t)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	row := mustFind(t, tt, "Chat s1")
	// The row's delete button: the first 删除会话 belongs to s1.
	if err := tt.Click("删除会话"); err != nil {
		t.Fatalf("click 删除会话: %v", err)
	}
	tt.Frame()
	if a.aiPanel.delAsk != "s1" {
		t.Fatalf("delAsk = %q, want s1 armed", a.aiPanel.delAsk)
	}
	const ask = "将执行：删除会话「Chat s1」"
	strip := mustFind(t, tt, ask)
	if strip.Y <= row.Y {
		t.Errorf("the confirmation (y=%.0f) is not under its row (y=%.0f)", strip.Y, row.Y)
	}
	if list, _ := st.List(); len(list) != 2 {
		t.Fatalf("删除会话 deleted before 确认: %d sessions left", len(list))
	}

	// 取消 folds it and keeps the conversation.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || a.aiPanel.delAsk != "" {
		t.Fatalf("取消 left the confirmation armed: %q", a.aiPanel.delAsk)
	}
	if list, _ := st.List(); len(list) != 2 {
		t.Fatalf("取消 deleted the conversation: %d sessions left", len(list))
	}

	// 删除会话 then 确认删除 removes that one conversation.
	if err := tt.Click("删除会话"); err != nil {
		t.Fatalf("click 删除会话 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	tt.Frame()
	if list, _ := st.List(); len(list) != 1 || list[0].ID != "s2" {
		t.Fatalf("after 确认删除: %+v", list)
	}

	// The bulk delete asks under the selection row.
	a.aiPanel.selecting = true
	a.aiPanel.selected = map[string]bool{"s2": true}
	tt.Frame()
	if err := tt.Click("删除所选"); err != nil {
		t.Fatalf("click 删除所选: %v", err)
	}
	tt.Frame()
	if a.aiPanel.delAskBulk != true {
		t.Fatal("删除所选 did not arm its confirmation")
	}
	const bulkAsk = "将执行：删除选中的 1 个会话"
	bulk := mustFind(t, tt, bulkAsk)
	sel := mustFind(t, tt, "已选择 1 个")
	if bulk.Y <= sel.Y {
		t.Errorf("the bulk confirmation (y=%.0f) is not under the selection row (y=%.0f)", bulk.Y, sel.Y)
	}
	if list, _ := st.List(); len(list) != 1 {
		t.Fatalf("删除所选 deleted before 确认: %d sessions left", len(list))
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除 (bulk): %v", err)
	}
	tt.Frame()
	if list, _ := st.List(); len(list) != 0 {
		t.Fatalf("after 确认删除 (bulk): %+v", list)
	}
}

// TestFilePaneDeleteAsksInPlace: 删除 in a pane's toolbar asks under that
// toolbar, and 确认 deletes the local files it named.
func TestFilePaneDeleteAsksInPlace(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := filesApp()
	fp := &a.tabs[0].filesPane
	fp.local.root, fp.local.addr = dir, dir
	fp.local.children = map[string][]agent.FileEntry{
		dir: {{Name: "victim.txt", Path: victim, Size: 1}},
	}
	fp.local.expanded = map[string]bool{dir: true}
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	// Tick the row, then press 删除 in the pane's toolbar.
	if err := tt.Click("victim.txt"); err != nil {
		t.Fatalf("click victim.txt: %v", err)
	}
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !fp.local.delAsk {
		t.Fatal("删除 did not arm its confirmation")
	}
	ask := "将执行：删除 " + victim
	mustFind(t, tt, ask)
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("删除 deleted the file before 确认: %v", err)
	}

	// 取消 folds it and keeps the file.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(ask); ok || fp.local.delAsk {
		t.Fatalf("取消 left the confirmation armed: %v", fp.local.delAsk)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("取消 deleted the file: %v", err)
	}

	// A new selection (Ctrl+A) drops the armed confirmation: 确认 would otherwise
	// delete a set the human never saw confirmed (#513 review).
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 (arm again): %v", err)
	}
	tt.Frame()
	if !fp.local.delAsk {
		t.Fatal("删除 did not arm its confirmation")
	}
	a.selectAllIn(a.tabs[0], sideLocal)
	if fp.local.delAsk {
		t.Fatalf("selecting everything left the confirmation armed: %v", fp.local.delAsk)
	}

	// 删除 then 确认删除 removes it.
	if err := tt.Click("victim.txt"); err != nil {
		t.Fatalf("click victim.txt again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	waitGone(t, "the file to go", func() bool {
		_, err := os.Stat(victim)
		return os.IsNotExist(err)
	})
}
