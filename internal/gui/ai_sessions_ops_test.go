package gui

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestAISessionOpStoreAndMigration: the AI panel's saved conversations live
// with the server (ai_session_*), and the local directory an older install
// wrote is imported once when the server has none yet (then renamed, so it is
// never imported twice).
func TestAISessionOpStoreAndMigration(t *testing.T) {
	// An older install's conversations on this machine.
	localDir := filepath.Join(t.TempDir(), "ai-sessions")
	local := newAISessionStore(localDir)
	now := time.Now().UTC().Truncate(time.Second)
	old := &aiSessionFile{
		ID: "s1", Title: "旧会话", Updated: now,
		Messages: []aiStoredMessage{{Role: "user", Text: "hi"}},
	}
	if err := local.Save(old); err != nil {
		t.Fatalf("seed the local store: %v", err)
	}

	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)

	store := a.newAISessionOpStore(localDir)
	if _, err := store.List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	// The local conversation was imported (ai_session_save) ...
	c, ok := f.callFor("ai_session_save")
	if !ok || c.Args["id"] != "s1" || c.Args["title"] != "旧会话" {
		t.Fatalf("the local session was not imported: %+v", c.Args)
	}
	// ... and the directory is renamed so a second start does not repeat it.
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatalf("the local directory is still there after the import: %v", err)
	}
	if _, err := os.Stat(localDir + ".imported"); err != nil {
		t.Fatalf("the import left no marker directory: %v", err)
	}

	// Save takes the conversation document itself.
	if err := store.Save(&aiSessionFile{ID: "s2", Title: "two", Updated: now}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if c, _ := f.callFor("ai_session_save"); c.Args["id"] != "s2" {
		t.Fatalf("ai_session_save args = %v", c.Args)
	}

	// Load reads one conversation back.
	got, err := store.Load("s1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.ID != "s1" || got.Title != "one" || len(got.Messages) != 1 {
		t.Fatalf("Load = %+v", got)
	}
	if c, _ := f.callFor("ai_session_read"); c.Args["id"] != "s1" {
		t.Fatalf("ai_session_read args = %v", c.Args)
	}

	// Delete is the shared write op: it wants the execution confirmed.
	if err := store.Delete("s1", "s2"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	c, ok = f.callFor("ai_session_delete")
	if !ok || c.Args["confirm"] != true || c.Args["dry_run"] != false {
		t.Fatalf("ai_session_delete args = %v", c.Args)
	}
	ids, _ := c.Args["ids"].([]any)
	if len(ids) != 2 || ids[0] != "s1" || ids[1] != "s2" {
		t.Fatalf("ai_session_delete ids = %v", c.Args["ids"])
	}
}
