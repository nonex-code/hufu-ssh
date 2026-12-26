package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// chdirTemp moves the test into a temp dir so the project-level ./.hufu/policies
// level is empty and isolated, and points HOME at the same temp dir.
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

func TestLoadEmbeddedPack(t *testing.T) {
	chdirTemp(t)
	p, err := LoadPack("ssh-baseline")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "ssh-baseline" || len(p.Checks) < 10 {
		t.Fatalf("pack = %+v", p)
	}
	// The acceptance case: a host with PermitRootLogin yes must FAIL
	// ssh.no-root-login.
	f := sampleFacts()
	found := false
	for _, finding := range RunPack(p, f) {
		if finding.ID == "ssh.no-root-login" {
			found = true
			if finding.Result != Fail {
				t.Fatalf("no-root-login = %s (%s)", finding.Result, finding.Evidence)
			}
		}
	}
	if !found {
		t.Fatal("ssh.no-root-login missing from ssh-baseline")
	}
}

// Adding a check is a file: the project level wins over the embedded pack and
// no Go change is involved.
func TestLoadPackProjectLevelWins(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "mypack", "checks.json"), `{
  "schema": 1,
  "id": "mypack",
  "checks": [
    {"id": "my.os", "path": "os.id", "op": "eq", "value": "ubuntu"}
  ]
}`)
	p, err := LoadPack("mypack")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "mypack" || len(p.Checks) != 1 {
		t.Fatalf("pack = %+v", p)
	}
	findings := RunPack(p, sampleFacts())
	if len(findings) != 1 || findings[0].Result != Pass {
		t.Fatalf("findings = %+v", findings)
	}
	// A user-level pack replaces a built-in one of the same name.
	writeFile(t, filepath.Join(dir, ".hufu-ssh", "policies", "ssh-baseline.json"), `{
  "schema": 1, "id": "ssh-baseline", "checks": [{"id": "override", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	over, err := LoadPack("ssh-baseline")
	if err != nil {
		t.Fatal(err)
	}
	if len(over.Checks) != 1 || over.Checks[0].ID != "override" {
		t.Fatalf("override pack = %+v", over)
	}
}

func TestLoadPackValidation(t *testing.T) {
	dir := chdirTemp(t)
	cases := map[string]string{
		"future-schema": `{"schema":2,"checks":[{"id":"a","path":"os.id"}]}`,
		"no-checks":     `{"schema":1,"checks":[]}`,
		"no-id":         `{"schema":1,"checks":[{"path":"os.id"}]}`,
		"dup-id":        `{"schema":1,"checks":[{"id":"a","path":"os.id"},{"id":"a","path":"os.kernel"}]}`,
		"bad-op":        `{"schema":1,"checks":[{"id":"a","path":"os.id","op":"between"}]}`,
		"no-expr":       `{"schema":1,"checks":[{"id":"a"}]}`,
		"two-exprs":     `{"schema":1,"checks":[{"id":"a","path":"os.id","all":[{"path":"os.id"}]}]}`,
		"bad-regex":     `{"schema":1,"checks":[{"id":"a","path":"os.id","op":"matches","value":42}]}`,
		"bad-json":      `{`,
	}
	for name, body := range cases {
		writeFile(t, filepath.Join(dir, ".hufu", "policies", name+".json"), body)
		if _, err := LoadPack(name); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestLoadPackRejectsPathNames(t *testing.T) {
	chdirTemp(t)
	for _, name := range []string{"", "..", "../x", "a/b", `a\b`} {
		if _, err := LoadPack(name); err == nil {
			t.Fatalf("name %q was accepted", name)
		}
	}
}

func TestLoadProfileRunsPacks(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "demo.profile.json"), `{
  "schema": 1, "id": "demo", "packs": ["ssh-baseline"]
}`)
	p, err := LoadProfile("demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Packs) != 1 || p.Packs[0] != "ssh-baseline" {
		t.Fatalf("profile = %+v", p)
	}
	findings, err := RunProfile(p, sampleFacts())
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) == 0 {
		t.Fatal("profile produced no findings")
	}
	// A profile naming an unknown pack is an error, not an empty result.
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "broken.profile.json"), `{"schema":1,"packs":["nope"]}`)
	bp, err := LoadProfile("broken")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunProfile(bp, sampleFacts()); err == nil {
		t.Fatal("unknown pack in profile was accepted")
	}
}

func TestListPacksIncludesEmbeddedAndFilesystem(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "local-pack", "checks.json"),
		`{"schema":1,"checks":[{"id":"a","path":"os.id"}]}`)
	names := strings.Join(ListPacks(), ",")
	if !strings.Contains(names, "ssh-baseline") || !strings.Contains(names, "local-pack") {
		t.Fatalf("packs = %s", names)
	}
}

// ListProfiles is the profile half of ListPacks: the embedded dengbao-l3
// profile plus a profile dropped in at either filesystem shape (a directory
// with profile.json, or a <name>.profile.json file). A plain pack is not a
// profile and must not be offered as one.
func TestListProfilesIncludesEmbeddedAndFilesystem(t *testing.T) {
	dir := chdirTemp(t)
	pol := filepath.Join(dir, ".hufu", "policies")
	writeFile(t, filepath.Join(pol, "dir-profile", "profile.json"),
		`{"schema":1,"packs":["ssh-baseline"]}`)
	writeFile(t, filepath.Join(pol, "flat-profile.profile.json"),
		`{"schema":1,"packs":["ssh-baseline"]}`)
	writeFile(t, filepath.Join(pol, "just-a-pack.json"),
		`{"schema":1,"checks":[{"id":"a","path":"os.id"}]}`)

	names := ListProfiles()
	list := strings.Join(names, ",")
	for _, want := range []string{"dengbao-l3", "dir-profile", "flat-profile"} {
		if !strings.Contains(list, want) {
			t.Fatalf("profiles = %s, missing %q", list, want)
		}
	}
	if strings.Contains(list, "just-a-pack") {
		t.Fatalf("a plain pack leaked into the profile list: %s", list)
	}
	// A listed profile the GUI offers must load, otherwise picking it can only
	// fail.
	for _, name := range names {
		if _, err := LoadProfile(name); err != nil {
			t.Fatalf("profile %s does not load: %v", name, err)
		}
	}
}

// T6 content: the 等保 pack and the profile that runs several packs at once.
func TestLoadDengbaoPackAndProfile(t *testing.T) {
	chdirTemp(t)
	p, err := LoadPack("dengbao-l3")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "dengbao-l3" || len(p.Checks) < 12 {
		t.Fatalf("dengbao pack = %+v", p)
	}
	for _, c := range p.Checks {
		if c.Control == "" {
			t.Fatalf("check %s has no control mapping", c.ID)
		}
	}
	prof, err := LoadProfile("dengbao-l3")
	if err != nil {
		t.Fatal(err)
	}
	if len(prof.Packs) != 2 {
		t.Fatalf("profile = %+v", prof)
	}
	findings, err := RunProfile(prof, sampleFacts())
	if err != nil {
		t.Fatal(err)
	}
	n := Count(findings)
	if n.Pass == 0 || n.Fail == 0 {
		t.Fatalf("expected both pass and fail findings: %+v", n)
	}
	// Every built-in pack must load, otherwise `check --pack` is a trap.
	for _, name := range ListPacks() {
		if _, err := LoadPack(name); err != nil {
			t.Fatalf("built-in pack %s: %v", name, err)
		}
	}
}
