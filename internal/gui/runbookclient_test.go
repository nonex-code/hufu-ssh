package gui

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// TestRunbookServerHelpers: the user runbooks are the server's documents now
// (script_list / script_show / script_save / script_delete); the embedded ones
// stay local.
func TestRunbookServerHelpers(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)

	entries, err := a.serverRunbookEntries()
	if err != nil {
		t.Fatalf("serverRunbookEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != "rb1" || entries[0].Title != "自定义" || entries[0].Steps != 2 {
		t.Fatalf("entries = %+v, want the one custom runbook", entries)
	}
	if c, _ := f.callFor("script_list"); c.Args["kind"] != "runbook" {
		t.Fatalf("script_list args = %v", c.Args)
	}

	rb, err := a.runbookDocument("rb1")
	if err != nil {
		t.Fatalf("runbookDocument: %v", err)
	}
	if rb.ID != "rb1" || len(rb.Steps) != 2 {
		t.Fatalf("document = %+v", rb)
	}
	if c, _ := f.callFor("script_show"); c.Args["id"] != "rb1" || c.Args["kind"] != "runbook" {
		t.Fatalf("script_show args = %v", c.Args)
	}

	// runbookByID: a user id comes from the server (script_show).
	if got, err := a.runbookByID("rb1"); err != nil || got.ID != "rb1" {
		t.Fatalf("runbookByID = %+v, %v", got, err)
	}

	if err := a.saveRunbook(runbook.Runbook{Schema: runbook.Schema, ID: "rb2", Title: "新", Steps: []runbook.Step{{Name: "a"}}}); err != nil {
		t.Fatalf("saveRunbook: %v", err)
	}
	c, ok := f.callFor("script_save")
	if !ok || c.Args["kind"] != "runbook" || c.Args["confirm"] != true || c.Args["dry_run"] != false {
		t.Fatalf("script_save args = %v", c.Args)
	}
	if doc, _ := c.Args["document"].(map[string]any); doc["id"] != "rb2" {
		t.Fatalf("script_save document = %v", c.Args["document"])
	}

	if err := a.deleteRunbook("rb1"); err != nil {
		t.Fatalf("deleteRunbook: %v", err)
	}
	if c, _ := f.callFor("script_delete"); c.Args["id"] != "rb1" || c.Args["kind"] != "runbook" || c.Args["confirm"] != true {
		t.Fatalf("script_delete args = %v", c.Args)
	}
}
