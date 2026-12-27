package runbook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// customRunbook is a small valid custom runbook.
func customRunbook(id, title string) Runbook {
	return Runbook{
		Schema:    1,
		ID:        id,
		Title:     title,
		OnFailure: OnFailureStop,
		Steps:     []Step{{Name: "collect", Facts: []string{"os"}}},
	}
}

// Save writes only ~/.hufu-ssh/runbooks/<id>.json, never the project
// level ./.hufu/runbooks, and leaves no temporary file behind.
func TestSaveWritesOnlyToUserDir(t *testing.T) {
	dir := chdirTemp(t)
	p, err := Save(customRunbook("my-flow", "我的流程"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, ".hufu-ssh", "runbooks", "my-flow.json")
	if p != want {
		t.Fatalf("Save path = %q, want %q", p, want)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("saved file: %v", err)
	}
	// The project level and anything outside the user directory stay empty.
	if _, err := os.Stat(filepath.Join(dir, ".hufu", "runbooks", "my-flow.json")); err == nil {
		t.Fatal("Save wrote into the project level ./.hufu/runbooks")
	}
	entries, err := os.ReadDir(UserDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "my-flow.json" {
		t.Fatalf("user runbooks dir = %v, want only my-flow.json (no temp left)", names(entries))
	}
	// LoadByName and List see it, and the entry is a user-level one.
	rb, err := LoadByName("my-flow")
	if err != nil || rb.ID != "my-flow" || rb.Title != "我的流程" {
		t.Fatalf("LoadByName = %+v err=%v", rb, err)
	}
	e, ok := findEntry("my-flow")
	if !ok {
		t.Fatal("List() misses the saved runbook")
	}
	if IsBuiltin(e) || !InUserDir(e) {
		t.Fatalf("entry = %+v: a saved runbook must be in the user dir, not built in", e)
	}
	if _, ok := findEntry("ssh-hardening"); !ok {
		t.Fatal("List() lost the embedded runbooks")
	}
	if e, _ := findEntry("ssh-hardening"); IsBuiltin(e) && e.Source != "embedded" {
		t.Fatalf("built-in entry source = %q", e.Source)
	}
}

func TestIsBuiltinAndInUserDir(t *testing.T) {
	dir := chdirTemp(t)
	if err := os.MkdirAll(filepath.Join(dir, ".hufu-ssh", "runbooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hufu-ssh", "runbooks", "mine.json"),
		[]byte(`{"schema":1,"id":"mine","steps":[{"facts":["os"]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeRunbook(t, filepath.Join(dir, ".hufu", "runbooks", "proj.json"),
		`{"schema":1,"id":"proj","steps":[{"facts":["os"]}]}`)
	builtin, ok := findEntry("ssh-hardening")
	if !ok || !IsBuiltin(builtin) || InUserDir(builtin) {
		t.Fatalf("built-in entry = %+v ok=%v", builtin, ok)
	}
	user, ok := findEntry("mine")
	if !ok || IsBuiltin(user) || !InUserDir(user) {
		t.Fatalf("user entry = %+v ok=%v", user, ok)
	}
	proj, ok := findEntry("proj")
	if !ok || IsBuiltin(proj) || InUserDir(proj) {
		t.Fatalf("project entry = %+v ok=%v (only ~/.hufu-ssh/runbooks is writable)", proj, ok)
	}
	// The zero Entry is neither.
	if IsBuiltin(Entry{}) || InUserDir(Entry{}) {
		t.Fatal("an empty entry must not look built-in or writable")
	}
}

// Save validates first. An invalid runbook writes nothing, and a bad id
// cannot escape the user directory.
func TestSaveRefusesInvalidRunbooks(t *testing.T) {
	dir := chdirTemp(t)
	cases := map[string]Runbook{
		"no-steps":      {Schema: 1, ID: "a", Steps: nil},
		"two-kinds":     {Schema: 1, ID: "b", Steps: []Step{{Facts: []string{"os"}, Check: "ssh-baseline"}}},
		"unknown-safe":  {Schema: 1, ID: "c", Steps: []Step{{Safe: "ssh_safe_nope"}}},
		"unknown-check": {Schema: 1, ID: "d", Steps: []Step{{Check: "no-such-pack"}}},
		"exec":          {Schema: 1, ID: "e", Steps: []Step{{Exec: "uptime"}}},
		"skip-if":       {Schema: 1, ID: "f", Steps: []Step{{Facts: []string{"os"}, SkipIf: "true"}}},
		"bad-onfailure": {Schema: 1, ID: "g", OnFailure: "explode", Steps: []Step{{Facts: []string{"os"}}}},
		"empty-id":      {Schema: 1, ID: " ", Steps: []Step{{Facts: []string{"os"}}}},
	}
	for name, rb := range cases {
		if _, err := Save(rb); err == nil {
			t.Fatalf("%s was saved", name)
		}
	}
	for _, bad := range []string{"../evil", `..\evil`, "a/b", "a:b", "..", "."} {
		rb := customRunbook(bad, "x")
		if _, err := Save(rb); err == nil {
			t.Fatalf("id %q was saved", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".hufu-ssh", "runbooks")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(dir, ".hufu-ssh", "runbooks"))
		if len(entries) != 0 {
			t.Fatalf("invalid saves left files: %v", names(entries))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.json")); err == nil {
		t.Fatal("a path-like id escaped the user directory")
	}
}

// editing replaces the file atomically (no temp left), and a refused
// edit leaves the previous document intact.
func TestSaveReplacesAndRefusedEditKeepsTheOldFile(t *testing.T) {
	chdirTemp(t)
	if _, err := Save(customRunbook("edit-me", "v1")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(UserDir(), "edit-me.json")
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// An invalid edit must not touch the file on disk.
	if _, err := Save(Runbook{Schema: 1, ID: "edit-me", Steps: nil}); err == nil {
		t.Fatal("invalid edit was accepted")
	}
	after, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("a refused edit changed the file:\n%s", after)
	}
	// A valid edit replaces it and leaves no temporary file.
	if _, err := Save(customRunbook("edit-me", "v2")); err != nil {
		t.Fatal(err)
	}
	rb, err := LoadByName("edit-me")
	if err != nil || rb.Title != "v2" {
		t.Fatalf("after edit: %+v err=%v", rb, err)
	}
	entries, _ := os.ReadDir(UserDir())
	if len(entries) != 1 {
		t.Fatalf("user runbooks dir = %v, want only edit-me.json", names(entries))
	}
}

// a same-id save overrides a built-in (the documented directory-first
// order) and Delete brings the built-in back; LoadByName priority is unchanged.
func TestSaveOverrideBuiltinThenDeleteRestoresIt(t *testing.T) {
	dir := chdirTemp(t)
	orig, err := LoadByName("openssh-upgrade")
	if err != nil {
		t.Fatal(err)
	}
	over := customRunbook("openssh-upgrade", "override")
	if _, err := Save(over); err != nil {
		t.Fatal(err)
	}
	got, err := LoadByName("openssh-upgrade")
	if err != nil || got.Title != "override" || len(got.Steps) != 1 {
		t.Fatalf("override = %+v err=%v", got, err)
	}
	e, ok := findEntry("openssh-upgrade")
	if !ok || IsBuiltin(e) || !InUserDir(e) {
		t.Fatalf("override entry = %+v ok=%v", e, ok)
	}
	// A project-level file with the same id still wins over the user level.
	writeRunbook(t, filepath.Join(dir, ".hufu", "runbooks", "openssh-upgrade.json"),
		`{"schema":1,"id":"openssh-upgrade","title":"project","steps":[{"facts":["os"]}]}`)
	if got, err := LoadByName("openssh-upgrade"); err != nil || got.Title != "project" {
		t.Fatalf("project level must win: %+v err=%v", got, err)
	}
	if err := os.Remove(filepath.Join(dir, ".hufu", "runbooks", "openssh-upgrade.json")); err != nil {
		t.Fatal(err)
	}
	// Deleting the user override restores the embedded runbook.
	if err := Delete("openssh-upgrade"); err != nil {
		t.Fatal(err)
	}
	back, err := LoadByName("openssh-upgrade")
	if err != nil || back.Title != orig.Title || len(back.Steps) != len(orig.Steps) {
		t.Fatalf("after delete = %+v err=%v, want the embedded %+v", back, err, orig)
	}
	if e, _ := findEntry("openssh-upgrade"); !IsBuiltin(e) {
		t.Fatalf("after delete the entry = %+v, want embedded", e)
	}
}

// Delete only ever removes a file in ~/.hufu-ssh/runbooks: a built-in
// id, a project-level runbook and path-like ids are all refused.
func TestDeleteRefusesBuiltinProjectAndBadIDs(t *testing.T) {
	dir := chdirTemp(t)
	proj := filepath.Join(dir, ".hufu", "runbooks", "proj-only.json")
	writeRunbook(t, proj, `{"schema":1,"id":"proj-only","steps":[{"facts":["os"]}]}`)
	if err := Delete("ssh-hardening"); err == nil {
		t.Fatal("a built-in runbook was deleted")
	}
	if _, err := LoadByName("ssh-hardening"); err != nil {
		t.Fatalf("built-in runbook gone: %v", err)
	}
	if err := Delete("proj-only"); err == nil {
		t.Fatal("a project-level runbook was deleted")
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("the project-level file was removed: %v", err)
	}
	for _, bad := range []string{"", "..", "../x", "a/b"} {
		if err := Delete(bad); err == nil {
			t.Fatalf("Delete(%q) was accepted", bad)
		}
	}
	if err := Delete("does-not-exist"); err == nil || !strings.Contains(err.Error(), "not a custom runbook") {
		t.Fatalf("Delete(unknown) err = %v", err)
	}
}

// a hand-written user file whose id differs from its file name is still
// deletable by its id, and only that one file goes.
func TestDeleteFindsUserFileByItsID(t *testing.T) {
	chdirTemp(t)
	dir := UserDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "weird-name.json")
	if err := os.WriteFile(p, []byte(`{"schema":1,"id":"real-id","steps":[{"facts":["os"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Delete("real-id"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("the user-level file was not removed")
	}
}

// PlanStep and StepScript are the one implementation of "what would this safe
// step do": the executor calls them in runSafeStep and the window's preview
// calls them too. This pins both the shapes (Linux guard + guard for a dry
// run, Linux guard + real for a real run, the plan echo when there is no
// guard) and the fact that runSafeStep sends exactly StepScript(PlanStep(…))
// to the daemon.
func TestPlanStepAndStepScriptAreWhatTheExecutorRuns(t *testing.T) {
	chdirTemp(t)
	step := Step{
		Name: "harden",
		Safe: "ssh_safe_config_set",
		Args: json.RawMessage(`{"path":"/etc/ssh/sshd_config","key":"PermitRootLogin","value":"no"}`),
	}

	// Dry run: the read-only guard behind the Linux guard.
	dry, err := PlanStep(step, "prod", true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.Confirm || StepExecute(dry) {
		t.Fatalf("dry spec = %+v", dry)
	}
	if got, want := StepScript(dry), safeops.LinuxGuard+dry.Guard; got != want {
		t.Fatalf("dry script = %q, want LinuxGuard+Guard %q", got, want)
	}

	// Real run: the real script behind the Linux guard.
	real, err := PlanStep(step, "prod", false)
	if err != nil {
		t.Fatal(err)
	}
	if !real.Confirm || real.DryRun || !StepExecute(real) {
		t.Fatalf("real spec = %+v", real)
	}
	if got, want := StepScript(real), safeops.LinuxGuard+real.Real; got != want {
		t.Fatalf("real script = %q, want LinuxGuard+Real %q", got, want)
	}
	if !strings.Contains(StepScript(real), "sshd -t") {
		t.Fatalf("real script does not validate with sshd -t: %q", StepScript(real))
	}

	// No guard: the dry run falls back to the plan echo.
	if got := StepScript(&safeops.Spec{Dry: "echo plan"}); got != "echo plan" {
		t.Fatalf("no-guard dry script = %q, want the plan echo", got)
	}

	// Unknown tool and non-object args still fail through PlanStep.
	if _, err := PlanStep(Step{Safe: "ssh_safe_nope"}, "prod", true); err == nil {
		t.Fatal("an unknown safe tool was planned")
	}
	if _, err := PlanStep(Step{Safe: "ssh_safe_config_set", Args: json.RawMessage(`[1]`)}, "prod", true); err == nil {
		t.Fatal("non-object args were planned")
	}

	// runSafeStep sends exactly StepScript(PlanStep(…)) to the daemon, for the
	// dry run and for the real run alike: the preview and the run are one code
	// path, so a change in one shows up in the other.
	for _, dryRun := range []bool{true, false} {
		var sent []string
		ex := &Executor{Host: "prod", RunID: "run-probe", Exec: func(_ context.Context, _, script string, execute bool, _, _ string) StepOutput {
			sent = append(sent, script)
			if execute {
				return StepOutput{Stdout: "backup: /var/backups/hufu-ssh/sshd_config.20260101-000000\n"}
			}
			return StepOutput{Stdout: "ok\n"}
		}}
		rep := ex.Run(context.Background(), Runbook{Schema: 1, ID: "probe", Steps: []Step{step}}, Options{DryRun: dryRun})
		if rep.Result != ResultOK {
			t.Fatalf("dry=%v report = %+v", dryRun, rep)
		}
		if len(sent) != 1 {
			t.Fatalf("dry=%v sent %d scripts, want 1", dryRun, len(sent))
		}
		wantSpec, err := PlanStep(step, "prod", dryRun)
		if err != nil {
			t.Fatal(err)
		}
		if want := StepScript(wantSpec); sent[0] != want {
			t.Fatalf("dry=%v sent script differs from the preview:\n got %q\nwant %q", dryRun, sent[0], want)
		}
	}
}

// A runbook carries the same optional scene metadata as a policy pack (issue
// #43): category, tags and applies_to. A file without them validates as
// before; the metadata round-trips through Save and List.
func TestRunbookMetadata(t *testing.T) {
	dir := chdirTemp(t)
	// Old file, no metadata: still valid.
	if err := Validate(customRunbook("plain", "Plain")); err != nil {
		t.Fatalf("a runbook without metadata must still validate: %v", err)
	}
	writeRunbook(t, filepath.Join(dir, ".hufu-ssh", "runbooks", "plain.json"), `{
  "schema": 1, "id": "plain", "title": "Plain", "steps": [{"facts": ["os"]}]
}`)
	if _, err := LoadByName("plain"); err != nil {
		t.Fatalf("an old runbook file must still load: %v", err)
	}

	// With metadata: loaded, validated and listed.
	rb := customRunbook("meta-flow", "带元数据的流程")
	rb.Description = "采集事实并复检"
	rb.Category = checks.CategoryHardening
	rb.Tags = []string{"ssh", "sshd_config"}
	rb.AppliesTo = &checks.AppliesTo{OS: []string{"ubuntu"}, Requires: []string{"openssh-server"}}
	if err := Validate(rb); err != nil {
		t.Fatalf("a runbook with metadata was refused: %v", err)
	}
	if _, err := Save(rb); err != nil {
		t.Fatal(err)
	}
	back, err := LoadByName("meta-flow")
	if err != nil {
		t.Fatal(err)
	}
	if back.Category != checks.CategoryHardening || len(back.Tags) != 2 ||
		back.AppliesTo == nil || back.AppliesTo.OS[0] != "ubuntu" || back.Description != "采集事实并复检" {
		t.Fatalf("metadata lost through Save: %+v", back)
	}
	e, ok := findEntry("meta-flow")
	if !ok {
		t.Fatal("List misses the saved runbook")
	}
	if e.Desc != "采集事实并复检" || e.Category != checks.CategoryHardening || len(e.Tags) != 2 || e.AppliesTo == nil {
		t.Fatalf("List entry loses the metadata: %+v", e)
	}
	// The built-in runbooks carry no metadata and still list their own title,
	// description and step count.
	builtin, ok := findEntry("ssh-hardening")
	if !ok || IsBuiltin(builtin) == false || builtin.Desc == "" || builtin.Steps == 0 {
		t.Fatalf("built-in entry = %+v ok=%v", builtin, ok)
	}
	for _, cat := range checks.Categories {
		rb := customRunbook("cat", "Cat")
		rb.Category = cat
		if err := Validate(rb); err != nil {
			t.Errorf("category %q refused: %v", cat, err)
		}
	}
}

// Metadata validation through Validate: an unknown category, an over-long
// description and a NUL or line break are refused; the existing refusals
// (exec, skip_if, unknown tools …) are untouched.
func TestRunbookMetadataValidation(t *testing.T) {
	chdirTemp(t)
	long := strings.Repeat("长", checks.MaxDescriptionRunes+1)
	bad := map[string]func(*Runbook){
		"unknown-category": func(r *Runbook) { r.Category = "security" },
		"nul-tag":          func(r *Runbook) { r.Tags = []string{"a\x00b"} },
		"newline-tag":      func(r *Runbook) { r.Tags = []string{"a\nb"} },
		"empty-tag":        func(r *Runbook) { r.Tags = []string{strings.Repeat(" ", 2)} },
		"too-many-tags":    func(r *Runbook) { r.Tags = make([]string, checks.MaxTags+1) },
		"os-newline":       func(r *Runbook) { r.AppliesTo = &checks.AppliesTo{OS: []string{"ubuntu\n"}} },
		"requires-too-long": func(r *Runbook) {
			r.AppliesTo = &checks.AppliesTo{Requires: []string{strings.Repeat("x", checks.MaxApplyRunes+1)}}
		},
		"description-newline":  func(r *Runbook) { r.Description = "a\nb" },
		"description-too-long": func(r *Runbook) { r.Description = long },
	}
	for name, mutate := range bad {
		r := customRunbook("bad", "Bad")
		mutate(&r)
		if err := Validate(r); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if _, err := Save(r); err == nil {
			t.Errorf("%s was saved", name)
		}
	}
	if _, err := LoadByName("bad"); err == nil {
		t.Fatal("an invalid runbook landed in the user directory")
	}
}

func findEntry(id string) (Entry, bool) {
	for _, e := range List() {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

func names(entries []os.DirEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}
