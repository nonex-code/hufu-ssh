package runbook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chdirTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return dir
}

func writeRunbook(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddedRunbookLoads(t *testing.T) {
	chdirTemp(t)
	r, err := LoadByName("openssh-upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "openssh-upgrade" || len(r.Steps) < 3 {
		t.Fatalf("runbook = %+v", r)
	}
	if r.OnFailure != OnFailureRollback {
		t.Fatalf("on_failure = %q", r.OnFailure)
	}
	kinds := map[string]int{}
	for _, s := range r.Steps {
		kinds[s.Kind()]++
	}
	if kinds[KindSafe] == 0 || kinds[KindFacts] == 0 || kinds[KindCheck] == 0 {
		t.Fatalf("expected all three step kinds in openssh-upgrade: %v", kinds)
	}
	// Every built-in runbook must pass Validate, otherwise `run` could never
	// use it.
	names := embeddedNames()
	if len(names) == 0 {
		t.Fatal("no embedded runbooks")
	}
	for _, n := range names {
		if _, err := LoadByName(n); err != nil {
			t.Fatalf("built-in runbook %s: %v", n, err)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	chdirTemp(t)
	cases := map[string]string{
		"future-schema": `{"schema":2,"steps":[{"facts":["os"]}]}`,
		"no-steps":      `{"schema":1,"steps":[]}`,
		"bad-onfailure": `{"schema":1,"on_failure":"explode","steps":[{"facts":["os"]}]}`,
		"unknown-safe":  `{"schema":1,"steps":[{"safe":"ssh_safe_nope"}]}`,
		"unknown-check": `{"schema":1,"steps":[{"check":"no-such-pack"}]}`,
		"exec-step":     `{"schema":1,"steps":[{"exec":"echo hi"}]}`,
		"skip-if":       `{"schema":1,"steps":[{"facts":["os"],"skip_if":"true"}]}`,
		"two-kinds":     `{"schema":1,"steps":[{"facts":["os"],"check":"ssh-baseline"}]}`,
		"no-kind":       `{"schema":1,"steps":[{"name":"nothing"}]}`,
		"host-in-args":  `{"schema":1,"steps":[{"safe":"ssh_safe_service","args":{"host":"other","name":"nginx","action":"restart"}}]}`,
		"empty-facts":   `{"schema":1,"steps":[{"facts":[" "]}]}`,
		"bad-args":      `{"schema":1,"steps":[{"safe":"ssh_safe_service","args":[1,2]}]}`,
	}
	for name, body := range cases {
		p := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadFile(p); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	// The exec/skip_if message must say why, so a pack author knows it is a
	// phase-1 limit and not a typo.
	if _, err := LoadFile(filepath.Join(t.TempDir(), "x.json")); err == nil {
		t.Fatal("missing file must fail")
	}
	r := Runbook{Schema: 1, Steps: []Step{{Exec: "uptime"}}}
	if err := Validate(r); err == nil || !strings.Contains(err.Error(), "exec steps are not supported yet") {
		t.Fatalf("exec error = %v", err)
	}
	r = Runbook{Schema: 1, Steps: []Step{{Facts: []string{"os"}, SkipIf: "true"}}}
	if err := Validate(r); err == nil || !strings.Contains(err.Error(), "skip_if is not supported yet") {
		t.Fatalf("skip_if error = %v", err)
	}
}

func TestRunbookThreeLevelsAndList(t *testing.T) {
	dir := chdirTemp(t)
	// A project-level runbook is picked up with no Go change.
	writeRunbook(t, filepath.Join(dir, ".hufu", "runbooks", "local-only.json"),
		`{"schema":1,"id":"local-only","title":"本地","steps":[{"facts":["os"]}]}`)
	r, err := LoadByName("local-only")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "local-only" || len(r.Steps) != 1 {
		t.Fatalf("runbook = %+v", r)
	}
	// The user level overrides an embedded one of the same id.
	writeRunbook(t, filepath.Join(dir, ".hufu-ssh", "runbooks", "openssh-upgrade.json"),
		`{"schema":1,"id":"openssh-upgrade","title":"override","steps":[{"facts":["os"]}]}`)
	over, err := LoadByName("openssh-upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if over.Title != "override" || len(over.Steps) != 1 {
		t.Fatalf("override = %+v", over)
	}
	// Resolve accepts a path or an id.
	byPath, err := Resolve(filepath.Join(dir, ".hufu", "runbooks", "local-only.json"))
	if err != nil || byPath.ID != "local-only" {
		t.Fatalf("Resolve(path) = %+v err=%v", byPath, err)
	}
	byID, err := Resolve("local-only")
	if err != nil || byID.ID != "local-only" {
		t.Fatalf("Resolve(id) = %+v err=%v", byID, err)
	}
	ids := map[string]Entry{}
	for _, e := range List() {
		ids[e.ID] = e
	}
	for _, want := range []string{"local-only", "openssh-upgrade"} {
		if _, ok := ids[want]; !ok {
			t.Fatalf("List() missing %s: %v", want, ids)
		}
	}
	if ids["openssh-upgrade"].Source == "embedded" {
		t.Fatal("the user-level override should win over the embedded runbook")
	}
}

func TestLoadByNameRejectsPathLikeIDs(t *testing.T) {
	chdirTemp(t)
	for _, name := range []string{"", "..", "../x", "a/b", `a\b`} {
		if _, err := LoadByName(name); err == nil {
			t.Fatalf("id %q was accepted", name)
		}
	}
}

// A local runbook's id ends up in the audit session id and the report file
// name, so a path-like id is refused instead of being cleaned.
func TestValidateRejectsPathLikeID(t *testing.T) {
	for _, id := range []string{"..", "../x", `a\..\..\evil`, "a/b", "a:b"} {
		r := Runbook{Schema: 1, ID: id, Steps: []Step{{Facts: []string{"os"}}}}
		if err := Validate(r); err == nil {
			t.Fatalf("id %q was accepted", id)
		}
	}
	// An empty id is still fine for a directly constructed runbook (LoadFile
	// fills it from the file name).
	if err := Validate(Runbook{Schema: 1, Steps: []Step{{Facts: []string{"os"}}}}); err != nil {
		t.Fatalf("empty id refused: %v", err)
	}
}
