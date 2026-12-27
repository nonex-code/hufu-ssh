package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An old pack/profile file has no metadata at all and still loads and
// validates: the fields are optional (issue #43).
func TestMetadataIsOptional(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "plain.json"), `{
  "schema": 1, "id": "plain", "title": "Plain",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	p, err := LoadPack("plain")
	if err != nil {
		t.Fatalf("a pack without metadata must still load: %v", err)
	}
	if p.Category != "" || len(p.Tags) != 0 || p.AppliesTo != nil || p.Description != "" {
		t.Fatalf("metadata appeared from nowhere: %+v", p)
	}
	if err := ValidateMeta(p.Meta); err != nil {
		t.Fatalf("empty Meta must validate: %v", err)
	}
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "plain.profile.json"), `{
  "schema": 1, "id": "plain", "title": "Plain profile", "packs": ["plain"]
}`)
	if _, err := LoadProfile("plain"); err != nil {
		t.Fatalf("a profile without metadata must still load: %v", err)
	}
}

// The full optional metadata of a pack and of a profile is read back, and
// every category of the vocabulary is accepted.
func TestMetadataRoundTrips(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "full.json"), `{
  "schema": 1,
  "id": "full",
  "title": "Full",
  "description": "检查主机基线",
  "category": "合规",
  "tags": ["ssh", "baseline"],
  "applies_to": {"os": ["ubuntu", "debian"], "requires": ["openssh-server"]},
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	p, err := LoadPack("full")
	if err != nil {
		t.Fatalf("a pack with metadata must load: %v", err)
	}
	if p.Description != "检查主机基线" || p.Category != CategoryCompliance {
		t.Fatalf("pack metadata = %+v", p)
	}
	if strings.Join(p.Tags, ",") != "ssh,baseline" {
		t.Fatalf("tags = %v", p.Tags)
	}
	if p.AppliesTo == nil || strings.Join(p.AppliesTo.OS, ",") != "ubuntu,debian" ||
		strings.Join(p.AppliesTo.Requires, ",") != "openssh-server" {
		t.Fatalf("applies_to = %+v", p.AppliesTo)
	}
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "full.profile.json"), `{
  "schema": 1, "id": "full", "title": "Full profile", "packs": ["full"],
  "category": "巡检", "tags": ["combo"], "applies_to": {"os": ["ubuntu"]}
}`)
	pf, err := LoadProfile("full")
	if err != nil {
		t.Fatalf("a profile with metadata must load: %v", err)
	}
	if pf.Category != CategoryPatrol || len(pf.Tags) != 1 || pf.AppliesTo == nil || pf.AppliesTo.OS[0] != "ubuntu" {
		t.Fatalf("profile metadata = %+v", pf)
	}
	for _, cat := range Categories {
		if !ValidCategory(cat) {
			t.Errorf("%q is not accepted as a category", cat)
		}
		if err := ValidateMeta(Meta{Category: cat}); err != nil {
			t.Errorf("category %q refused: %v", cat, err)
		}
	}
}

