package gui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/session"
	"github.com/nonex-code/hufu-ssh/internal/ai"
)

func TestAISessionStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	now := time.Now().UTC().Truncate(time.Second)

	f := &aiSessionFile{
		ID:      "s1",
		Title:   "检查磁盘",
		Updated: now,
		Messages: []aiStoredMessage{
			{Role: "user", Text: "检查磁盘"},
			{Role: "ai", Parts: []aiStoredPart{{
				Kind:   "tools",
				Tools:  []aiStoredTool{{ID: "c1", Name: "ssh_exec", Status: "done", Result: "ok"}},
				Events: []aiPanelEvent{{Kind: "notice", Text: "done"}},
			}}},
		},
		Transcript: []*model.Message{
			model.NewUserMessage("检查磁盘"),
			{Role: model.RoleAssistant, Content: "完成"},
		},
		Compaction: &session.Compaction{Summary: "earlier rounds", FirstKept: 1},
	}
	if err := st.Save(f); err != nil {
		t.Fatalf("Save: %v", err)
	}

	list, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != "s1" || list[0].Title != "检查磁盘" || list[0].Messages != 2 {
		t.Fatalf("List = %+v", list)
	}

	got, err := st.Load("s1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Title != "检查磁盘" || len(got.Messages) != 2 || len(got.Transcript) != 2 {
		t.Fatalf("Load = %+v", got)
	}
	if got.Messages[1].Parts[0].Tools[0].Name != "ssh_exec" ||
		got.Messages[1].Parts[0].Events[0].Text != "done" {
		t.Fatalf("stored part = %+v", got.Messages[1].Parts[0])
	}
	if got.Transcript[1].Content != "完成" {
		t.Fatalf("transcript = %+v", got.Transcript)
	}
	if got.Compaction == nil || got.Compaction.Summary != "earlier rounds" || got.Compaction.FirstKept != 1 {
		t.Fatalf("compaction = %+v", got.Compaction)
	}
}

func TestAISessionStoreRecoversMissingIndex(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	f := &aiSessionFile{ID: "s1", Title: "One", Updated: time.Now(), Messages: []aiStoredMessage{{Role: "user", Text: "hi"}}}
	if err := st.Save(f); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "index.json")); err != nil {
		t.Fatal(err)
	}
	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "One" {
		t.Fatalf("recovered list = %+v", list)
	}
}

func TestAISessionNewAndRestore(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	saved := &aiSessionFile{
		ID:      "s1",
		Title:   "Saved chat",
		Updated: time.Now(),
		Messages: []aiStoredMessage{
			{Role: "user", Text: "hello"},
			{Role: "ai", Parts: []aiStoredPart{{Kind: "text", Text: "world"}}},
		},
		Transcript: []*model.Message{model.NewUserMessage("hello"), {Role: model.RoleAssistant, Content: "world"}},
		Compaction: &session.Compaction{Summary: "earlier rounds", FirstKept: 1},
	}
	if err := st.Save(saved); err != nil {
		t.Fatal(err)
	}

	a := readyApp()
	a.aiStore = st
	a.aiPanel.messages = []aiPanelMsg{{role: "user", text: "unsaved"}}
	a.aiPanel.sessionID = "old"
	a.aiPanel.sessionTitle = "Old"
	a.aiPanel.transcript = []*model.Message{model.NewUserMessage("old")}
	a.aiPanel.compaction = &session.Compaction{Summary: "old rounds", FirstKept: 1}

	a.newAISession()
	if len(a.aiPanel.messages) != 0 || a.aiPanel.sessionID != "" || len(a.aiPanel.transcript) != 0 {
		t.Fatalf("new session did not clear: messages=%d id=%q transcript=%d", len(a.aiPanel.messages), a.aiPanel.sessionID, len(a.aiPanel.transcript))
	}
	if a.aiPanel.compaction != nil {
		t.Fatalf("new session kept compaction = %+v", a.aiPanel.compaction)
	}

	a.restoreAISession("s1")
	if a.aiPanel.sessionID != "s1" || a.aiPanel.sessionTitle != "Saved chat" {
		t.Fatalf("restored metadata: id=%q title=%q", a.aiPanel.sessionID, a.aiPanel.sessionTitle)
	}
	if len(a.aiPanel.messages) != 2 || a.aiPanel.messages[1].parts[0].text != "world" {
		t.Fatalf("restored messages = %+v", a.aiPanel.messages)
	}
	if len(a.aiPanel.transcript) != 2 {
		t.Fatalf("restored transcript = %+v", a.aiPanel.transcript)
	}
	if a.aiPanel.compaction == nil || a.aiPanel.compaction.Summary != "earlier rounds" {
		t.Fatalf("restored compaction = %+v", a.aiPanel.compaction)
	}
}

