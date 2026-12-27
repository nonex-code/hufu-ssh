package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// sceneApp opens the 脚本库 window with a temp home and a temp working
// directory (so the project level ./.hufu/policies and ./.hufu/runbooks are
// isolated too). It returns the app, the temp home, the repository's
// internal/gui directory (the test binary's own working directory, for reading
// the embedded fixture files) and the recorded requests of the 脚本 pane.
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
	seen := stubScript(tb, opsAnswerFacts)
	a.openOps()
	return a, home, orig, seen
}

// The catalogue is data, not a hardcoded list: the packs, profiles and runbooks
// on this machine become items with their own title, size, category, tags,
// applies_to and source. A document's own metadata wins; a built-in without
// metadata falls back to the table; anything else without one is 自定义.
func TestScriptCatalogueFromData(t *testing.T) {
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
	stubScript(tb, opsAnswerFacts)
	a.openOps()

	byID := map[string]opsScene{}
	for _, sc := range a.ops.scripts {
		if _, dup := byID[sc.id]; dup {
			t.Fatalf("script %q is listed twice: %+v", sc.id, a.ops.scripts)
		}
		byID[sc.id] = sc
	}

	// The custom pack: its own category, description, tags, applies_to, and
	// the user level (the only editable one).
	my, ok := byID["my-pack"]
	if !ok {
		t.Fatalf("the custom pack is not a script: %+v", a.ops.scripts)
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
		t.Fatalf("the project pack is not a script: %+v", a.ops.scripts)
	}
	if proj.kind != opsSceneKindPack || proj.source != opsSceneSourceProject || proj.category != checks.CategoryCustom {
		t.Fatalf("proj-pack = %+v, want a read-only project pack under 自定义", proj)
	}

	// Profiles are scripts too (they run several packs together).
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
	// file. The *-post packs are the runbooks' closing re-checks, no items.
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
			t.Errorf("built-in script %q is missing: %+v", id, a.ops.scripts)
			continue
		}
		if sc.source != opsSceneSourceBuiltin {
			t.Errorf("built-in script %q source = %q", id, sc.source)
		}
		if sc.category != wantCat {
			t.Errorf("built-in script %q category = %q, want %q", id, sc.category, wantCat)
		}
		if sc.title == "" || sc.title == id || sc.descText() == "" || sc.items == 0 {
			t.Errorf("built-in script %q = %+v", id, sc)
		}
	}
	for _, hidden := range []string{"ssh-hardening-post", "ssh-upgrade-post"} {
		if _, ok := byID[hidden]; ok {
			t.Errorf("the closing re-check pack %q is a script of its own", hidden)
		}
		// It stays selectable in 直接做's pack list.
		found := false
		for _, name := range a.ops.packs {
			if name == hidden {
				found = true
			}
		}
		if !found {
			t.Errorf("the closing re-check pack %q disappeared from the pack list", hidden)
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

	// A profile script runs through the 脚本 pane with the profile flag set:
	// the same assessment path, with that profile as the target.
	a.showScript(tb)
	a.scriptChoose(tb, opsSceneKindProfile, "my-prof")
	a.scriptRunChecks(tb, true)
	st := tb.scriptPane.state()
	if st.target != "my-prof" || !st.targetProfile || st.findingsFor != "my-prof" {
		t.Fatalf("profile run: target=%q profile=%v for=%q", st.target, st.targetProfile, st.findingsFor)
	}
	if st.counts == nil || len(st.findings) != 2 {
		t.Fatalf("the profile did not evaluate its two packs: counts=%v findings=%d", st.counts, len(st.findings))
	}
}

// A user-level file that shadows a built-in brings its own category: the
// document's own metadata always wins over the built-in fallback table.
func TestScriptOwnCategoryWinsOverFallback(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	writeSceneFile(t, filepath.Join(home, ".hufu-ssh", "policies", "ssh-baseline.json"), `{
  "schema": 1, "id": "ssh-baseline", "title": "我自己覆盖的基线", "category": "体检",
  "checks": [{"id": "ssh.no-root-login", "path": "sshd.effective.PermitRootLogin", "op": "eq", "value": "no"}]
}`)
	a := opsApp(opsTab())
	stubScript(opsTab(), nil)
	a.openOps()
	sc, ok := a.ops.sceneByID("ssh-baseline")
	if !ok {
		t.Fatalf("ssh-baseline is not a script: %+v", a.ops.scripts)
	}
	if sc.category != checks.CategoryCheckup || sc.source != opsSceneSourceUser || sc.title != "我自己覆盖的基线" {
		t.Fatalf("shadowed script = %+v, want the user file's own category and title", sc)
	}
}

// 新建自定义策略包 / 复制为自定义 / 编辑 / 删除: a valid pack saves into
// ~/.hufu-ssh/policies/<id>.json (never the project level), an invalid one is
// refused in Chinese and written nowhere, and the saved pack can be selected
// and run from the session's 脚本 pane.
func TestCustomPackNewSaveValidateAndRun(t *testing.T) {
	a, home, _, _ := sceneApp(t)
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
	// item, and it can be run from the 脚本 pane like a built-in pack.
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
	tt.Frame()
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.packEdit != nil {
		t.Fatalf("the editor stayed open: %+v", a.ops.packEdit)
	}
	if _, err := os.Stat(userPath); err != nil {
		t.Fatalf("the saved pack is missing: %v", err)
	}
	if !tt.HasText("已保存自定义策略包 my-new-pack") {
		t.Fatalf("the save message is missing: %v", tt.Texts())
	}
	sc, ok := a.ops.sceneByID("my-new-pack")
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser || sc.title != "我的新检查包" {
		t.Fatalf("the saved pack is not a custom script: %+v ok=%v", sc, ok)
	}
	// The expanded detail shows its definition and its raw JSON.
	if !tt.HasText("my.os") || !tt.HasText("检查项") {
		t.Fatalf("the saved pack detail is not shown: %v", tt.Texts())
	}

	// The session's 脚本 pane picks it up at once and runs it.
	tb := a.tabs[0]
	a.showScript(tb)
	a.scriptChoose(tb, opsSceneKindPack, "my-new-pack")
	a.scriptRunChecks(tb, true)
	st := tb.scriptPane.state()
	if st.findingsFor != "my-new-pack" || st.counts == nil || len(st.findings) != 1 {
		t.Fatalf("the custom pack did not run: for=%q counts=%v findings=%d", st.findingsFor, st.counts, len(st.findings))
	}
	if st.findings[0].Result != checks.Pass {
		t.Fatalf("the custom pack's check = %+v, want pass on the golden host", st.findings[0])
	}
}

// 复制为自定义 of a built-in pack opens the editor under <id>-custom and never
// touches the built-in file; copying again takes the next free id.
func TestPackCopyBuiltinCreatesFreshID(t *testing.T) {
	a, home, orig, _ := sceneApp(t)
	embedded := filepath.Join(orig, "..", "checks", "packs", "ssh-baseline.json")
	before, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatalf("read the embedded fixture: %v", err)
	}
	a.opsSceneToggle("ssh-baseline")
	tt := ui.NewTester(a.opsWindowView, 1200, 7000)
	tt.Frame()
	if err := tt.Click("复制为自定义：OpenSSH 与基础主机基线"); err != nil {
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
		t.Fatalf("ssh-baseline after copy = %+v ok=%v, want still built-in", e, ok)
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
		t.Fatalf("the copied pack is not a custom script: %+v ok=%v", sc, ok)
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
func TestPackEditAndDeleteOnlyUserDir(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	home := opsHome(t)
	proj := filepath.Join(work, ".hufu", "policies", "proj-pack.json")
	writeSceneFile(t, proj, `{"schema":1,"id":"proj-pack","title":"工作区的包","checks":[{"id":"a","path":"os.id"}]}`)
	dirPack := filepath.Join(home, ".hufu-ssh", "policies", "dirpack", "checks.json")
	writeSceneFile(t, dirPack, `{"schema":1,"id":"dirpack","title":"目录形包","checks":[{"id":"a","path":"os.id"}]}`)
	userDir := filepath.Join(home, ".hufu-ssh", "policies")
	writeSceneFile(t, filepath.Join(userDir, "mine.json"), `{"schema":1,"id":"mine","title":"我的包","category":"自定义","checks":[{"id":"a","path":"os.id","op":"eq","value":"ubuntu"}]}`)

	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, nil)
	a.openOps()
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
		t.Fatalf("the edited pack = %+v ok=%v", sc, ok)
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
		t.Fatalf("the deleted pack is still listed: %+v", a.ops.scripts)
	}
	if !tt.HasText("已删除自定义策略包 mine") {
		t.Fatalf("the delete message is missing: %v", tt.Texts())
	}
}

