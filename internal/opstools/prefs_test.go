package opstools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/completer"
)

// isolateLocalHome points HOME, USERPROFILE and HUFU_VAULT into a throw-away
// directory so every file these ops touch (complete/, ai-sessions/, gui.json)
// lands there.
func isolateLocalHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HUFU_VAULT", filepath.Join(dir, "vault"))
	return dir
}

// The completer operations write the same store the window's 命令补全 page
// uses: abbreviations, the recording switches and one host's history.
func TestCompleterOps(t *testing.T) {
	dir := isolateLocalHome(t)
	installParticipation(t, "ask")
	ctx := context.Background()
	d := Deps{}

	// Dry run: plan only, nothing written.
	v := writeValue(t, WriteOp(ctx, d, "completer_abbr_add", json.RawMessage(`{"key":"kl","value":"kubectl logs"}`)))
	if v["dry_run"] != true || v["key"] != "kl" {
		t.Fatalf("dry completer_abbr_add = %v", v)
	}
	storeDir := filepath.Join(dir, ".hufu-ssh", "complete")
	if _, err := os.Stat(filepath.Join(storeDir, "prefs.json")); !os.IsNotExist(err) {
		t.Fatalf("a dry run wrote prefs.json")
	}
	// A key with a space is refused before the gate.
	if res := WriteOp(ctx, d, "completer_abbr_add", json.RawMessage(`{"key":"a b","value":"x"}`)); !res.IsError {
		t.Fatal("abbreviation key with a space was accepted")
	}
	// ask refuses the real write.
	if res := WriteOp(ctx, d, "completer_abbr_add",
		json.RawMessage(`{"key":"kl","value":"kubectl logs","confirm":true,"dry_run":false}`)); !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}

	// allow writes the row into the store the window reads.
	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "completer_abbr_add",
		json.RawMessage(`{"key":"kl","value":"kubectl logs","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false || v["replaced"] != false {
		t.Fatalf("real completer_abbr_add = %v", v)
	}
	st, err := completer.Open(storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	abbrs := st.Abbr()
	if len(abbrs) != 1 || abbrs[0].K != "kl" || abbrs[0].V != "kubectl logs" {
		t.Fatalf("abbr table = %+v", abbrs)
	}
	// Adding the same key again replaces the value instead of duplicating it.
	v = writeValue(t, WriteOp(ctx, d, "completer_abbr_add",
		json.RawMessage(`{"key":"kl","value":"kubectl logs -f","confirm":true,"dry_run":false}`)))
	if v["replaced"] != true {
		t.Fatalf("second add = %v, want replaced", v)
	}
	st2, _ := completer.Open(storeDir)
	if abbrs := st2.Abbr(); len(abbrs) != 1 || abbrs[0].V != "kubectl logs -f" {
		t.Fatalf("abbr table after replace = %+v", abbrs)
	}
	// Delete removes it; deleting an unknown key is an error.
	v = writeValue(t, WriteOp(ctx, d, "completer_abbr_delete",
		json.RawMessage(`{"key":"kl","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false {
		t.Fatalf("real completer_abbr_delete = %v", v)
	}
	if res := WriteOp(ctx, d, "completer_abbr_delete", json.RawMessage(`{"key":"kl"}`)); !res.IsError {
		t.Fatal("deleting a missing abbreviation was accepted")
	}

	// completer_prefs flips the switches and validates the retention range.
	if res := WriteOp(ctx, d, "completer_prefs", json.RawMessage(`{"retention_days":0}`)); !res.IsError {
		t.Fatal("retention_days out of range was accepted")
	}
	v = writeValue(t, WriteOp(ctx, d, "completer_prefs",
		json.RawMessage(`{"paused":true,"retention_days":14,"confirm":true,"dry_run":false}`)))
	if v["paused"] != true || v["retention_days"] != 14 {
		t.Fatalf("completer_prefs = %v", v)
	}
	st3, _ := completer.Open(storeDir)
	p := st3.Prefs()
	if !p.Paused || p.RetentionDays != 14 || !p.Sanitize {
		t.Fatalf("prefs = %+v (sanitize must stay on: it was not given)", p)
	}

	// completer_clear_host: the dry run counts what is there, the real call
	// empties that host's history only.
	histDir := filepath.Join(storeDir, "history")
	if err := os.MkdirAll(histDir, 0o700); err != nil {
		t.Fatal(err)
	}
	histPath := completerHistoryPath(storeDir, "prod")
	if err := os.WriteFile(histPath, []byte("{\"id\":\"a\"}\n{\"id\":\"b\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v = writeValue(t, WriteOp(ctx, d, "completer_clear_host", json.RawMessage(`{"host":"prod"}`)))
	if v["dry_run"] != true || v["records"] != 2 {
		t.Fatalf("dry completer_clear_host = %v", v)
	}
	if b, _ := os.ReadFile(histPath); len(b) == 0 {
		t.Fatal("a dry clear_host emptied the file")
	}
	v = writeValue(t, WriteOp(ctx, d, "completer_clear_host",
		json.RawMessage(`{"host":"prod","confirm":true,"dry_run":false}`)))
	if v["cleared"] != true {
		t.Fatalf("real completer_clear_host = %v", v)
	}
	if b, _ := os.ReadFile(histPath); len(strings.TrimSpace(string(b))) != 0 {
		t.Fatalf("clear_host left data: %q", string(b))
	}

	// deny refuses even a dry run.
	installParticipation(t, "deny")
	if res := WriteOp(ctx, d, "completer_prefs", json.RawMessage(`{"paused":false}`)); !res.IsError || !strings.Contains(res.ErrText, "deny") {
		t.Fatalf("deny refusal = %+v", res)
	}

	// Every completer_* description tells the caller that an open page in the
	// window may write its in-memory copy back over this change.
	for _, op := range []string{"completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host"} {
		desc, _, ok := WriteSpec(op)
		if !ok || !strings.Contains(desc, "写回") || !strings.Contains(desc, "覆盖") {
			t.Errorf("%s description does not warn about the open window writing prefs.json back: %s", op, desc)
		}
	}
}

// The settings whitelist reads and writes only theme / terminal_theme /
// language of gui.json, keeps every other key, and refuses anything outside
// the three lists (ai.* and mcp.* are not reachable from here at all).
func TestSettingsWhitelistOps(t *testing.T) {
	dir := isolateLocalHome(t)
	installParticipation(t, "ask")
	ctx := context.Background()
	d := Deps{}

	guiPath := filepath.Join(dir, "gui.json")
	if err := os.WriteFile(guiPath, []byte(`{"width":1400,"height":900,"recent":[{"alias":"prod"}],"theme":"dark","language":"zh"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	v := writeValue(t, WriteOp(ctx, d, "settings_get", json.RawMessage(`{}`)))
	if v["theme"] != "dark" || v["appearance"] != "dark" || v["terminal_theme"] != "window" || v["language"] != "zh" {
		t.Fatalf("settings_get = %v", v)
	}

	// Off-whitelist values are refused before the gate.
	for _, bad := range []string{
		`{"theme":"neon"}`,
		`{"terminal_theme":"dracula"}`,
		`{"language":"fr"}`,
		`{}`,
	} {
		if res := WriteOp(ctx, d, "settings_set", json.RawMessage(bad)); !res.IsError {
			t.Errorf("bad settings accepted: %s", bad)
		}
	}

	// Dry run: plan only, gui.json untouched.
	v = writeValue(t, WriteOp(ctx, d, "settings_set", json.RawMessage(`{"theme":"mint","language":"en"}`)))
	if v["dry_run"] != true || v["theme"] != "mint" {
		t.Fatalf("dry settings_set = %v", v)
	}
	if b, _ := os.ReadFile(guiPath); !strings.Contains(string(b), `"theme":"dark"`) {
		t.Fatalf("a dry settings_set wrote gui.json: %s", b)
	}
	// ask refuses the real write.
	if res := WriteOp(ctx, d, "settings_set",
		json.RawMessage(`{"theme":"mint","confirm":true,"dry_run":false}`)); !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}

	// allow writes: the three keys change, everything else survives.
	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "settings_set",
		json.RawMessage(`{"theme":"mint","terminal_theme":"solarized","language":"en","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false || v["theme"] != "mint" || v["terminal_theme"] != "solarized" || v["language"] != "en" {
		t.Fatalf("real settings_set = %v", v)
	}
	raw, err := os.ReadFile(guiPath)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("gui.json is not JSON after the write: %v", err)
	}
	if got["theme"] != "mint" || got["appearance"] != "light" || got["terminal_theme"] != "solarized" || got["language"] != "en" {
		t.Fatalf("written settings = %v", got)
	}
	if got["width"] != float64(1400) || got["height"] != float64(900) {
		t.Fatalf("untouched keys were lost: %v", got)
	}
	if rec, _ := got["recent"].([]any); len(rec) != 1 {
		t.Fatalf("recent connections were lost: %v", got["recent"])
	}
	if _, ok := got["ai"]; ok {
		t.Fatalf("settings_set wrote an ai key: %v", got)
	}

	// A dark theme derives appearance=dark.
	v = writeValue(t, WriteOp(ctx, d, "settings_set",
		json.RawMessage(`{"theme":"night","confirm":true,"dry_run":false}`)))
	if v["theme"] != "night" {
		t.Fatalf("theme night = %v", v)
	}
	raw, _ = os.ReadFile(guiPath)
	got = map[string]any{}
	_ = json.Unmarshal(raw, &got)
	if got["appearance"] != "dark" {
		t.Fatalf("appearance for night = %v, want dark", got["appearance"])
	}
}

// The AI panel's saved sessions: list and delete (one or many), with the
// index rewritten so the window's history page no longer shows them.
func TestAISessionOps(t *testing.T) {
	dir := isolateLocalHome(t)
	installParticipation(t, "ask")
	ctx := context.Background()
	d := Deps{}

	sessDir := filepath.Join(dir, ".hufu-ssh", "ai-sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1001", "1002", "1003"} {
		body := `{"id":"` + id + `","title":"chat ` + id + `","messages":[{"role":"user","text":"hi"}]}`
		if err := os.WriteFile(filepath.Join(sessDir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	index := `{"sessions":[{"id":"1001","title":"chat 1001","updated":"2027-01-01T10:00:00Z","messages":1},{"id":"1002","title":"chat 1002","updated":"2027-01-02T10:00:00Z","messages":1},{"id":"1003","title":"chat 1003","updated":"2027-01-01T12:00:00Z","messages":1}]}`
	if err := os.WriteFile(filepath.Join(sessDir, "index.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}

	// The list comes back newest first — the window's own history order.
	v := writeValue(t, WriteOp(ctx, d, "ai_session_list", json.RawMessage(`{}`)))
	if v["count"] != 3 {
		t.Fatalf("ai_session_list = %v", v)
	}
	sessions := v["sessions"].([]aiSessionSummary)
	if sessions[0].ID != "1002" || sessions[1].ID != "1003" || sessions[2].ID != "1001" {
		t.Fatalf("ai_session_list order = %v, want newest first (1002, 1003, 1001)", sessions)
	}

	// Bad ids are refused; deleting needs the gate.
	if res := WriteOp(ctx, d, "ai_session_delete", json.RawMessage(`{"ids":["../etc/passwd"]}`)); !res.IsError {
		t.Fatal("a path-shaped session id was accepted")
	}
	v = writeValue(t, WriteOp(ctx, d, "ai_session_delete", json.RawMessage(`{"ids":["1001","1003"]}`)))
	if v["dry_run"] != true {
		t.Fatalf("dry ai_session_delete = %v", v)
	}
	plan := v["plan"].([]string)
	if !strings.Contains(strings.Join(plan, " | "), "chat 1001") || !strings.Contains(strings.Join(plan, " | "), "chat 1003") {
		t.Fatalf("dry plan does not name the sessions: %v", plan)
	}
	if _, err := os.Stat(filepath.Join(sessDir, "1001.json")); err != nil {
		t.Fatal("a dry delete removed a session file")
	}
	if res := WriteOp(ctx, d, "ai_session_delete",
		json.RawMessage(`{"ids":["1001"],"confirm":true,"dry_run":false}`)); !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}

	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "ai_session_delete",
		json.RawMessage(`{"ids":["1001","1003"],"confirm":true,"dry_run":false}`)))
	if v["deleted"] != 2 {
		t.Fatalf("real ai_session_delete = %v", v)
	}
	for _, gone := range []string{"1001", "1003"} {
		if _, err := os.Stat(filepath.Join(sessDir, gone+".json")); !os.IsNotExist(err) {
			t.Fatalf("%s.json still exists", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(sessDir, "1002.json")); err != nil {
		t.Fatal("the kept session file was removed")
	}
	raw, err := os.ReadFile(filepath.Join(sessDir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("index.json after delete: %v", err)
	}
	if len(idx.Sessions) != 1 || idx.Sessions[0].ID != "1002" {
		t.Fatalf("index after delete = %+v", idx.Sessions)
	}
	v = writeValue(t, WriteOp(ctx, d, "ai_session_list", json.RawMessage(`{}`)))
	if v["count"] != 1 {
		t.Fatalf("ai_session_list after delete = %v", v)
	}
}
