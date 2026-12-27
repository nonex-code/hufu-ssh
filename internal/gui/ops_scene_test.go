package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// sceneApp opens the workbench on 场景 with a temp home and a temp working
// directory (so the project level ./.hufu/policies and ./.hufu/runbooks are
// isolated too). It returns the app, the temp home, the repository's
// internal/gui directory (the test binary's own working directory, for reading
// the embedded fixture files) and the recorded requests.
func sceneApp(t *testing.T) (*App, string, string, *[]proto.Request) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabScenes
	return a, home, orig, seen
}

// writeSceneFile writes one fixture file, creating its directory.
func writeSceneFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The catalogue is data, not a hardcoded list: the packs, profiles and runbooks
// on this machine become cards with their own title, size, category, tags,
// applies_to and source. A document's own metadata wins; a built-in without
// metadata falls back to the table; anything else without one is 自定义.
func TestOpsSceneCatalogueFromData(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "my-pack.json"), `{
  "schema": 1, "id": "my-pack", "title": "我的检查包", "description": "检查一条",
  "category": "加固", "tags": ["mine"],
  "applies_to": {"os": ["ubuntu"], "requires": ["openssh-server"]},
  "checks": [{"id": "my.os", "title": "发行版是 ubuntu", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(work, ".hufu", "policies", "proj-pack.json"), `{
  "schema": 1, "id": "proj-pack", "title": "仓库里的检查包",
  "checks": [{"id": "p.os", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "runbooks", "my-flow.json"), `{
  "schema": 1, "id": "my-flow", "title": "我的流程", "description": "只采集事实",
  "category": "漏洞", "tags": ["flow"], "steps": [{"name": "collect", "facts": ["os"]}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "my-prof.profile.json"), `{
  "schema": 1, "id": "my-prof", "title": "我的配置档", "description": "合跑两个包",
  "category": "合规", "packs": ["my-pack", "proj-pack"]
}`)
	writeSceneFile(t, filepath.Join(work, ".hufu", "runbooks", "proj-flow.json"), `{
  "schema": 1, "id": "proj-flow", "title": "仓库里的流程", "steps": [{"facts": ["os"]}]
}`)

	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabScenes

	byID := map[string]opsScene{}
	for _, sc := range a.ops.scenes {
		if _, dup := byID[sc.id]; dup {
			t.Fatalf("scene %q is listed twice: %+v", sc.id, a.ops.scenes)
		}
		byID[sc.id] = sc
	}

	// The custom pack: its own category, description, tags, applies_to, and
	// the user level (the only editable one).
	my, ok := byID["my-pack"]
	if !ok {
		t.Fatalf("the custom pack is not a scene: %+v", a.ops.scenes)
	}
	if my.kind != opsSceneKindPack || my.source != opsSceneSourceUser {
		t.Fatalf("my-pack = %+v, want a user-level pack", my)
	}
	if my.title != "我的检查包" || my.desc != "检查一条" || my.category != checks.CategoryHardening || my.items != 1 {
		t.Fatalf("my-pack = %+v", my)
	}
	if len(my.tags) != 1 || my.tags[0] != "mine" || my.applies == nil ||
		my.applies.OS[0] != "ubuntu" || my.applies.Requires[0] != "openssh-server" {
		t.Fatalf("my-pack metadata = %+v", my)
	}

	// The project-level pack: listed, read-only, no metadata -> 自定义.
	proj, ok := byID["proj-pack"]
	if !ok {
		t.Fatalf("the project pack is not a scene: %+v", a.ops.scenes)
	}
	if proj.kind != opsSceneKindPack || proj.source != opsSceneSourceProject || proj.category != checks.CategoryCustom {
		t.Fatalf("proj-pack = %+v, want a read-only project pack under 自定义", proj)
	}

	// Profiles are scenes too (they run several packs together).
	prof, ok := byID["my-prof"]
	if !ok || prof.kind != opsSceneKindProfile || prof.source != opsSceneSourceUser || prof.items != 2 {
		t.Fatalf("my-prof = %+v ok=%v", prof, ok)
	}
	if prof.category != checks.CategoryCompliance || prof.desc != "合跑两个包" {
		t.Fatalf("my-prof metadata = %+v", prof)
	}

	// The custom runbook carries its own metadata; the project-level one falls
	// back to 自定义.
	myFlow, ok := byID["my-flow"]
	if !ok || myFlow.kind != opsSceneKindRunbook || myFlow.source != opsSceneSourceUser ||
		myFlow.category != checks.CategoryVuln || len(myFlow.tags) != 1 || myFlow.desc != "只采集事实" {
		t.Fatalf("my-flow = %+v ok=%v", myFlow, ok)
	}
	projFlow, ok := byID["proj-flow"]
	if !ok || projFlow.kind != opsSceneKindRunbook || projFlow.source != opsSceneSourceProject ||
		projFlow.category != checks.CategoryCustom {
		t.Fatalf("proj-flow = %+v ok=%v", projFlow, ok)
	}

	// The built-ins carry no metadata in their files: their category and one
	// sentence come from the fallback table, and their title and size from the
	// file. The *-post packs are the runbooks' closing re-checks, no cards.
	for id, wantCat := range map[string]string{
		"cve-baseline":    checks.CategoryVuln,
		"dengbao-l3":      checks.CategoryCompliance,
		"ssh-baseline":    checks.CategoryPatrol,
		"net-firewall":    checks.CategoryPatrol,
		"ssh-hardening":   checks.CategoryHardening,
		"openssh-upgrade": checks.CategoryUpgrade,
		"cve-remediate":   checks.CategoryVuln,
		"account-rotate":  checks.CategoryAccount,
	} {
		sc, ok := byID[id]
		if !ok {
			t.Errorf("built-in scene %q is missing: %+v", id, a.ops.scenes)
			continue
		}
		if sc.source != opsSceneSourceBuiltin {
			t.Errorf("built-in scene %q source = %q", id, sc.source)
		}
		if sc.category != wantCat {
			t.Errorf("built-in scene %q category = %q, want %q", id, sc.category, wantCat)
		}
		if sc.title == "" || sc.title == id || sc.descText() == "" || sc.items == 0 {
			t.Errorf("built-in scene %q = %+v", id, sc)
		}
	}
	for _, hidden := range []string{"ssh-hardening-post", "ssh-upgrade-post"} {
		if _, ok := byID[hidden]; ok {
			t.Errorf("the closing re-check pack %q is a scene card", hidden)
		}
		// It stays selectable in 巡检.
		found := false
		for _, name := range a.ops.packs {
			if name == hidden {
				found = true
			}
		}
		if !found {
			t.Errorf("the closing re-check pack %q disappeared from the 巡检 pack list", hidden)
		}
	}

	// The source markers the cards and the detail panel show.
	for source, want := range map[string]string{
		opsSceneSourceBuiltin: "内置",
		opsSceneSourceUser:    "自定义",
		opsSceneSourceProject: "工作区",
	} {
		if got := opsSceneSourceLabel(source); got != want {
			t.Errorf("source label %q = %q, want %q", source, got, want)
		}
	}
	if got := opsSceneSourcePill(opsSceneSourceBuiltin); got != "内置·只读" {
		t.Errorf("built-in pill = %q", got)
	}
	if got := opsSceneSourcePill(opsSceneSourceProject); got != "工作区·只读" {
		t.Errorf("project pill = %q", got)
	}
	if got := opsSceneSourcePill(opsSceneSourceUser); got != "自定义" {
		t.Errorf("user pill = %q", got)
	}

	// A profile scene runs through 巡检 with the profile flag set: the same
	// checkup path, with that profile as the target.
	a.opsSceneRun(byID["my-prof"])
	if a.ops.tab != opsTabChecks || a.ops.target != "my-prof" || !a.ops.targetProfile || a.ops.findingsFor != "my-prof" {
		t.Fatalf("profile scene run: tab=%q target=%q profile=%v for=%q",
			a.ops.tab, a.ops.target, a.ops.targetProfile, a.ops.findingsFor)
	}
	if a.ops.counts == nil || len(a.ops.findings) != 2 {
		t.Fatalf("the profile scene did not evaluate its two packs: counts=%v findings=%d",
			a.ops.counts, len(a.ops.findings))
	}
}

// A user-level file that shadows a built-in brings its own category: the
// document's own metadata always wins over the built-in fallback table.
func TestOpsSceneOwnCategoryWinsOverFallback(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "ssh-baseline.json"), `{
  "schema": 1, "id": "ssh-baseline", "title": "我自己覆盖的基线", "category": "体检",
  "checks": [{"id": "ssh.no-root-login", "path": "sshd.effective.PermitRootLogin", "op": "eq", "value": "no"}]
}`)
	a := opsApp(opsTab())
	stubOpsCall(a, nil)
	a.openOps()
	sc, ok := a.ops.sceneByID("ssh-baseline")
	if !ok {
		t.Fatalf("ssh-baseline is not a scene: %+v", a.ops.scenes)
	}
	if sc.category != checks.CategoryCheckup || sc.source != opsSceneSourceUser || sc.title != "我自己覆盖的基线" {
		t.Fatalf("shadowed scene = %+v, want the user file's own category and title", sc)
	}
}

// The category chips are 全部 plus the categories the catalogue really has;
// the search box narrows by title, id, tag or category, and an empty result
// says so.
func TestOpsSceneFilterAndSearch(t *testing.T) {
	a, home, _, _ := sceneApp(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "alpha-pack.json"), `{
  "schema": 1, "id": "alpha-pack", "title": "阿尔法检查", "description": "带标签的检查包",
  "category": "体检", "tags": ["alpha"],
  "checks": [{"id": "a.os", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	a.opsReloadScenes()

	// The categories present, in the vocabulary's order: the custom pack adds
	// 体检; nothing is 自定义 yet.
	wantCats := []string{
		checks.CategoryCheckup, checks.CategoryPatrol, checks.CategoryCompliance,
		checks.CategoryUpgrade, checks.CategoryVuln, checks.CategoryHardening, checks.CategoryAccount,
	}
	gotCats := a.ops.sceneCategories()
	if strings.Join(gotCats, ",") != strings.Join(wantCats, ",") {
		t.Fatalf("categories = %v, want %v", gotCats, wantCats)
	}

	tt := ui.NewTester(a.opsWindowView, 1200, 3000)
	tt.Frame()
	for _, cat := range append([]string{"全部"}, wantCats...) {
		if !opsExactLabel(tt, tr(cat)) {
			t.Fatalf("the filter chips miss %q: %v", tr(cat), tt.Texts())
		}
	}
	// 自定义 is not in the vocabulary's own chips: no scene has it, and the
	// sceneCategories() check above is what keeps the chip list honest (the
	// word 自定义 does appear as a card's source marker).

	// Clicking 合规 leaves only the dengbao-l3 card.
	if err := tt.Click(tr(checks.CategoryCompliance)); err != nil {
		t.Fatalf("click the 合规 chip: %v", err)
	}
	tt.Frame()
	if a.ops.sceneCat != checks.CategoryCompliance {
		t.Fatalf("sceneCat = %q after clicking the chip", a.ops.sceneCat)
	}
	if !tt.HasText("等保 2.0 三级 · 主机与 OpenSSH 基线") {
		t.Fatalf("the 合规 card disappeared: %v", tt.Texts())
	}
	if tt.HasText("OpenSSH 与基础主机基线") || tt.HasText("OpenSSH 加固（单机）") {
		t.Fatalf("the chips do not filter the cards: %v", tt.Texts())
	}
	if n := len(a.ops.visibleScenes()); n != 1 {
		t.Fatalf("visibleScenes under 合规 = %d, want 1", n)
	}

	// 全部 brings every card back.
	if err := tt.Click(tr("全部")); err != nil {
		t.Fatalf("click 全部: %v", err)
	}
	tt.Frame()
	if a.ops.sceneCat != "" {
		t.Fatalf("sceneCat = %q after 全部", a.ops.sceneCat)
	}
	if n := len(a.ops.visibleScenes()); n != len(a.ops.scenes) {
		t.Fatalf("visibleScenes under 全部 = %d, want %d", n, len(a.ops.scenes))
	}

	// The search box: type into it like a human does.
	if err := tt.Click(tr("搜索场景")); err != nil {
		t.Fatalf("focus the search box: %v", err)
	}
	tt.Frame()
	tt.Type("cve")
	tt.Frame()
	if a.ops.sceneQuery != "cve" {
		t.Fatalf("sceneQuery = %q after typing, want cve", a.ops.sceneQuery)
	}
	// "cve" matches two scenes: the cve-baseline pack and the cve-remediate
	// runbook, packs sorting before runbooks. Everything else is filtered out.
	vis := a.ops.visibleScenes()
	var visIDs []string
	for _, sc := range vis {
		visIDs = append(visIDs, sc.id)
	}
	if strings.Join(visIDs, ",") != "cve-baseline,cve-remediate" {
		t.Fatalf("search cve = %v, want cve-baseline and cve-remediate", visIDs)
	}
	if tt.HasText("OpenSSH 与基础主机基线") {
		t.Fatalf("the search did not filter the cards: %v", tt.Texts())
	}

	// Search by tag (the custom pack's own) and by id, and a query that
	// matches nothing shows the empty state.
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"alpha", []string{"alpha-pack"}},
		{"net-firewall", []string{"net-firewall"}},
		{"sshd_config", []string{"ssh-hardening"}}, // the fallback sentence
		{"加固", []string{"ssh-hardening"}},
		{"体检", []string{"alpha-pack"}},
	} {
		a.ops.sceneQuery = c.query
		tt.Frame()
		var ids []string
		for _, sc := range a.ops.visibleScenes() {
			ids = append(ids, sc.id)
		}
		for _, want := range c.want {
			found := false
			for _, id := range ids {
				if id == want {
					found = true
				}
			}
			if !found {
				t.Errorf("search %q left out %q: %v", c.query, want, ids)
			}
		}
	}
	a.ops.sceneQuery = "zzz-nothing"
	tt.Frame()
	if len(a.ops.visibleScenes()) != 0 {
		t.Fatalf("search zzz-nothing = %+v, want nothing", a.ops.visibleScenes())
	}
	if !tt.HasText("这个筛选下没有场景") {
		t.Fatalf("the empty search state is missing: %v", tt.Texts())
	}
	// A category filter and a search combine: 巡检 leaves the two patrol packs.
	a.ops.sceneCat = checks.CategoryPatrol
	a.ops.sceneQuery = ""
	tt.Frame()
	for _, sc := range a.ops.visibleScenes() {
		if sc.category != checks.CategoryPatrol {
			t.Fatalf("category + search left %q (%s)", sc.id, sc.category)
		}
	}
	if len(a.ops.visibleScenes()) < 2 {
		t.Fatalf("巡检 has %d scenes, want ssh-baseline and net-firewall", len(a.ops.visibleScenes()))
	}
}

// A finished run updates the scene's 上次运行 — verdict and time — and is
// written to ~/.hufu-ssh/ops-status.json, so a fresh window on the same home
// still shows it. A status file of the old shape (a bare timestamp) loads too.
func TestOpsSceneLastRunPersists(t *testing.T) {
	a, home, _, _ := sceneApp(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "runbooks", "dry-ok.json"), `{
  "schema": 1, "id": "dry-ok", "title": "只采集事实的流程", "description": "只采集事实",
  "steps": [{"name": "collect", "facts": ["os"]}]
}`)
	a.opsReloadScenes()

	tt := ui.NewTester(a.opsWindowView, 1200, 3000)
	tt.Frame()
	// Run the ssh-baseline check scene through its 运行 button: the golden host
	// fails it, so the verdict is 有风险.
	if err := tt.Click("运行：OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click 运行 of ssh-baseline: %v", err)
	}
	tt.Frame()
	run, ok := a.ops.sceneRun("prod", "ssh-baseline")
	if !ok || run.Verdict != opsSceneVerdictFail || run.At.IsZero() || run.Dry {
		t.Fatalf("last run after 体检 = %+v ok=%v", run, ok)
	}
	// The status file carries it under scenes.<host>.<scene id>.
	statusPath, err := opsStatusPath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(statusPath)
	if err != nil {
		t.Fatalf("the status file was not written: %v", err)
	}
	var doc struct {
		Version int `json:"version"`
		Scenes  map[string]map[string]struct {
			At      time.Time `json:"at"`
			Verdict string    `json:"verdict"`
			Dry     bool      `json:"dry"`
		} `json:"scenes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("status file: %v\n%s", err, raw)
	}
	if doc.Version != opsStatusVersion {
		t.Errorf("status version = %d, want %d", doc.Version, opsStatusVersion)
	}
	rec := doc.Scenes["prod"]["ssh-baseline"]
	if rec.Verdict != opsSceneVerdictFail || rec.At.IsZero() {
		t.Fatalf("persisted scene run = %+v\n%s", rec, raw)
	}

	// A fresh window on the same home reads it back and says it on the card.
	a2 := opsApp(opsTab())
	stubOpsCall(a2, nil)
	a2.openOps()
	a2.ops.tab = opsTabScenes
	run2, ok := a2.ops.sceneRun("prod", "ssh-baseline")
	if !ok || run2.Verdict != opsSceneVerdictFail || !run2.At.Equal(run.At) {
		t.Fatalf("a fresh window read %+v ok=%v, want %+v", run2, ok, run)
	}
	tt2 := ui.NewTester(a2.opsWindowView, 1200, 3000)
	tt2.Frame()
	if !tt2.HasText("上次运行：有风险 · ") {
		t.Fatalf("the card lost its last run after a restart: %v", tt2.Texts())
	}

	// A runbook dry run records its verdict and the dry-run marker too.
	a2.ops.tab = opsTabScenes
	tt2.Frame()
	if err := tt2.Click("运行：只采集事实的流程"); err != nil {
		t.Fatalf("click 运行 of the runbook scene: %v", err)
	}
	tt2.Frame()
	if a2.ops.rbSel != "dry-ok" || a2.ops.rb == nil {
		t.Fatalf("the runbook scene did not open the preview: rbSel=%q", a2.ops.rbSel)
	}
	a2.opsRunbookStart(true)
	tt2.Frame()
	run, ok = a2.ops.sceneRun("prod", "dry-ok")
	if !ok || !run.Dry || run.Verdict != opsSceneVerdictOK {
		t.Fatalf("last run of the runbook dry run = %+v ok=%v", run, ok)
	}
	a3 := opsApp(opsTab())
	stubOpsCall(a3, nil)
	a3.openOps()
	a3.ops.tab = opsTabScenes
	tt3 := ui.NewTester(a3.opsWindowView, 1200, 3000)
	tt3.Frame()
	if !tt3.HasText("上次运行：完成（试运行） · ") {
		t.Fatalf("the runbook card lost its dry-run verdict after a restart: %v", tt3.Texts())
	}

	// A v1 status file (a bare timestamp per scene) still loads: the time is
	// shown without inventing a verdict.
	old := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	writeSceneFile(t, statusPath, `{"version":1,"hosts":{},"scenes":{"prod":{"ssh-baseline":"`+old.Format(time.RFC3339)+`"}}}`)
	a4 := opsApp(opsTab())
	stubOpsCall(a4, nil)
	a4.openOps()
	a4.ops.tab = opsTabScenes
	run, ok = a4.ops.sceneRun("prod", "ssh-baseline")
	if !ok || !run.At.Equal(old) {
		t.Fatalf("a v1 status file read %+v ok=%v, want the timestamp %s", run, ok, old)
	}
	sc, _ := a4.ops.sceneByID("ssh-baseline")
	if run.Verdict != "" {
		t.Errorf("a v1 record invented a verdict: %+v", run)
	}
	line := opsSceneRunLine(sc, run)
	if !strings.HasPrefix(line, "上次运行：") || strings.Contains(line, " · ") {
		t.Errorf("a v1 record's line = %q, want the time only", line)
	}
}

// Expanding a card shows its definition: a pack lists every check (id, title,
// severity, operator, value) and the raw JSON; a profile lists the packs it
// runs; a runbook reuses the 整改 page's full definition (steps, the dry-run
// and real scripts, on_failure, raw JSON). The source pill marks read-only.
func TestOpsSceneDetailShowsDefinition(t *testing.T) {
	a, home, orig, seen := sceneApp(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "detail-pack.json"), `{
  "schema": 1, "id": "detail-pack", "title": "明细检查包", "description": "带标签与适用项",
  "category": "自定义", "tags": ["mine-tag"],
  "applies_to": {"os": ["ubuntu"], "requires": ["openssh-server"]},
  "checks": [{"id": "d.one", "title": "发行版是 ubuntu", "severity": "high", "path": "os.id", "op": "eq", "value": "ubuntu"}]
}`)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "detail-prof.profile.json"), `{
  "schema": 1, "id": "detail-prof", "title": "明细配置档", "packs": ["detail-pack"]
}`)
	a.opsReloadScenes()
	tt := ui.NewTester(a.opsWindowView, 1200, 5000)
	tt.Frame()

	// A built-in pack: a click on the card title expands it.
	if err := tt.Click("OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("click the pack card: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "ssh-baseline" {
		t.Fatalf("sceneSel = %q after clicking the card", a.ops.sceneSel)
	}
	for _, want := range []string{
		"内置·只读",
		"检查项",
		"ssh.no-root-login — 禁止 root 直接登录 · 级别 high · sshd.effective.PermitRootLogin eq no",
		"原始 JSON",
		`"id": "ssh-baseline"`,
		"复制为自定义",
	} {
		if !tt.HasText(want) {
			t.Errorf("the pack detail is missing %q", want)
		}
	}
	// A built-in pack is read-only: no 编辑 / 删除 buttons, and the actions
	// refuse it.
	if _, ok := tt.Find("编辑"); ok {
		t.Fatalf("a built-in pack offers 编辑: %v", tt.Texts())
	}
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a built-in pack offers 删除: %v", tt.Texts())
	}
	a.opsPackEdit()
	if a.ops.packEdit != nil || !strings.Contains(a.ops.packErr, "只能编辑或删除") {
		t.Fatalf("editing a built-in pack opened the editor: %+v err=%q", a.ops.packEdit, a.ops.packErr)
	}
	a.opsPackAskDelete()
	if a.ops.packDel || a.ops.packErr == "" {
		t.Fatalf("deleting a built-in pack was armed: packDel=%v err=%q", a.ops.packDel, a.ops.packErr)
	}
	// The refused actions left a message on screen: re-render before clicking.
	tt.Frame()
	// Collapsing the detail is one click too.
	if err := tt.Click("收起：OpenSSH 与基础主机基线"); err != nil {
		t.Fatalf("collapse the pack detail: %v", err)
	}
	tt.Frame()
	if a.ops.sceneSel != "" {
		t.Fatalf("sceneSel = %q after collapsing", a.ops.sceneSel)
	}

	// A custom pack: metadata rows, the check line and the editable actions.
	a.opsSceneToggle("detail-pack")
	tt.Frame()
	for _, want := range []string{
		"自定义",
		"带标签与适用项",
		"标签",
		"mine-tag",
		"适用系统：ubuntu",
		"依赖：openssh-server",
		"d.one — 发行版是 ubuntu · 级别 high · os.id eq ubuntu",
		"复制为自定义", "编辑", "删除",
	} {
		if !tt.HasText(want) {
			t.Errorf("the custom pack detail is missing %q", want)
		}
	}

	// A profile: the packs it runs together, read-only in the window.
	a.opsSceneToggle("detail-prof")
	tt.Frame()
	for _, want := range []string{"明细配置档", "包含的策略包", "明细检查包（detail-pack）", "原始 JSON", "自定义"} {
		if !tt.HasText(want) {
			t.Errorf("the profile detail is missing %q", want)
		}
	}
	// A runbook scene reuses the 整改 page's full definition: the step list,
	// args, the scripts the dry run and the real run execute, the check pack,
	// on_failure and the raw JSON — every line of
	// runbook.StepScript(runbook.PlanStep(…)) is on screen.
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	for _, want := range []string{
		"内置·只读",
		"参数（args）",
		`"path": "/etc/ssh/sshd_config"`,
		`"key": "PermitRootLogin"`,
		"试运行会执行的脚本",
		"真实运行会执行的脚本",
		"sshd -t",
		"检查包",
		"hardening.no-root-login",
		"失败处理（on_failure）：rollback（失败时回滚已执行的步骤）",
		"原始 JSON",
		`"on_failure": "rollback"`,
	} {
		if !tt.HasText(want) {
			t.Errorf("the runbook scene detail is missing %q: %v", want, tt.Texts())
		}
	}
	rb, err := runbook.LoadByName("ssh-hardening")
	if err != nil {
		t.Fatal(err)
	}
	var safeStep runbook.Step
	for _, s := range rb.Steps {
		if s.Safe == "ssh_safe_config_set" {
			safeStep = s
			break
		}
	}
	if safeStep.Safe == "" {
		t.Fatal("the fixture runbook lost its safe step")
	}
	for _, dryRun := range []bool{true, false} {
		spec, err := runbook.PlanStep(safeStep, a.ops.host, dryRun)
		if err != nil {
			t.Fatalf("PlanStep(dry=%v): %v", dryRun, err)
		}
		for _, line := range strings.Split(runbook.StepScript(spec), "\n") {
			if line == "" {
				continue
			}
			if !tt.HasText(line) {
				t.Errorf("the scene's runbook preview (dry=%v) misses the script line the executor would send: %q", dryRun, line)
			}
		}
	}
	// The very same function the 整改 page calls renders both: the scene
	// detail is not a second renderer.
	if _, err := os.Stat(filepath.Join(orig, "ops_fix.go")); err != nil {
		t.Fatalf("the test is not running inside internal/gui: %v", err)
	}
	// Expanding a card never reaches the host.
	if len(*seen) != 0 {
		t.Fatalf("opening a definition reached the host: %+v", *seen)
	}
}

// 新建自定义策略包 / 复制为自定义 / 编辑 / 删除: a valid pack saves into
// ~/.hufu-ssh/policies/<id>.json (never the project level), an invalid one is
// refused in Chinese and written nowhere, and only the flat user-level file
// can be edited or deleted.
func TestOpsCustomPackNewSaveValidateAndRun(t *testing.T) {
	a, home, _, seen := sceneApp(t)
	userPath := filepath.Join(home, ".hufu-ssh", "policies", "my-new-pack.json")
	tt := ui.NewTester(a.opsWindowView, 1200, 3000)
	tt.Frame()

	if err := tt.Click("新建自定义策略包"); err != nil {
		t.Fatalf("click 新建自定义策略包: %v", err)
	}
	tt.Frame()
	ed := a.ops.packEdit
	if ed == nil || ed.mode != "new" {
		t.Fatalf("the editor did not open: %+v", ed)
	}
	if !strings.Contains(ed.text, `"custom-pack"`) || !strings.Contains(ed.text, `"checks"`) {
		t.Fatalf("the new-pack template is not a valid starting point:\n%s", ed.text)
	}

	// Invalid JSON: Chinese error, editor stays open, nothing on disk.
	ed.text = `{"schema": 1, "id": "my-new-pack", `
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit == nil || !strings.Contains(a.ops.packEdit.err, "JSON 解析失败") {
		t.Fatalf("bad JSON error = %+v", a.ops.packEdit)
	}
	if !tt.HasText("JSON 解析失败") {
		t.Fatalf("the JSON error is not on screen: %v", tt.Texts())
	}
	if _, err := os.Stat(userPath); err == nil {
		t.Fatal("invalid JSON was written to disk")
	}

	// Validation refusals, each in Chinese and none written.
	bad := map[string]string{
		"策略包没有检查项":        `{"schema":1,"id":"my-new-pack","checks":[]}`,
		"未知的分类":           `{"schema":1,"id":"my-new-pack","category":"security","checks":[{"id":"a","path":"os.id"}]}`,
		"元数据不能包含 NUL":     "{\"schema\":1,\"id\":\"my-new-pack\",\"tags\":[\"a\\nb\"],\"checks\":[{\"id\":\"a\",\"path\":\"os.id\"}]}",
		"元数据超长":           `{"schema":1,"id":"my-new-pack","description":"` + strings.Repeat("长", checks.MaxDescriptionRunes+1) + `","checks":[{"id":"a","path":"os.id"}]}`,
		"标签或适用项不能为空":      `{"schema":1,"id":"my-new-pack","tags":["  "],"checks":[{"id":"a","path":"os.id"}]}`,
		"标签或适用项太多":        `{"schema":1,"id":"my-new-pack","tags":["a","b","c","d","e","f","g","h","i","j","k","l","m"],"checks":[{"id":"a","path":"os.id"}]}`,
		"有检查项缺少 id":       `{"schema":1,"id":"my-new-pack","checks":[{"path":"os.id"}]}`,
		"检查项 id 重复":       `{"schema":1,"id":"my-new-pack","checks":[{"id":"a","path":"os.id"},{"id":"a","path":"os.kernel"}]}`,
		"每条检查只能填":         `{"schema":1,"id":"my-new-pack","checks":[{"id":"a"}]}`,
		"未知的比较符":          `{"schema":1,"id":"my-new-pack","checks":[{"id":"a","path":"os.id","op":"between"}]}`,
		"策略包 id 不合法":      `{"schema":1,"id":"../evil","checks":[{"id":"a","path":"os.id"}]}`,
		"schema 版本比当前程序新": `{"schema":9,"id":"my-new-pack","checks":[{"id":"a","path":"os.id"}]}`,
	}
	for want, body := range bad {
		a.ops.packEdit = &opsPackEditor{mode: "new", text: body}
		a.opsPackSave()
		if a.ops.packEdit == nil || !strings.Contains(a.ops.packEdit.err, want) {
			t.Fatalf("body %s: error = %+v, want %q", body, a.ops.packEdit, want)
		}
		if _, err := os.Stat(userPath); err == nil {
			t.Fatalf("body %s was written to disk", body)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".hufu-ssh", "evil.json")); err == nil {
		t.Fatal("a path-like id escaped the policies directory")
	}

	// A valid document saves into the user directory, the catalogue gains the
	// scene, and it runs like a built-in pack.
	a.ops.packEdit = &opsPackEditor{mode: "new", text: `{
  "schema": 1,
  "id": "my-new-pack",
  "title": "我的新检查包",
  "description": "检查发行版",
  "category": "自定义",
  "tags": ["mine"],
  "applies_to": {"os": ["ubuntu"]},
  "checks": [
    {"id": "my.os", "title": "发行版是 ubuntu", "severity": "high", "path": "os.id", "op": "eq", "value": "ubuntu"}
  ]
}`}
	// Frame after changing the editor so the save button is measured on the
	// current layout.
	tt.Frame()
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit != nil {
		t.Fatalf("the editor stayed open after a valid save: %+v", a.ops.packEdit)
	}
	if _, err := os.Stat(userPath); err != nil {
		t.Fatalf("the saved file is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(".", ".hufu", "policies", "my-new-pack.json")); err == nil {
		t.Fatal("the save touched the project level ./.hufu/policies")
	}
	if a.ops.sceneSel != "my-new-pack" {
		t.Fatalf("after save: sceneSel = %q", a.ops.sceneSel)
	}
	sc, ok := a.ops.sceneByID("my-new-pack")
	if !ok || sc.source != opsSceneSourceUser || sc.category != checks.CategoryCustom || sc.title != "我的新检查包" {
		t.Fatalf("the saved pack's scene = %+v ok=%v", sc, ok)
	}
	if !tt.HasText("已保存自定义策略包 my-new-pack：") || !tt.HasText("自定义") {
		t.Fatalf("the saved pack / message is not on screen: %v", tt.Texts())
	}
	found := false
	for _, name := range a.ops.packs {
		if name == "my-new-pack" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the 巡检 pack list did not gain the saved pack: %v", a.ops.packs)
	}

	// It runs through the same 体检 path: click its 运行 button on the scene
	// page (the saved card is expanded, the button is on the card).
	*seen = nil
	a.ops.tab = opsTabScenes
	tt.Frame()
	if err := tt.Click("运行：我的新检查包"); err != nil {
		t.Fatalf("click 运行 of the saved pack: %v", err)
	}
	tt.Frame()
	if a.ops.tab != opsTabChecks || a.ops.target != "my-new-pack" || a.ops.targetProfile {
		t.Fatalf("the saved pack did not run: tab=%q target=%q", a.ops.tab, a.ops.target)
	}
	if a.ops.counts == nil || a.ops.findingsFor != "my-new-pack" || len(*seen) != 1 {
		t.Fatalf("the saved pack's 体检: counts=%v for=%q requests=%d", a.ops.counts, a.ops.findingsFor, len(*seen))
	}
}

// 复制为自定义 seeds the editor with the selected pack under a fresh id
// (<id>-custom, then -2 …), saving it never overwrites the built-in, and the
// repository's embedded file stays exactly as it was.
func TestOpsPackCopyBuiltinCreatesFreshID(t *testing.T) {
	a, home, orig, _ := sceneApp(t)
	embedded := filepath.Join(orig, "..", "checks", "packs", "ssh-baseline.json")
	before, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatalf("read the embedded fixture: %v", err)
	}
	a.opsSceneToggle("ssh-baseline")
	tt := ui.NewTester(a.opsWindowView, 1200, 7000)
	tt.Frame()
	if err := tt.Click("复制为自定义"); err != nil {
		t.Fatalf("click 复制为自定义: %v", err)
	}
	tt.Frame()
	ed := a.ops.packEdit
	if ed == nil || ed.mode != "copy" {
		t.Fatalf("the copy editor did not open: %+v", ed)
	}
	if !strings.Contains(ed.text, `"id": "ssh-baseline-custom"`) {
		t.Fatalf("the copy does not default to <id>-custom:\n%s", ed.text)
	}
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	custom := filepath.Join(home, ".hufu-ssh", "policies", "ssh-baseline-custom.json")
	if _, err := os.Stat(custom); err != nil {
		t.Fatalf("the copy was not saved: %v", err)
	}
	// The built-in is still the embedded one and the repository file is as it was.
	e, ok := a.ops.sceneByID("ssh-baseline")
	if !ok || e.source != opsSceneSourceBuiltin {
		t.Fatalf("ssh-baseline scene after copy = %+v ok=%v, want still built-in", e, ok)
	}
	after, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("复制为自定义 changed the repository's embedded pack file")
	}
	sc, ok := a.ops.sceneByID("ssh-baseline-custom")
	if !ok || sc.source != opsSceneSourceUser || sc.kind != opsSceneKindPack {
		t.Fatalf("the copied pack is not a custom scene: %+v ok=%v", sc, ok)
	}
	// Copying again picks the next free id instead of replacing the last copy.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	a.opsPackCopy()
	if a.ops.packEdit == nil || !strings.Contains(a.ops.packEdit.text, `"id": "ssh-baseline-custom-2"`) {
		t.Fatalf("the second copy did not take the next id: %+v", a.ops.packEdit)
	}
}

// 编辑 / 删除 exist only for a custom pack in ~/.hufu-ssh/policies: a built-in
// pack, a project-level one and a directory-shaped one have neither button and
// the actions refuse them; a delete needs the confirmation first.
func TestOpsPackEditAndDeleteOnlyUserDir(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	proj := filepath.Join(work, ".hufu", "policies", "proj-pack.json")
	writeSceneFile(t, proj, `{"schema":1,"id":"proj-pack","title":"工作区的包","checks":[{"id":"a","path":"os.id"}]}`)
	dirPack := filepath.Join(home, ".hufu-ssh", "policies", "dirpack", "checks.json")
	writeSceneFile(t, dirPack, `{"schema":1,"id":"dirpack","title":"目录形包","checks":[{"id":"a","path":"os.id"}]}`)
	userDir := filepath.Join(home, ".hufu-ssh", "policies")
	writeSceneFile(t, filepath.Join(userDir, "mine.json"), `{"schema":1,"id":"mine","title":"我的包","category":"自定义","checks":[{"id":"a","path":"os.id","op":"eq","value":"ubuntu"}]}`)

	a := opsApp(opsTab())
	stubOpsCall(a, nil)
	a.openOps()
	a.ops.tab = opsTabScenes
	tt := ui.NewTester(a.opsWindowView, 1200, 4000)
	tt.Frame()

	// Built-in: read-only, no 编辑 / 删除, and the actions refuse it.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	if _, ok := tt.Find("编辑"); ok {
		t.Fatalf("a built-in pack offers 编辑: %v", tt.Texts())
	}
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a built-in pack offers 删除: %v", tt.Texts())
	}
	a.opsPackAskDelete()
	if a.ops.packDel || !strings.Contains(a.ops.packErr, "只能删除") {
		t.Fatalf("deleting a built-in pack was armed: packDel=%v err=%q", a.ops.packDel, a.ops.packErr)
	}
	a.opsPackEdit()
	if a.ops.packEdit != nil || !strings.Contains(a.ops.packErr, "只能编辑") {
		t.Fatalf("editing a built-in pack opened the editor: %+v err=%q", a.ops.packEdit, a.ops.packErr)
	}
	if _, err := checks.LoadPack("ssh-baseline"); err != nil {
		t.Fatalf("the built-in pack is gone: %v", err)
	}

	// Project level and directory-shaped: listed and readable, not writable.
	for _, id := range []string{"proj-pack", "dirpack"} {
		a.opsSceneToggle("")
		a.opsSceneToggle(id)
		tt.Frame()
		if _, ok := tt.Find("编辑"); ok {
			t.Errorf("%s offers 编辑", id)
		}
		if _, ok := tt.Find("删除"); ok {
			t.Errorf("%s offers 删除", id)
		}
		a.opsPackAskDelete()
		if a.ops.packDel {
			t.Errorf("deleting %s was armed", id)
		}
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("the project-level file was removed: %v", err)
	}
	if _, err := os.Stat(dirPack); err != nil {
		t.Fatalf("the directory-shaped pack was removed: %v", err)
	}

	// A custom pack: 编辑 opens the document, saving updates it in place.
	a.opsSceneToggle("")
	a.opsSceneToggle("mine")
	tt.Frame()
	if _, ok := tt.Find("编辑"); !ok {
		t.Fatalf("a custom pack does not offer 编辑: %v", tt.Texts())
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit == nil || a.ops.packEdit.mode != "edit" || !strings.Contains(a.ops.packEdit.text, `"id": "mine"`) {
		t.Fatalf("the edit editor = %+v", a.ops.packEdit)
	}
	a.ops.packEdit.text = strings.Replace(a.ops.packEdit.text, "我的包", "改过的包", 1)
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if _, err := os.Stat(filepath.Join(userDir, "mine.json")); err != nil {
		t.Fatalf("the edited pack is missing: %v", err)
	}
	if sc, ok := a.ops.sceneByID("mine"); !ok || sc.title != "改过的包" {
		t.Fatalf("the edited pack's scene = %+v ok=%v", sc, ok)
	}

	// 删除 asks first; 取消 keeps the file, 确认删除 removes it and its card.
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !a.ops.packDel || !tt.HasText("确认删除自定义策略包 mine？删除后不能恢复。") {
		t.Fatalf("the delete confirmation is missing: packDel=%v %v", a.ops.packDel, tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if a.ops.packDel {
		t.Fatal("取消 left the delete armed")
	}
	if _, err := os.Stat(filepath.Join(userDir, "mine.json")); err != nil {
		t.Fatalf("取消 removed the file: %v", err)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	tt.Frame()
	if _, err := os.Stat(filepath.Join(userDir, "mine.json")); err == nil {
		t.Fatal("确认删除 left the file on disk")
	}
	if _, ok := a.ops.sceneByID("mine"); ok {
		t.Fatalf("the deleted pack is still a scene: %+v", a.ops.scenes)
	}
	if !tt.HasText("已删除自定义策略包 mine") {
		t.Fatalf("the delete message is missing: %v", tt.Texts())
	}
}

// lang_ops_scenario.go only adds keys the shared catalog does not already
// have, and never contradicts another lang file: two different English texts
// for one key would silently lose to whichever init() ran first, and a second
// copy of the same text is a redundant key that belongs in the older file
// (the same guard TestOpsLangCoversEveryTrInSource carries for
// lang_ops_bench.go).
func TestOpsScenarioLangFileHasNoConflicts(t *testing.T) {
	entryRe := regexp.MustCompile(`"((?:[^"\\]|\\.)*)":\s+"((?:[^"\\]|\\.)*)"`)
	ownSrc, err := os.ReadFile("lang_ops_scenario.go")
	if err != nil {
		t.Fatalf("read lang_ops_scenario.go: %v", err)
	}
	own := map[string]string{}
	for _, m := range entryRe.FindAllStringSubmatch(string(ownSrc), -1) {
		own[m[1]] = m[2]
	}
	if len(own) == 0 {
		t.Fatal("no entry found in lang_ops_scenario.go; the scan is broken")
	}
	others, err := filepath.Glob("lang*.go")
	if err != nil {
		t.Fatalf("glob lang*.go: %v", err)
	}
	for _, f := range others {
		if f == "lang_ops_scenario.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		text, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		for _, m := range entryRe.FindAllStringSubmatch(string(text), -1) {
			en, ok := own[m[1]]
			if !ok {
				continue
			}
			if en != m[2] {
				t.Errorf("lang_ops_scenario.go translates %q as %q, but %s already says %q", m[1], en, f, m[2])
			} else {
				t.Errorf("lang_ops_scenario.go repeats %q (%q), which %s already translates", m[1], en, f)
			}
		}
	}
}

// opsRectsOverlap reports whether two rects share any area.
func opsRectsOverlap(a, b ui.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// The scene page at both window sizes: no card leaves the window sideways and
// no two cards overlap; an expanded pack detail fits the width too.
func TestOpsSceneLayoutBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _, _, _ := sceneApp(t)
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()
		var rects []ui.Rect
		names := []string{}
		for _, sc := range a.ops.scenes {
			r, ok := tt.Find(sc.titleText())
			if !ok {
				t.Fatalf("%dx%d: the card %q is not in the tree", size.w, size.h, sc.id)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: the card %q leaves the window sideways: x=%.0f w=%.0f",
					size.w, size.h, sc.id, r.X, r.W)
			}
			for i, o := range rects {
				if opsRectsOverlap(r, o) {
					t.Errorf("%dx%d: the cards %q and %q overlap: %+v %+v",
						size.w, size.h, names[i], sc.id, o, r)
				}
			}
			rects = append(rects, r)
			names = append(names, sc.id)
		}
		// The filter chips and the search box stay on screen sideways too.
		for _, label := range []string{"全部", "合规", "搜索场景", "新建自定义策略包"} {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: %q is not in the tree", size.w, size.h, label)
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: %q leaves the window sideways: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}
		// The expanded detail panel fits the width at both sizes.
		a.opsSceneToggle("ssh-baseline")
		tt.Frame()
		for _, label := range []string{"内置·只读", "检查项", "复制为自定义"} {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%dx%d: the detail misses %q: %v", size.w, size.h, label, tt.Texts())
			}
			if r.X < 0 || r.X+r.W > float32(size.w) {
				t.Errorf("%dx%d: %q leaves the window sideways: x=%.0f w=%.0f", size.w, size.h, label, r.X, r.W)
			}
		}
	}
}
