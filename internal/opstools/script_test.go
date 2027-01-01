package opstools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

func scriptArgs(t *testing.T, m map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// The script library: list, save (dry run is a plan; only allow writes), list
// again, export, delete, and import a policy pack — all in a throw-away home.
func TestScriptLibraryOps(t *testing.T) {
	isolateHome(t)
	installParticipation(t, "ask")
	ctx := context.Background()
	d := Deps{}

	// script_list is read-only and works without any gate: the built-in
	// runbooks are there and nothing is custom yet.
	res := WriteOp(ctx, d, "script_list", json.RawMessage(`{}`))
	v := writeValue(t, res)
	if v["count"].(int) == 0 {
		t.Fatal("script_list returned nothing (the embedded runbooks should be listed)")
	}
	for _, raw := range v["scripts"].([]map[string]any) {
		if raw["custom"] == true {
			t.Fatalf("a fresh home reports a custom script: %v", raw)
		}
	}

	doc := map[string]any{
		"schema": 1, "id": "demo-flow", "title": "demo",
		"steps": []any{map[string]any{"name": "facts", "facts": []any{"os"}}},
	}

	// A dry run validates and plans, and writes nothing.
	res = WriteOp(ctx, d, "script_save", scriptArgs(t, map[string]any{
		"kind": "runbook", "document": doc,
	}))
	v = writeValue(t, res)
	if v["dry_run"] != true || v["id"] != "demo-flow" || v["action"] != "create" {
		t.Fatalf("dry script_save = %v", v)
	}
	target := filepath.Join(runbook.UserDir(), "demo-flow.json")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("a dry run wrote %s", target)
	}

	// ask refuses the real write and writes nothing.
	res = WriteOp(ctx, d, "script_save", scriptArgs(t, map[string]any{
		"kind": "runbook", "document": doc, "confirm": true, "dry_run": false,
	}))
	if !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("an ask refusal wrote %s", target)
	}

	// allow writes the custom runbook into the user directory.
	installParticipation(t, "allow")
	res = WriteOp(ctx, d, "script_save", scriptArgs(t, map[string]any{
		"kind": "runbook", "document": doc, "confirm": true, "dry_run": false,
	}))
	v = writeValue(t, res)
	if v["dry_run"] != false || v["path"] != target {
		t.Fatalf("real script_save = %v", v)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("script_save did not write %s: %v", target, err)
	}

	// script_list now reports it as a custom runbook.
	res = WriteOp(ctx, d, "script_list", json.RawMessage(`{"kind":"runbook"}`))
	v = writeValue(t, res)
	found := false
	for _, raw := range v["scripts"].([]map[string]any) {
		if raw["id"] == "demo-flow" && raw["custom"] == true {
			found = true
		}
	}
	if !found {
		t.Fatalf("script_list does not list the saved runbook: %v", v["scripts"])
	}

	// export: the dry run returns the document itself and writes no file;
	// the real run writes it under ~/.hufu-ssh/exports.
	res = WriteOp(ctx, d, "script_export", scriptArgs(t, map[string]any{"id": "demo-flow", "kind": "runbook"}))
	v = writeValue(t, res)
	if v["dry_run"] != true || v["document"] == nil {
		t.Fatalf("dry script_export = %v", v)
	}
	exportPath, _ := v["path"].(string)
	if _, err := os.Stat(exportPath); !os.IsNotExist(err) {
		t.Fatalf("a dry export wrote %s", exportPath)
	}
	res = WriteOp(ctx, d, "script_export", scriptArgs(t, map[string]any{
		"id": "demo-flow", "kind": "runbook", "confirm": true, "dry_run": false,
	}))
	v = writeValue(t, res)
	exportPath, _ = v["path"].(string)
	if b, err := os.ReadFile(exportPath); err != nil || !strings.Contains(string(b), "demo-flow") {
		t.Fatalf("export did not write the document to %s: %v", exportPath, err)
	}

	// import: a document with checks is a policy pack and lands in policies/.
	res = WriteOp(ctx, d, "script_import", scriptArgs(t, map[string]any{
		"document": map[string]any{
			"schema": 1, "id": "demo-pack",
			"checks": []any{map[string]any{"id": "c1", "path": "os.id", "op": "eq", "value": "ubuntu"}},
		},
		"confirm": true, "dry_run": false,
	}))
	v = writeValue(t, res)
	if v["kind"] != "pack" || v["id"] != "demo-pack" {
		t.Fatalf("script_import = %v", v)
	}
	packPath, _ := v["path"].(string)
	if b, err := os.ReadFile(packPath); err != nil || !strings.Contains(string(b), "demo-pack") {
		t.Fatalf("import did not write the pack to %s: %v", packPath, err)
	}

	// delete: a dry run plans, the real run removes the file.
	res = WriteOp(ctx, d, "script_delete", scriptArgs(t, map[string]any{"id": "demo-flow", "kind": "runbook"}))
	v = writeValue(t, res)
	if v["dry_run"] != true {
		t.Fatalf("dry script_delete = %v", v)
	}
	res = WriteOp(ctx, d, "script_delete", scriptArgs(t, map[string]any{
		"id": "demo-flow", "kind": "runbook", "confirm": true, "dry_run": false,
	}))
	v = writeValue(t, res)
	if v["dry_run"] != false {
		t.Fatalf("real script_delete = %v", v)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("script_delete left %s behind", target)
	}

	// A built-in runbook can never be deleted: opening one by id is refused.
	if entries := runbook.List(); len(entries) > 0 {
		res = WriteOp(ctx, d, "script_delete", scriptArgs(t, map[string]any{
			"id": entries[0].ID, "kind": "runbook", "confirm": true, "dry_run": false,
		}))
		if res.IsError == false {
			// The embedded runbook may share its id with a user file created in
			// this test; with a clean home there is none, so the refusal must
			// come.
			t.Fatalf("deleting the built-in runbook %q was accepted", entries[0].ID)
		}
	}
}

// An invalid runbook document is refused before anything is written, and a
// read-only list is not gated.
func TestScriptSaveValidatesBeforeWriting(t *testing.T) {
	isolateHome(t)
	installParticipation(t, "allow")
	ctx := context.Background()

	res := WriteOp(ctx, Deps{}, "script_save", scriptArgs(t, map[string]any{
		"kind":     "runbook",
		"document": map[string]any{"schema": 1, "id": "bad", "steps": []any{}},
		"confirm":  true, "dry_run": false,
	}))
	if !res.IsError || !strings.Contains(res.ErrText, "no steps") {
		t.Fatalf("invalid runbook = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(runbook.UserDir(), "bad.json")); !os.IsNotExist(err) {
		t.Fatal("an invalid runbook was written")
	}

	// deny refuses even the dry run of a script write.
	installParticipation(t, "deny")
	res = WriteOp(ctx, Deps{}, "script_save", scriptArgs(t, map[string]any{
		"kind": "runbook", "document": map[string]any{"schema": 1, "id": "x", "steps": []any{map[string]any{"facts": []any{"os"}}}},
	}))
	if !res.IsError || !strings.Contains(res.ErrText, "deny") {
		t.Fatalf("deny refusal = %+v", res)
	}
}