// ── import / export JSON ───────────────────────────────────────────────────

// 导出 JSON writes the expanded script's document under ~/.hufu-ssh/exports,
// and 导入 JSON saves a pasted runbook or pack into the user directory after
// validation (a bad document is refused in Chinese and written nowhere).
func TestScriptImportAndExportJSON(t *testing.T) {
	a, home, _, _ := sceneApp(t)
	tt := ui.NewTester(a.opsWindowView, 1200, 7000)
	tt.Frame()

	// Export the expanded built-in pack.
	a.opsSceneToggle("ssh-baseline")
	tt.Frame()
	if err := tt.Click("导出 JSON"); err != nil {
		t.Fatalf("click 导出 JSON: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出脚本 JSON：") {
		t.Fatalf("the export path is not shown: %v", tt.Texts())
	}
	path := strings.TrimPrefix(a.ops.exportMsg, "已导出脚本 JSON：")
	if !strings.HasPrefix(path, filepath.Join(home, ".hufu-ssh", "exports")) {
		t.Fatalf("export path = %q, want under ~/.hufu-ssh/exports", path)
	}
	doc := opsManifest(t, path)
	if doc["id"] != "ssh-baseline" {
		t.Fatalf("exported document id = %v", doc["id"])
	}

	// Import a pack.
	if err := tt.Click("导入 JSON"); err != nil {
		t.Fatalf("click 导入 JSON: %v", err)
	}
	tt.Frame()
	if !a.ops.importOpen {
		t.Fatal("导入 JSON did not open the editor")
	}
	// An invalid document is refused in Chinese and written nowhere.
	a.ops.importText = `{"schema":1,"id":"imported-pack","checks":[]}`
	if err := tt.Click("校验并导入"); err != nil {
		t.Fatalf("click 校验并导入: %v", err)
	}
	tt.Frame()
	if !strings.Contains(a.ops.importErr, "策略包没有检查项") {
		t.Fatalf("import error = %q", a.ops.importErr)
	}
	if _, err := os.Stat(filepath.Join(home, ".hufu-ssh", "policies", "imported-pack.json")); err == nil {
		t.Fatal("an invalid imported pack was written")
	}
	// A valid pack is saved into the user directory and selected.
	a.ops.importText = `{"schema":1,"id":"imported-pack","title":"导入的包","checks":[{"id":"a","path":"os.id","op":"eq","value":"ubuntu"}]}`
	tt.Frame()
	if err := tt.Click("校验并导入"); err != nil {
		t.Fatalf("click 校验并导入: %v", err)
	}
	tt.Frame()
	if a.ops.importOpen || a.ops.importErr != "" {
		t.Fatalf("import left open=%v err=%q", a.ops.importOpen, a.ops.importErr)
	}
	if _, err := os.Stat(filepath.Join(home, ".hufu-ssh", "policies", "imported-pack.json")); err != nil {
		t.Fatalf("the imported pack is missing: %v", err)
	}
	if sc, ok := a.ops.sceneByID("imported-pack"); !ok || sc.title != "导入的包" || sc.source != opsSceneSourceUser {
		t.Fatalf("the imported pack = %+v ok=%v", sc, ok)
	}
	if a.ops.sceneSel != "imported-pack" || !tt.HasText("已导入脚本 imported-pack") {
		t.Fatalf("the import result is not shown: sel=%q %v", a.ops.sceneSel, tt.Texts())
	}

	// Import a runbook (a document with steps).
	a.opsImportOpen()
	a.ops.importText = `{"schema":1,"id":"imported-flow","title":"导入的流程","steps":[{"name":"collect","facts":["os"]}]}`
	tt.Frame()
	if err := tt.Click("校验并导入"); err != nil {
		t.Fatalf("click 校验并导入 for a runbook: %v", err)
	}
	tt.Frame()
	if _, err := os.Stat(filepath.Join(home, ".hufu-ssh", "runbooks", "imported-flow.json")); err != nil {
		t.Fatalf("the imported runbook is missing: %v", err)
	}
	if sc, ok := a.ops.sceneByID("imported-flow"); !ok || sc.kind != opsSceneKindRunbook {
		t.Fatalf("the imported runbook = %+v ok=%v", sc, ok)
	}
	// Export the runbook document too.
	if err := tt.Click("导出 JSON"); err != nil {
		t.Fatalf("click 导出 JSON for runbook: %v", err)
	}
	tt.Frame()
	path = strings.TrimPrefix(a.ops.exportMsg, "已导出脚本 JSON：")
	doc = opsManifest(t, path)
	if doc["id"] != "imported-flow" || doc["steps"] == nil {
		t.Fatalf("exported runbook document = %v", doc)
	}
}

// ── layout of the library at both sizes ────────────────────────────────────

// opsRectsOverlap reports whether two rects share any area.
func opsRectsOverlap(a, b ui.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

var _ = json.Marshal
