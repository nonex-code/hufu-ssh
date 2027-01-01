package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// runbookEditApp opens the 脚本库 window with the canned host answer and
// returns the app, the temp home and the recorded requests of the 脚本 pane.
func runbookEditApp(t *testing.T, answer func(proto.Request) opsResult) (*App, string, *[]proto.Request) {
	t.Helper()
	home := opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubScript(tb, answer)
	a.openOps()
	return a, home, seen
}

// Expanding a runbook in the 脚本库 window shows the full definition: every
// step's kind, args (pretty JSON), the script the dry run and the real run
// would execute, the check pack's checks, the facts sections, on_failure and
// the raw JSON — and the built-in marker. Nothing is sent to the host.
func TestRunbookDetailShowsFullDefinition(t *testing.T) {
	a, _, seen := runbookEditApp(t, opsAnswerFacts)
	tt := ui.NewTester(a.opsWindowView, 1200, 5000)
	tt.Frame()
	// Collapsed: the card only.
	if tt.HasText("参数（args）") || tt.HasText("原始 JSON") {
		t.Fatalf("the full definition is shown before 查看完整定义: %v", tt.Texts())
	}
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	for _, want := range []string{
		"内置·只读",
		"参数（args）",
		`"path": "/etc/ssh/sshd_config"`,
		`"key": "PermitRootLogin"`,
		`"value": "no"`,
		"试运行会执行的脚本",
		"真实运行会执行的脚本",
		"sshd -t",
		"备份：/var/backups/hufu-ssh/sshd_config.<timestamp>",
		"采集段：os, sshd-ver, sshd-conf, sshd-files",
		"检查包",
		"hardening.no-root-login",
		"失败处理（on_failure）：rollback（失败时回滚已执行的步骤）",
		"原始 JSON",
		`"on_failure": "rollback"`,
	} {
		if !tt.HasText(want) {
			t.Errorf("the expanded definition is missing %q", want)
		}
	}
	if !tt.HasText("uname -s") {
		t.Errorf("the safe step's script preview is missing: %v", tt.Texts())
	}
	// The preview is bound to the executor's own code: every line of
	// runbook.StepScript(runbook.PlanStep(…)) is on screen, for the dry run
	// and for the real run, so the preview cannot drift from what runs.
	rb, err := runbook.LoadByName("ssh-hardening")
	if err != nil {
		t.Fatalf("load ssh-hardening: %v", err)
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
		spec, err := runbook.PlanStep(safeStep, "host", dryRun)
		if err != nil {
			t.Fatalf("PlanStep(dry=%v): %v", dryRun, err)
		}
		for _, line := range strings.Split(runbook.StepScript(spec), "\n") {
			if line == "" {
				continue
			}
			if !tt.HasText(line) {
				t.Errorf("the preview (dry=%v) misses the script line the executor would send: %q", dryRun, line)
			}
		}
	}
	// Collapsing hides the definition again.
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	if tt.HasText("原始 JSON") {
		t.Fatal("收起 left the definition open")
	}
	if len(*seen) != 0 {
		t.Fatalf("expanding / collapsing the definition reached the host: %+v", *seen)
	}
}

// The 脚本 pane's preview can expand the same definition (查看完整定义 /
// 收起完整定义) without reaching the host.
func TestScriptRunbookPreviewShowsFullDefinition(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindRunbook, "ssh-hardening")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 5000)
	tt.Frame()
	if !tt.HasText("1 · 事实采集 · os, sshd-ver, sshd-conf, sshd-files") {
		t.Fatalf("the step summary is missing: %v", tt.Texts())
	}
	if tt.HasText("参数（args）") || tt.HasText("原始 JSON") {
		t.Fatalf("the full definition is shown before 查看完整定义: %v", tt.Texts())
	}
	if err := tt.Click("查看完整定义"); err != nil {
		t.Fatalf("click 查看完整定义: %v", err)
	}
	tt.Frame()
	if !st.rbDetail {
		t.Fatal("查看完整定义 did not expand the definition")
	}
	for _, want := range []string{
		"参数（args）", "试运行会执行的脚本", "真实运行会执行的脚本",
		"失败处理（on_failure）", "原始 JSON",
	} {
		if !tt.HasText(want) {
			t.Errorf("the expanded definition is missing %q", want)
		}
	}
	if err := tt.Click("收起完整定义"); err != nil {
		t.Fatalf("click 收起完整定义: %v", err)
	}
	tt.Frame()
	if st.rbDetail || tt.HasText("原始 JSON") {
		t.Fatal("收起完整定义 left the definition open")
	}
	if len(*seen) != 0 {
		t.Fatalf("expanding / collapsing the preview reached the host: %+v", *seen)
	}
}