func TestAIHistoryTabListsSavedSessions(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	if err := st.Save(&aiSessionFile{
		ID: "s1", Title: "Saved chat", Updated: time.Now(),
		Messages: []aiStoredMessage{{Role: "user", Text: "hello"}},
	}); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	a.aiPanel.open = true
	a.aiPanel.tab = "history"
	a.aiEng = &ai.Engine{}
	a.aiStore = st
	tt := ui.NewTester(a.view, 1200, 700)
	for _, want := range []string{"会话历史", "Saved chat", "恢复"} {
		if !tt.HasText(want) {
			t.Fatalf("history tab missing %q: %v", want, tt.Texts())
		}
	}
	// The panel starts at 840; a centered row would put the title far right.
	title, ok := tt.Find("Saved chat")
	if !ok || title.X > 900 {
		t.Fatalf("history title is not left aligned: %+v", title)
	}
}

func TestAICommandsTabIsSeparateFromHistory(t *testing.T) {
	a := readyApp()
	a.aiPanel.open = true
	a.aiEng = &ai.Engine{}
	a.aiPanel.tab = "commands"
	a.aiPanel.messages = []aiPanelMsg{{role: "ai", done: true, parts: []aiPanelPart{{
		kind:  "tools",
		tools: []aiToolCard{{name: "ssh_exec", args: `{"host":"dev"}`, status: "done", duration: "12ms"}},
	}}}}
	tt := ui.NewTester(a.view, 1200, 700)
	if !tt.HasText("ssh_exec") || !tt.HasText("当前会话的命令") {
		t.Fatalf("commands tab missing command: %v", tt.Texts())
	}
	if tt.HasText("会话历史") {
		t.Fatalf("commands tab must not show the conversation list: %v", tt.Texts())
	}
}

func TestAISessionStoreDelete(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	for _, id := range []string{"s1", "s2", "s3"} {
		if err := st.Save(&aiSessionFile{
			ID: id, Title: id, Messages: []aiStoredMessage{{Role: "user", Text: "hi"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Delete("s2"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID == "s2" || list[1].ID == "s2" {
		t.Fatalf("after delete: %+v", list)
	}
	if _, err := st.Load("s2"); !os.IsNotExist(err) {
		t.Fatalf("deleted file load err = %v, want not exist", err)
	}
	if err := st.Delete("s1", "s3"); err != nil {
		t.Fatal(err)
	}
	list, err = st.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("after batch delete: %+v, err=%v", list, err)
	}
}

func TestDeleteAISessionsClearsCurrentChat(t *testing.T) {
	dir := t.TempDir()
	st := newAISessionStore(dir)
	for _, id := range []string{"s1", "s2"} {
		if err := st.Save(&aiSessionFile{
			ID: id, Title: id, Messages: []aiStoredMessage{{Role: "user", Text: "hi"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	a := readyApp()
	a.aiStore = st
	a.aiPanel.sessionsLoaded = true
	a.refreshAISessions()
	a.aiPanel.sessionID = "s1"
	a.aiPanel.sessionTitle = "s1"
	a.aiPanel.messages = []aiPanelMsg{{role: "user", text: "hi", done: true}}
	a.aiPanel.transcript = []*model.Message{model.NewUserMessage("hi")}
	a.aiPanel.selecting = true
	a.aiPanel.selected = map[string]bool{"s1": true, "s2": true}

	a.deleteAISessions([]string{"s1", "s2"})
	if len(a.aiPanel.messages) != 0 || a.aiPanel.sessionID != "" || len(a.aiPanel.transcript) != 0 {
		t.Fatalf("current chat not cleared: messages=%d id=%q transcript=%d",
			len(a.aiPanel.messages), a.aiPanel.sessionID, len(a.aiPanel.transcript))
	}
	if len(a.aiPanel.sessions) != 0 || a.aiPanel.selecting {
		t.Fatalf("history not refreshed: sessions=%d selecting=%v", len(a.aiPanel.sessions), a.aiPanel.selecting)
	}
	if list, err := st.List(); err != nil || len(list) != 0 {
		t.Fatalf("store after delete: %+v, err=%v", list, err)
	}
}

func TestAIHistorySelectionMode(t *testing.T) {
	st := newAISessionStore(t.TempDir())
	if err := st.Save(&aiSessionFile{
		ID: "s1", Title: "Saved chat", Messages: []aiStoredMessage{{Role: "user", Text: "hi"}},
	}); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	a.aiPanel.open = true
	a.aiPanel.tab = "history"
	a.aiEng = &ai.Engine{}
	a.aiStore = st
	tt := ui.NewTester(a.view, 1200, 700)

	if err := tt.Click("选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已选择 0 个") {
		t.Fatalf("selection mode did not start: %v", tt.Texts())
	}
	if err := tt.Click("Saved chat"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已选择 1 个") || !tt.HasText("删除所选") {
		t.Fatalf("row did not select: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("已选择 0 个") {
		t.Fatalf("cancel did not leave selection mode: %v", tt.Texts())
	}
}