// Validation refuses an unknown category, an over-long text and a NUL or line
// break in any metadata field — and nothing else changes: a pack without
// metadata still validates exactly as before.
func TestMetadataValidation(t *testing.T) {
	chdirTemp(t)
	bad := map[string]Meta{
		"unknown-category": {Category: "security"},
		"empty-tag":        {Tags: []string{""}},
		"blank-tag":        {Tags: []string{"   "}},
		"tag-nul":          {Tags: []string{"a\x00b"}},
		"tag-newline":      {Tags: []string{"a\nb"}},
		"tag-too-long":     {Tags: []string{strings.Repeat("长", MaxTagRunes+1)}},
		"too-many-tags":    {Tags: make([]string, MaxTags+1)},
		"os-nul":           {AppliesTo: &AppliesTo{OS: []string{"ubuntu\x00"}}},
		"os-newline":       {AppliesTo: &AppliesTo{OS: []string{"ubuntu\n"}}},
		"os-empty":         {AppliesTo: &AppliesTo{OS: []string{""}}},
		"os-too-long":      {AppliesTo: &AppliesTo{OS: []string{strings.Repeat("x", MaxApplyRunes+1)}}},
		"requires-nul":     {AppliesTo: &AppliesTo{Requires: []string{"sshd\r"}}},
		"too-many-os":      {AppliesTo: &AppliesTo{OS: make([]string, MaxApplies+1)}},
	}
	for name, m := range bad {
		if err := ValidateMeta(m); err == nil {
			t.Errorf("%s was accepted: %+v", name, m)
		}
	}
	// A category too long for the vocabulary is refused as unknown, not
	// silently filed as 自定义.
	if err := ValidateMeta(Meta{Category: strings.Repeat("合", 51)}); err == nil {
		t.Error("an over-long category was accepted")
	}
	good := Meta{
		Category:  CategoryHardening,
		Tags:      []string{"ssh", "sshd_config"},
		AppliesTo: &AppliesTo{OS: []string{"ubuntu"}, Requires: []string{"openssh-server"}},
	}
	if err := ValidateMeta(good); err != nil {
		t.Fatalf("valid metadata refused: %v", err)
	}

	// Description limits.
	if err := ValidateDescription(strings.Repeat("长", MaxDescriptionRunes)); err != nil {
		t.Errorf("a description of exactly the limit was refused: %v", err)
	}
	for name, desc := range map[string]string{
		"too-long": strings.Repeat("长", MaxDescriptionRunes+1),
		"nul":      "a\x00b",
		"newline":  "a\nb",
		"cr":       "a\rb",
	} {
		if err := ValidateDescription(desc); err == nil {
			t.Errorf("description %s was accepted", name)
		}
	}
	if err := ValidateDescription(""); err != nil {
		t.Errorf("an empty description must be fine: %v", err)
	}

	// The same limits hold through the pack loader.
	dir, _ := os.Getwd()
	for _, body := range []string{
		`{"schema":1,"id":"bad","category":"nope","checks":[{"id":"a","path":"os.id"}]}`,
		`{"schema":1,"id":"bad","tags":["a\nb"],"checks":[{"id":"a","path":"os.id"}]}`,
		`{"schema":1,"id":"bad","description":"x` + "\n" + `y","checks":[{"id":"a","path":"os.id"}]}`,
	} {
		writeFile(t, filepath.Join(dir, ".hufu", "policies", "bad.json"), body)
		if _, err := LoadPack("bad"); err == nil {
			t.Errorf("LoadPack accepted %s", body)
		}
	}
}