// 新建自定义流程 → 校验并保存: a valid document lands in
// ~/.hufu-ssh/runbooks/<id>.json, the list gains the entry, it is selected,
// and the session's 脚本 pane dry-runs it like a built-in. An invalid document
// (bad JSON or a failing Validate) is refused in Chinese and written nowhere.
func TestRunbookNewSaveValidateAndRun(t *testing.T) {
	a, home, seen := runbookEditApp(t, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsFactsGolden}
		}
		return opsResult{stdout: "ok\n"}
	})
	userPath := filepath.Join(home, ".hufu-ssh", "runbooks", "my-new-flow.json")
	tt := ui.NewTester(a.opsWindowView, 1200, 3000)
	tt.Frame()

	if err := tt.Click("新建自定义流程"); err != nil {
		t.Fatalf("click 新建自定义流程: %v", err)
	}
	tt.Frame()
	ed := a.ops.rbEdit
	if ed == nil || ed.mode != "new" {
		t.Fatalf("the editor did not open: %+v", ed)
	}
	if !strings.Contains(ed.text, `"custom-runbook"`) || !strings.Contains(ed.text, `"steps"`) {
		t.Fatalf("the new-runbook template is not a valid starting point:\n%s", ed.text)
	}

	// Invalid JSON: Chinese error, editor stays open, nothing on disk.
	ed.text = `{"schema": 1, "id": "my-new-flow", `
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit == nil || a.ops.rbEdit.err == "" || !strings.Contains(a.ops.rbEdit.err, "JSON 解析失败") {
		t.Fatalf("bad JSON error = %+v", a.ops.rbEdit)
	}
	if !tt.HasText("JSON 解析失败") {
		t.Fatalf("the JSON error is not on screen: %v", tt.Texts())
	}
	if _, err := os.Stat(userPath); err == nil {
		t.Fatal("invalid JSON was written to disk")
	}

	// A Validate failure (empty steps) is refused in Chinese and not written.
	ed.text = `{"schema":1,"id":"my-new-flow","title":"我的流程","steps":[]}`
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit == nil || !strings.Contains(a.ops.rbEdit.err, "流程没有步骤") {
		t.Fatalf("no-steps error = %+v", a.ops.rbEdit)
	}
	if !tt.HasText("流程没有步骤") {
		t.Fatalf("the validation error is not on screen: %v", tt.Texts())
	}
	if _, err := os.Stat(userPath); err == nil {
		t.Fatal("a runbook without steps was written to disk")
	}

	// Other Validate refusals: unknown safe tool, two kinds, exec, path-like id.
	bad := map[string]string{
		"未知的安全动作":   `{"schema":1,"id":"my-new-flow","steps":[{"safe":"ssh_safe_nope"}]}`,
		"只能填":       `{"schema":1,"id":"my-new-flow","steps":[{"facts":["os"],"safe":"ssh_safe_write"}]}`,
		"exec":      `{"schema":1,"id":"my-new-flow","steps":[{"exec":"uptime"}]}`,
		"流程 id 不合法": `{"schema":1,"id":"../evil","steps":[{"facts":["os"]}]}`,
		"未知的检查包":    `{"schema":1,"id":"my-new-flow","steps":[{"check":"no-such-pack"}]}`,
	}
	for want, body := range bad {
		a.ops.rbEdit.text = body
		a.opsRunbookSave()
		if a.ops.rbEdit == nil || !strings.Contains(a.ops.rbEdit.err, want) {
			t.Fatalf("body %s: error = %+v, want %q", body, a.ops.rbEdit, want)
		}
		if _, err := os.Stat(userPath); err == nil {
			t.Fatalf("body %s was written to disk", body)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".hufu-ssh", "evil.json")); err == nil {
		t.Fatal("a path-like id escaped the runbooks directory")
	}

	// A valid document saves, the list gains it and selects it.
	a.ops.rbEdit.text = `{"schema":1,"id":"my-new-flow","title":"我的新流程","description":"只采集事实","on_failure":"stop","steps":[
	  {"name":"collect facts","facts":["os"]}
	]}`
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit != nil {
		t.Fatalf("the editor stayed open after a valid save: %+v", a.ops.rbEdit)
	}
	if _, err := os.Stat(userPath); err != nil {
		t.Fatalf("the saved file is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(".", ".hufu", "runbooks", "my-new-flow.json")); err == nil {
		t.Fatal("the save touched the project level ./.hufu/runbooks")
	}
	if a.ops.sceneSel != "my-new-flow" {
		t.Fatalf("after save sceneSel = %q, want the new runbook", a.ops.sceneSel)
	}
	found := false
	for _, e := range a.ops.runbooks {
		if e.ID == "my-new-flow" {
			found = true
			if !runbook.InUserDir(e) || runbook.IsBuiltin(e) {
				t.Fatalf("saved entry = %+v, want a user-dir entry", e)
			}
		}
	}
	if !found {
		t.Fatalf("the list did not gain the saved runbook: %+v", a.ops.runbooks)
	}
	if info := a.ops.runbookInfo("my-new-flow"); info.Title != "我的新流程" || info.Steps != 1 || info.Changes {
		t.Fatalf("runbookInfo after save = %+v", info)
	}
	if !tt.HasText("已保存自定义流程 my-new-flow：") || !tt.HasText("自定义") {
		t.Fatalf("the saved runbook / message is not on screen: %v", tt.Texts())
	}

	// The new runbook dry-runs from the session's 脚本 pane like a built-in:
	// one facts collect, no write.
	tb := a.tabs[0]
	a.showScript(tb)
	a.scriptChoose(tb, opsSceneKindRunbook, "my-new-flow")
	*seen = nil
	a.scriptRunbookStart(tb, true)
	st := tb.scriptPane.state()
	if st.rbPanel == nil || st.rbPanel.report.Result != runbook.ResultOK {
		t.Fatalf("dry-run report = %+v", st.rbPanel)
	}
	if len(*seen) != 1 {
		t.Fatalf("dry-run sent %d requests, want 1", len(*seen))
	}
	req := (*seen)[0]
	if !strings.HasPrefix(req.SessionID, "run-my-new-flow-") || req.RequireApproval {
		t.Fatalf("dry-run request = %+v", req)
	}
	ptt := ui.NewTester(scriptViewer(a, tb), 1200, 1400)
	ptt.Frame()
	if !ptt.HasText("结果: ok") {
		t.Fatalf("the report is missing: %v", ptt.Texts())
	}
}

// 复制为自定义 seeds the editor with the expanded runbook under a fresh id
// (<id>-custom, then -2 …), so saving it never overwrites the built-in and the
// repository files stay untouched.
func TestRunbookCopyBuiltinCreatesFreshID(t *testing.T) {
	a, home, _ := runbookEditApp(t, nil)
	embedded := filepath.Join("..", "runbook", "runbooks", "ssh-hardening.json")
	before, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatalf("read the embedded fixture: %v", err)
	}
	tt := ui.NewTester(a.opsWindowView, 1200, 5000)
	tt.Frame()
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	if err := tt.Click("复制为自定义"); err != nil {
		t.Fatalf("click 复制为自定义: %v", err)
	}
	tt.Frame()
	ed := a.ops.rbEdit
	if ed == nil || ed.mode != "copy" {
		t.Fatalf("the copy editor did not open: %+v", ed)
	}
	if !strings.Contains(ed.text, `"id": "ssh-hardening-custom"`) {
		t.Fatalf("the copy does not default to <id>-custom:\n%s", ed.text)
	}
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	custom := filepath.Join(home, ".hufu-ssh", "runbooks", "ssh-hardening-custom.json")
	if _, err := os.Stat(custom); err != nil {
		t.Fatalf("the copy was not saved: %v", err)
	}
	// The built-in is still the embedded one and the repository file is as it was.
	e, ok := a.ops.opsRunbookEntry("ssh-hardening")
	if !ok || !runbook.IsBuiltin(e) {
		t.Fatalf("ssh-hardening entry after copy = %+v ok=%v, want built-in", e, ok)
	}
	after, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("复制为自定义 changed the repository's embedded runbook file")
	}
	// Copying again picks the next free id instead of replacing the last copy.
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	a.opsRunbookCopy()
	if a.ops.rbEdit == nil || !strings.Contains(a.ops.rbEdit.text, `"id": "ssh-hardening-custom-2"`) {
		t.Fatalf("the second copy did not take the next id: %+v", a.ops.rbEdit)
	}
}