// ListEntries is the catalogue: packs and profiles with their kind, size,
// metadata and where they live. The levels resolve like LoadPack does — the
// project level wins over the user level, the user level over the embedded
// packs — and a directory-shaped pack stays read-only.
func TestListEntriesSourcesAndMetadata(t *testing.T) {
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "proj.json"), `{
  "schema": 1, "id": "proj", "title": "Project pack", "category": "自定义",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeFile(t, filepath.Join(dir, ".hufu-ssh", "policies", "mine.json"), `{
  "schema": 1, "id": "mine", "title": "Custom pack", "description": "我的检查",
  "category": "体检", "tags": ["mine"],
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeFile(t, filepath.Join(dir, ".hufu-ssh", "policies", "dirpack", "checks.json"), `{
  "schema": 1, "id": "dirpack", "title": "Directory pack",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeFile(t, filepath.Join(dir, ".hufu-ssh", "policies", "mine.profile.json"), `{
  "schema": 1, "id": "mine", "title": "Custom profile", "packs": ["mine", "proj"]
}`)

	byKey := map[string]Entry{}
	for _, e := range ListEntries() {
		byKey[e.Kind+"/"+e.ID] = e
	}
	embedded, ok := byKey[KindPack+"/ssh-baseline"]
	if !ok || !IsBuiltin(embedded) || InUserDir(embedded) {
		t.Fatalf("embedded ssh-baseline entry = %+v ok=%v", embedded, ok)
	}
	if embedded.Title == "" || embedded.Items == 0 {
		t.Fatalf("embedded entry lacks its title or size: %+v", embedded)
	}
	mine, ok := byKey[KindPack+"/mine"]
	if !ok || !InUserDir(mine) || IsBuiltin(mine) {
		t.Fatalf("custom mine entry = %+v ok=%v, want a user-dir entry", mine, ok)
	}
	if mine.Title != "Custom pack" || mine.Desc != "我的检查" || mine.Category != CategoryCheckup ||
		len(mine.Tags) != 1 || mine.Items != 1 {
		t.Fatalf("custom mine entry = %+v", mine)
	}
	proj, ok := byKey[KindPack+"/proj"]
	if !ok || proj.Source != SourceProject || IsBuiltin(proj) || InUserDir(proj) {
		t.Fatalf("project pack entry = %+v ok=%v, want the read-only project level", proj, ok)
	}
	// A directory-shaped pack in the user directory is listed but stays
	// read-only: only the flat <id>.json file is the window's to edit.
	dirpack, ok := byKey[KindPack+"/dirpack"]
	if !ok || dirpack.Source != SourceProject || InUserDir(dirpack) {
		t.Fatalf("directory pack entry = %+v ok=%v, want read-only", dirpack, ok)
	}
	prof, ok := byKey[KindProfile+"/mine"]
	if !ok || prof.Source != SourceUser || prof.Items != 2 || prof.Title != "Custom profile" {
		t.Fatalf("profile entry = %+v ok=%v", prof, ok)
	}
	// The embedded profile dengbao-l3 is its own kind, next to the pack of the
	// same id; the 场景 page is what collapses the two into one card.
	if e, ok := byKey[KindProfile+"/dengbao-l3"]; !ok || !IsBuiltin(e) {
		t.Fatalf("embedded profile entry = %+v ok=%v", e, ok)
	}
	if e, ok := byKey[KindPack+"/dengbao-l3"]; !ok || !IsBuiltin(e) {
		t.Fatalf("embedded pack entry = %+v ok=%v", e, ok)
	}

	// A file that fails validation is not in the catalogue: an unknown
	// category is refused, not guessed.
	writeFile(t, filepath.Join(dir, ".hufu-ssh", "policies", "broken.json"), `{
  "schema": 1, "id": "broken", "category": "nope",
  "checks": [{"id": "a", "path": "os.id"}]
}`)
	for _, e := range ListEntries() {
		if e.ID == "broken" {
			t.Fatalf("a pack with an unknown category is listed: %+v", e)
		}
	}
}

// SavePack writes only to ~/.hufu-ssh/policies/<id>.json (atomically, through a
// temp file), refuses an invalid pack, and the saved file then loads by name.
func TestSavePackWritesUserDirOnly(t *testing.T) {
	dir := chdirTemp(t)
	saved, err := SavePack(Pack{
		Schema:      Schema,
		ID:          "my-pack",
		Title:       "我的策略包",
		Description: "检查一条",
		Category:    CategoryCustom,
		Tags:        []string{"mine"},
		Checks:      []Check{{ID: "my.os", Title: "发行版是 ubuntu", Path: "os.id", Op: "eq", Value: "ubuntu"}},
	})
	if err != nil {
		t.Fatalf("SavePack: %v", err)
	}
	want := filepath.Join(dir, ".hufu-ssh", "policies", "my-pack.json")
	if filepath.Clean(saved) != filepath.Clean(want) {
		t.Fatalf("saved %q, want %q", saved, want)
	}
	if _, err := os.Stat(filepath.Join(".", ".hufu", "policies", "my-pack.json")); err == nil {
		t.Fatal("SavePack wrote into the project level ./.hufu/policies")
	}
	// Nothing but the one file is left in the directory (the temp file is
	// renamed into place).
	entries, err := os.ReadDir(filepath.Join(dir, ".hufu-ssh", "policies"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "my-pack.json" {
		t.Fatalf("user policies directory = %v, want only my-pack.json", entries)
	}
	// Read back by name with the metadata intact.
	p, err := LoadPack("my-pack")
	if err != nil {
		t.Fatalf("LoadPack after save: %v", err)
	}
	if p.ID != "my-pack" || p.Category != CategoryCustom || p.Description != "检查一条" || len(p.Tags) != 1 {
		t.Fatalf("saved pack = %+v", p)
	}
	// The raw file carries the metadata keys at the top level.
	raw, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["category"] != CategoryCustom || doc["description"] != "检查一条" {
		t.Fatalf("saved JSON = %v", doc)
	}

	// An invalid pack is refused and nothing is written.
	for name, p := range map[string]Pack{
		"no-checks":  {Schema: Schema, ID: "bad-pack"},
		"bad-cat":    {Schema: Schema, ID: "bad-pack", Category: "nope", Checks: []Check{{ID: "a", Path: "os.id"}}},
		"path-id":    {Schema: Schema, ID: "../evil", Checks: []Check{{ID: "a", Path: "os.id"}}},
		"empty-id":   {Schema: Schema, Checks: []Check{{ID: "a", Path: "os.id"}}},
		"long-title": {Schema: Schema, ID: "bad-pack", Description: strings.Repeat("长", MaxDescriptionRunes+1), Checks: []Check{{ID: "a", Path: "os.id"}}},
	} {
		if _, err := SavePack(p); err == nil {
			t.Errorf("%s was saved", name)
		}
		if _, err := os.Stat(filepath.Join(dir, ".hufu-ssh", "policies", "bad-pack.json")); err == nil {
			t.Errorf("%s was written to disk", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".hufu-ssh", "evil.json")); err == nil {
		t.Fatal("a path-like id escaped the policies directory")
	}
}

// DeletePack removes only the flat file in ~/.hufu-ssh/policies: an embedded
// pack and a project-level pack are refused and left on disk.
func TestDeletePackOnlyUserDir(t *testing.T) {
	dir := chdirTemp(t)
	projDir := filepath.Join(dir, ".hufu", "policies")
	proj := filepath.Join(projDir, "proj-pack.json")
	writeFile(t, proj, `{"schema":1,"id":"proj-pack","checks":[{"id":"a","path":"os.id"}]}`)

	if _, err := SavePack(Pack{Schema: Schema, ID: "mine", Checks: []Check{{ID: "a", Path: "os.id"}}}); err != nil {
		t.Fatal(err)
	}
	if err := DeletePack("mine"); err != nil {
		t.Fatalf("DeletePack(mine): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".hufu-ssh", "policies", "mine.json")); err == nil {
		t.Fatal("the custom pack is still on disk")
	}
	// Embedded and project-level packs cannot be deleted from here.
	for _, id := range []string{"ssh-baseline", "proj-pack"} {
		if err := DeletePack(id); err == nil {
			t.Errorf("DeletePack(%q) was accepted", id)
		}
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("the project-level file was removed: %v", err)
	}
	if _, err := LoadPack("ssh-baseline"); err != nil {
		t.Fatalf("the embedded pack is gone: %v", err)
	}
	if err := DeletePack("../evil"); err == nil {
		t.Error("a path-like id was accepted by DeletePack")
	}
}

// The optional `ai` declaration (issue #44 phase 2): allow / ask / deny on a
// pack or profile, empty meaning "not declared"; an unknown value is refused
// instead of guessed, and EffectiveAIMode resolves a declaration against the
// global setting.
func TestAIModeDeclaration(t *testing.T) {
	dir := chdirTemp(t)
	for _, mode := range []string{AIModeAllow, AIModeAsk, AIModeDeny} {
		if !ValidAIMode(mode) {
			t.Errorf("ValidAIMode(%q) = false", mode)
		}
		if err := ValidateMeta(Meta{AI: mode}); err != nil {
			t.Errorf("ValidateMeta(ai=%q) = %v", mode, err)
		}
	}
	for _, bad := range []string{"yes", "no", "ALLOW", " allow", "deny ", "true"} {
		if ValidAIMode(bad) {
			t.Errorf("ValidAIMode(%q) = true", bad)
		}
		if err := ValidateMeta(Meta{AI: bad}); err == nil {
			t.Errorf("ValidateMeta accepted ai=%q", bad)
		}
	}
	if ValidAIMode("") {
		t.Error("the empty string is not a declaration")
	}
	if err := ValidateMeta(Meta{}); err != nil {
		t.Errorf("an empty ai must validate: %v", err)
	}

	// A pack file carries ai at the top level and it survives the loader.
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "aidecl.json"), `{
  "schema": 1, "id": "aidecl", "ai": "ask",
  "checks": [{"id": "a", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	p, err := LoadPack("aidecl")
	if err != nil {
		t.Fatalf("LoadPack: %v", err)
	}
	if p.AI != AIModeAsk {
		t.Fatalf("pack ai = %q, want ask", p.AI)
	}
	// An invalid ai is refused by the loader too.
	writeFile(t, filepath.Join(dir, ".hufu", "policies", "aibad.json"), `{
  "schema": 1, "id": "aibad", "ai": "maybe",
  "checks": [{"id": "a", "path": "os.id"}]
}`)
	if _, err := LoadPack("aibad"); err == nil {
		t.Error("LoadPack accepted an invalid ai declaration")
	}

	// EffectiveAIMode: the declaration wins over the global setting, and the
	// global setting wins over the built-in default (ask).
	cases := []struct{ declared, global, want string }{
		{"", "allow", AIModeAllow},
		{"", "ask", AIModeAsk},
		{"", "deny", AIModeDeny},
		{"", "", AIModeAsk},
		{"allow", "deny", AIModeAllow},
		{"deny", "allow", AIModeDeny},
		{"ask", "allow", AIModeAsk},
		{"bogus", "allow", AIModeAllow},
		{"", "bogus", AIModeAsk},
	}
	for _, c := range cases {
		if got := EffectiveAIMode(c.declared, c.global); got != c.want {
			t.Errorf("EffectiveAIMode(%q, %q) = %q, want %q", c.declared, c.global, got, c.want)
		}
	}
}