// 编辑 / 删除 only exist for a custom runbook in ~/.hufu-ssh/runbooks: a
// built-in and a project-level runbook have neither button, the action refuses
// them, and a delete needs the confirmation first.
func TestRunbookEditAndDeleteOnlyUserDir(t *testing.T) {
	home := opsHome(t)
	work := t.TempDir()
	t.Chdir(work)
	proj := filepath.Join(work, ".hufu", "runbooks", "proj-flow.json")
	writeSceneFile(t, proj, `{"schema":1,"id":"proj-flow","title":"工作区流程","steps":[{"facts":["os"]}]}`)
	userDir := filepath.Join(home, ".hufu-ssh", "runbooks")
	writeSceneFile(t, filepath.Join(userDir, "mine-flow.json"),
		`{"schema":1,"id":"mine-flow","title":"我的流程","steps":[{"facts":["os"]}]}`)

	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, nil)
	a.openOps()
	tt := ui.NewTester(a.opsWindowView, 1200, 4000)
	tt.Frame()

	// Built-in: read-only, no 编辑 / 删除, and the actions refuse it.
	a.opsSceneToggle("ssh-hardening")
	tt.Frame()
	if _, ok := tt.Find("编辑"); ok {
		t.Fatalf("a built-in runbook offers 编辑: %v", tt.Texts())
	}
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a built-in runbook offers 删除: %v", tt.Texts())
	}
	a.opsRunbookAskDelete()
	if a.ops.rbDel || !strings.Contains(a.ops.rbErr, "只能删除") {
		t.Fatalf("deleting a built-in runbook was armed: rbDel=%v err=%q", a.ops.rbDel, a.ops.rbErr)
	}
	a.opsRunbookEdit()
	if a.ops.rbEdit != nil || !strings.Contains(a.ops.rbErr, "只能编辑") {
		t.Fatalf("editing a built-in runbook opened the editor: %+v err=%q", a.ops.rbEdit, a.ops.rbErr)
	}
	if _, err := runbook.LoadByName("ssh-hardening"); err != nil {
		t.Fatalf("the built-in runbook is gone: %v", err)
	}

	// A project-level runbook: listed and readable, not writable.
	a.opsSceneToggle("")
	a.opsSceneToggle("proj-flow")
	tt.Frame()
	if _, ok := tt.Find("编辑"); ok {
		t.Fatalf("a project-level runbook offers 编辑: %v", tt.Texts())
	}
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a project-level runbook offers 删除: %v", tt.Texts())
	}
	a.opsRunbookAskDelete()
	if a.ops.rbDel {
		t.Fatal("deleting a project-level runbook was armed")
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("the project-level file was removed: %v", err)
	}

	// A custom runbook: 编辑 opens the document, saving updates it in place.
	a.opsSceneToggle("")
	a.opsSceneToggle("mine-flow")
	tt.Frame()
	if _, ok := tt.Find("编辑"); !ok {
		t.Fatalf("a custom runbook does not offer 编辑: %v", tt.Texts())
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("click 编辑: %v", err)
	}
	tt.Frame()
	if a.ops.rbEdit == nil || a.ops.rbEdit.mode != "edit" || !strings.Contains(a.ops.rbEdit.text, `"id": "mine-flow"`) {
		t.Fatalf("the edit editor = %+v", a.ops.rbEdit)
	}
	a.ops.rbEdit.text = strings.Replace(a.ops.rbEdit.text, "我的流程", "改过的流程", 1)
	if err := tt.Click("校验并保存"); err != nil {
		t.Fatalf("click 校验并保存: %v", err)
	}
	tt.Frame()
	if _, err := os.Stat(filepath.Join(userDir, "mine-flow.json")); err != nil {
		t.Fatalf("the edited runbook is missing: %v", err)
	}
	if rb, err := runbook.LoadByName("mine-flow"); err != nil || rb.Title != "改过的流程" {
		t.Fatalf("the edited runbook = %+v err=%v", rb, err)
	}

	// 删除 asks first; 取消 keeps the file, 确认删除 removes it and its card.
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !a.ops.rbDel || !tt.HasText("确认删除自定义流程 mine-flow？删除后不能恢复。") {
		t.Fatalf("the delete confirmation is missing: rbDel=%v %v", a.ops.rbDel, tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if a.ops.rbDel {
		t.Fatal("取消 left the delete armed")
	}
	if _, err := os.Stat(filepath.Join(userDir, "mine-flow.json")); err != nil {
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
	if _, err := os.Stat(filepath.Join(userDir, "mine-flow.json")); err == nil {
		t.Fatal("确认删除 left the file on disk")
	}
	if _, ok := a.ops.sceneByID("mine-flow"); ok {
		t.Fatalf("the deleted runbook is still listed: %+v", a.ops.scripts)
	}
	if !tt.HasText("已删除自定义流程 mine-flow") {
		t.Fatalf("the delete message is missing: %v", tt.Texts())
	}
}

// No Chinese leaks into the English interface: the runbook detail, the editor
// and the source markers render in English too.
func TestRunbookEditEnglishLabels(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a, home, _ := runbookEditApp(t, nil)
	for _, zh := range []string{
		"内置", "自定义", "工作区", "内置·只读", "工作区·只读",
		"新建自定义流程", "复制为自定义", "复制为自定义流程", "编辑自定义流程",
		"关闭编辑器", "校验并保存", "查看完整定义", "收起完整定义", "确认删除",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}
	dir := filepath.Join(home, ".hufu-ssh", "runbooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const ascii = `{"schema":1,"id":"rb-ascii","title":"Ascii runbook","description":"Two steps","on_failure":"stop","steps":[
	  {"name":"collect","facts":["os"]},
	  {"name":"write","safe":"ssh_safe_write","args":{"path":"/etc/motd","content":"hi"}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "rb-ascii.json"), []byte(ascii), 0o644); err != nil {
		t.Fatal(err)
	}
	a.opsReloadScenes()
	a.opsSceneToggle("rb-ascii")
	setLanguage("en")
	tt := ui.NewTester(a.opsWindowView, 1200, 5000)
	tt.Frame()
	for _, want := range []string{
		"Arguments (args)", "Script the dry run executes",
		"Script the real run executes", "Facts sections", "On failure (on_failure)",
		"Raw JSON", "Copy as custom", "Export JSON", "New custom runbook", "Custom",
	} {
		if !tt.HasText(want) {
			t.Errorf("the English definition is missing %q: %v", want, tt.Texts())
		}
	}
	// Deselecting leaves the right column with its hint, in English too.
	a.opsSceneToggle("rb-ascii")
	tt.Frame()
	for _, want := range []string{"No script selected", "Click a script in the list"} {
		if !tt.HasText(want) {
			t.Errorf("the English right column is missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("New custom runbook"); err != nil {
		t.Fatalf("click New custom runbook: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"Validate and save", "Close editor"} {
		if !tt.HasText(want) {
			t.Errorf("the English editor is missing %q: %v", want, tt.Texts())
		}
	}
}

// Both window sizes: the library list, the expanded runbook definition and the
// editor stay inside the window's width and no control is squeezed to nothing.
// The page is scrolled through so every part is measured, not only the part
// above the fold.
func TestRunbookLayoutFitsBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		home := opsHome(t)
		userDir := filepath.Join(home, ".hufu-ssh", "runbooks")
		if err := os.MkdirAll(userDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(userDir, "layout-flow.json"),
			[]byte(`{"schema":1,"id":"layout-flow","title":"Layout flow","steps":[{"name":"write","safe":"ssh_safe_write","args":{"path":"/etc/motd","content":"hi"}}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		tb := opsTab()
		a := opsApp(tb)
		stubScript(tb, nil)
		a.openOps()
		a.opsSceneToggle("layout-flow")
		a.opsRunbookNew()
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		tt.Frame()

		required := []string{
			"新建自定义流程", "校验并保存", "关闭编辑器", "导出 JSON",
			"复制为自定义", "编辑", "删除", "自定义",
		}
		seen := map[string]bool{}
		prev := ""
		for step := 0; step < 80; step++ {
			for _, txt := range tt.Texts() {
				r, ok := tt.Find(txt)
				if !ok || r.H <= 0 {
					continue // not laid out at this scroll offset
				}
				if r.X < -0.5 || r.X+r.W > float32(size.w)+0.5 {
					t.Errorf("%dx%d: %q overflows horizontally: (%.0f,%.0f) %.0fx%.0f",
						size.w, size.h, txt, r.X, r.Y, r.W, r.H)
				}
			}
			for _, label := range required {
				if r, ok := tt.Find(label); ok && r.H >= 8 && r.W >= 10 &&
					r.Y >= -0.5 && r.Y+r.H <= float32(size.h)+0.5 {
					seen[label] = true
				}
			}
			all := true
			for _, label := range required {
				all = all && seen[label]
			}
			if all {
				break
			}
			fp := ""
			for _, txt := range tt.Texts() {
				if r, ok := tt.Find(txt); ok && r.H > 0 {
					fp += fmt.Sprintf("%.0f.%.0f;", r.X, r.Y)
				}
			}
			if fp == prev {
				break // scrolled to the bottom
			}
			prev = fp
			tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, 260)
			tt.Frame()
		}
		for _, label := range required {
			if !seen[label] {
				t.Errorf("%dx%d: %q was never drawn whole inside the window at any scroll offset", size.w, size.h, label)
			}
		}
	}
}
