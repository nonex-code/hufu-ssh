package opstools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The script library (运维 / 脚本库) as shared operations: list what is on this
// machine (custom runbooks, policy packs and profiles), save a custom runbook
// or policy pack, delete one, import a JSON document and export one.
//
// These operations touch this machine's own files only — the same two
// directories the window's editors write (~/.hufu-ssh/runbooks and
// ~/.hufu-ssh/policies) and the same export directory (~/.hufu-ssh/exports) —
// never a remote host, so they send no OpExec and carry no RequireApproval.
// The window owns the vault; these files are not in it.
//
// Gate: every changing script operation is plan-first (dry_run defaults to
// true; without confirm=true and dry_run=false nothing is written) and passes
// the AI participation gate (DecideWrite with AIParticipation): deny refuses
// everything, ask allows only the dry run, allow performs the write. Because
// there is no daemon approval dialog for a local file, `allow` is the human's
// consent; the daemon's audit trail is not involved (nothing is sent to it).
// scriptSchema is the input schema of the five script-library operations.
func scriptSchema(name string) map[string]any {
	kindProp := func(desc string, kinds ...string) map[string]any {
		return map[string]any{"type": "string", "enum": toAnySlice(kinds), "description": desc}
	}
	switch name {
	case "script_list":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind": kindProp("只看某一类（缺省全部）", "runbook", "pack", "profile"),
			},
		}
	case "script_save":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":     kindProp("runbook 自定义流程 / pack 自定义策略包（缺省按文档判断）", "runbook", "pack"),
				"document": map[string]any{"type": "object", "description": "整份 JSON 文档（流程带 steps；策略包带 id 与 checks）"},
				"content":  map[string]any{"type": "string", "description": "整份 JSON 文本（与 document 二选一；document 优先）"},
				"confirm":  confirmProp(),
				"dry_run":  dryRunProp(),
			},
		}
	case "script_import":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"document": map[string]any{"type": "object", "description": "要导入的 JSON 文档（带 steps 当流程，否则当策略包）"},
				"content":  map[string]any{"type": "string", "description": "要导入的 JSON 文本（与 document 二选一）"},
				"confirm":  confirmProp(),
				"dry_run":  dryRunProp(),
			},
		}
	case "script_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":    kindProp("runbook 自定义流程 / pack 自定义策略包（缺省按 id 判断）", "runbook", "pack"),
				"id":      map[string]any{"type": "string", "description": "要删除的 id（来自 script_list 的 custom 项）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"id"},
		}
	case "script_export":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":    kindProp("runbook / pack / profile（缺省按 id 判断）", "runbook", "pack", "profile"),
				"id":      map[string]any{"type": "string", "description": "要导出的 id（来自 script_list）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"id"},
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

func scriptOp(ctx context.Context, d Deps, name string, data []byte) Result {
	switch name {
	case "script_list":
		return scriptList(data)
	case "script_save":
		return scriptSave(d, name, data)
	case "script_import":
		return scriptImport(d, name, data)
	case "script_delete":
		return scriptDelete(d, name, data)
	case "script_export":
		return scriptExport(d, name, data)
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// scriptKind normalises a kind argument.
func scriptKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

// scriptDocOf returns the JSON document a save/import call carries: either the
// object in `document` or the JSON text in `content`.
func scriptDocOf(document json.RawMessage, content string) (json.RawMessage, error) {
	doc := strings.TrimSpace(string(document))
	if doc == "" || doc == "null" {
		doc = strings.TrimSpace(content)
	}
	if doc == "" {
		return nil, fmt.Errorf("document is required（要保存的 JSON 文档；或把 JSON 文本放在 content 里）")
	}
	if !json.Valid([]byte(doc)) {
		return nil, fmt.Errorf("JSON 解析失败：文档不是合法的 JSON")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &probe); err != nil {
		return nil, fmt.Errorf("JSON 解析失败：文档必须是 JSON 对象")
	}
	return json.RawMessage(doc), nil
}

// scriptInferKind decides between a runbook and a policy pack the way the
// window's 导入 JSON does: a document with a non-null "steps" is a runbook,
// anything else is a policy pack.
func scriptInferKind(doc json.RawMessage) string {
	var probe struct {
		Steps json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(doc, &probe); err == nil && len(probe.Steps) > 0 && string(probe.Steps) != "null" {
		return "runbook"
	}
	return "pack"
}

// scriptPlanResult builds the dry-run answer of a local script write.
func scriptPlanResult(name string, plan []string, extra map[string]any) Result {
	out := map[string]any{
		"ok":      true,
		"tool":    name,
		"dry_run": true,
		"plan":    plan,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	out["note"] = "未执行：真正执行需要 confirm=true 且 dry_run=false；本机脚本库文件的写入还要求 AI 参与程度为 allow（默认 ask 下会被拒绝）。"
	return Result{Value: out}
}

// scriptDoneResult builds the answer of a performed local script write.
func scriptDoneResult(name string, plan []string, extra map[string]any) Result {
	out := map[string]any{
		"ok":      true,
		"tool":    name,
		"dry_run": false,
		"plan":    plan,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	return Result{Value: out}
}

// ── script_list ────────────────────────────────────────────────────────────

// scriptList answers script_list: every runbook and policy pack/profile on
// this machine, with its source level (embedded / project / user).
func scriptList(data []byte) Result {
	var a struct {
		Kind string `json:"kind"`
	}
	if r, ok := decodeWriteArgs("script_list", data, &a); !ok {
		return r
	}
	kind := scriptKind(a.Kind)
	if kind != "" && kind != "runbook" && kind != "pack" && kind != "profile" {
		return Usage(fmt.Sprintf("unknown kind %q (one of: runbook, pack, profile)", a.Kind))
	}
	out := make([]map[string]any, 0)
	if kind == "" || kind == "runbook" {
		for _, e := range runbook.List() {
			out = append(out, map[string]any{
				"id":          e.ID,
				"kind":        "runbook",
				"title":       e.Title,
				"description": e.Desc,
				"source":      scriptSourceLabel(e.Source),
				"steps":       e.Steps,
				"custom":      runbook.InUserDir(e),
			})
		}
	}
	if kind == "" || kind == "pack" || kind == "profile" {
		for _, e := range checks.ListEntries() {
			if kind != "" && e.Kind != kind {
				continue
			}
			out = append(out, map[string]any{
				"id":          e.ID,
				"kind":        e.Kind,
				"title":       e.Title,
				"description": e.Desc,
				"source":      scriptSourceLabel(e.Source),
				"items":       e.Items,
				"custom":      checks.InUserDir(e),
			})
		}
	}
	return Result{Value: map[string]any{"ok": true, "count": len(out), "scripts": out}}
}

// scriptSourceLabel turns a directory path into the level word the catalogue
// uses: "embedded" for the built-in documents, "user" for ~/.hufu-ssh/… and
// "project" for ./.hufu/… (a runbook Entry carries its directory as Source).
func scriptSourceLabel(source string) string {
	switch source {
	case "", "embedded":
		return "embedded"
	case "user", "project":
		return source
	}
	dir := filepath.Clean(source)
	if base := filepath.Base(dir); base == "runbooks" || base == "policies" {
		parent := filepath.Base(filepath.Dir(dir))
		if parent == filepath.Clean(filepath.Join(appdirHome(), "hufu-ssh")) || strings.Contains(parent, "hufu-ssh") {
			return "user"
		}
		return "project"
	}
	return source
}

// appdirHome is the user's home directory ("" when unknown).
func appdirHome() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

// ── script_save ────────────────────────────────────────────────────────────

// scriptSave answers script_save: create or edit one custom runbook or one
// policy pack in the user directory. The document is validated exactly like
// the window's editors validate it (runbook.Validate / checks.SavePack) and an
// invalid document is refused before anything is written.
func scriptSave(d Deps, name string, data []byte) Result {
	var a struct {
		Kind     string          `json:"kind"`
		Document json.RawMessage `json:"document"`
		Content  string          `json:"content"`
		Confirm  bool            `json:"confirm"`
		DryRun   *bool           `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	doc, err := scriptDocOf(a.Document, a.Content)
	if err != nil {
		return Usage(err.Error())
	}
	kind := scriptKind(a.Kind)
	if kind == "" {
		kind = scriptInferKind(doc)
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	switch kind {
	case "runbook":
		return saveRunbookDoc(name, doc, execute)
	case "pack":
		return savePackDoc(name, doc, execute)
	case "profile":
		return errorResult(proto.ErrUnsupported, "窗口没有保存 profile 的路径：profile 只能作为文件放在 ./.hufu/policies 或 ~/.hufu-ssh/policies（此处不写）")
	}
	return Usage(fmt.Sprintf("unknown kind %q (one of: runbook, pack)", a.Kind))
}

// saveRunbookDoc validates and (when execute) writes one custom runbook.
func saveRunbookDoc(name string, doc json.RawMessage, execute bool) Result {
	var rb runbook.Runbook
	if err := json.Unmarshal(doc, &rb); err != nil {
		return errorResult(proto.ErrUsage, "JSON 解析失败："+err.Error())
	}
	if err := runbook.ValidateName(rb.ID); err != nil {
		return errorResult(proto.ErrUsage, err.Error())
	}
	if err := runbook.Validate(rb); err != nil {
		return errorResult(proto.ErrUsage, err.Error())
	}
	dir := runbook.UserDir()
	if dir == "" {
		return errorResult(proto.ErrConfig, "cannot locate the user runbooks directory")
	}
	target := filepath.Join(dir, strings.TrimSpace(rb.ID)+".json")
	_, statErr := os.Stat(target)
	exists := statErr == nil
	action := "create"
	if exists {
		action = "edit"
	}
	plan := []string{
		"写入自定义流程 " + rb.ID + " → " + target,
		fmt.Sprintf("校验通过：%d 个步骤；写入用户目录 ~/.hufu-ssh/runbooks（覆盖同名自定义流程）", len(rb.Steps)),
	}
	extra := map[string]any{
		"kind": "runbook", "id": rb.ID, "path": target, "action": action,
		"steps": len(rb.Steps), "bytes": len(doc), "existed": exists,
	}
	if !execute {
		return scriptPlanResult(name, plan, extra)
	}
	path, err := runbook.Save(rb)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	extra["path"] = path
	return scriptDoneResult(name, plan, extra)
}

// savePackDoc validates and (when execute) writes one custom policy pack.
func savePackDoc(name string, doc json.RawMessage, execute bool) Result {
	var pk checks.Pack
	if err := json.Unmarshal(doc, &pk); err != nil {
		return errorResult(proto.ErrUsage, "JSON 解析失败："+err.Error())
	}
	if err := checks.ValidateName("pack", pk.ID); err != nil {
		return errorResult(proto.ErrUsage, err.Error())
	}
	// The pack's optional scene metadata is validated here; the per-check
	// validation belongs to checks.SavePack and runs when the document is
	// actually written (the dry-run plan says so).
	if err := checks.ValidateDescription(pk.Description); err != nil {
		return errorResult(proto.ErrUsage, err.Error())
	}
	if err := checks.ValidateMeta(pk.Meta); err != nil {
		return errorResult(proto.ErrUsage, err.Error())
	}
	if len(pk.Checks) == 0 {
		return errorResult(proto.ErrUsage, "pack has no checks")
	}
	dir := checks.UserDir()
	if dir == "" {
		return errorResult(proto.ErrConfig, "cannot locate the user policies directory")
	}
	target := filepath.Join(dir, strings.TrimSpace(pk.ID)+".json")
	_, statErr := os.Stat(target)
	exists := statErr == nil
	action := "create"
	if exists {
		action = "edit"
	}
	plan := []string{
		"写入自定义策略包 " + pk.ID + " → " + target,
		fmt.Sprintf("写入用户目录 ~/.hufu-ssh/policies（覆盖同名自定义策略包）；%d 项检查由 checks.SavePack 在写入时逐项校验", len(pk.Checks)),
	}
	extra := map[string]any{
		"kind": "pack", "id": pk.ID, "path": target, "action": action,
		"checks": len(pk.Checks), "bytes": len(doc), "existed": exists,
	}
	if !execute {
		return scriptPlanResult(name, plan, extra)
	}
	path, err := checks.SavePack(pk)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	extra["path"] = path
	return scriptDoneResult(name, plan, extra)
}

// ── script_import ──────────────────────────────────────────────────────────

// scriptImport answers script_import: import one JSON document, deciding
// between a runbook (a document with "steps") and a policy pack exactly like
// the window's 导入 JSON does, and saving it into the user directory.
func scriptImport(d Deps, name string, data []byte) Result {
	var a struct {
		Document json.RawMessage `json:"document"`
		Content  string          `json:"content"`
		Confirm  bool            `json:"confirm"`
		DryRun   *bool           `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	doc, err := scriptDocOf(a.Document, a.Content)
	if err != nil {
		return Usage(err.Error())
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	if scriptInferKind(doc) == "runbook" {
		return saveRunbookDoc(name, doc, execute)
	}
	return savePackDoc(name, doc, execute)
}

// ── script_delete ──────────────────────────────────────────────────────────

// scriptDelete answers script_delete: remove one custom runbook or policy pack
// from the user directory. A built-in, project-level or directory-shaped
// document is refused — exactly like the window's editors refuse it.
func scriptDelete(d Deps, name string, data []byte) Result {
	var a struct {
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		return Usage("id is required")
	}
	kind := scriptKind(a.Kind)
	if kind == "" {
		kind = scriptInferKindOfID(id)
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	switch kind {
	case "runbook":
		if err := runbook.ValidateName(id); err != nil {
			return errorResult(proto.ErrUsage, err.Error())
		}
		dir := runbook.UserDir()
		target := runbookCustomPath(id, dir)
		if target == "" {
			return errorResult(proto.ErrConfig, fmt.Sprintf("runbook %q is not a custom runbook in %s", id, dir))
		}
		plan := []string{"删除自定义流程 " + id, "删除文件 " + target + "（不可恢复；内置与项目级流程不会被删）"}
		extra := map[string]any{"kind": "runbook", "id": id, "path": target}
		if !execute {
			return scriptPlanResult(name, plan, extra)
		}
		if err := runbook.Delete(id); err != nil {
			return errorResult(proto.ErrConfig, err.Error())
		}
		return scriptDoneResult(name, plan, extra)
	case "pack":
		if err := checks.ValidateName("pack", id); err != nil {
			return errorResult(proto.ErrUsage, err.Error())
		}
		dir := checks.UserDir()
		target := scriptCustomPath(id, dir)
		if target == "" {
			return errorResult(proto.ErrConfig, fmt.Sprintf("pack %q is not a custom policy pack in %s", id, dir))
		}
		plan := []string{"删除自定义策略包 " + id, "删除文件 " + target + "（不可恢复；内置与项目级策略包不会被删）"}
		extra := map[string]any{"kind": "pack", "id": id, "path": target}
		if !execute {
			return scriptPlanResult(name, plan, extra)
		}
		if err := checks.DeletePack(id); err != nil {
			return errorResult(proto.ErrConfig, err.Error())
		}
		return scriptDoneResult(name, plan, extra)
	case "profile":
		return errorResult(proto.ErrUnsupported, "profile 没有删除路径（窗口只能删自定义流程与自定义策略包）")
	}
	return Usage(fmt.Sprintf("unknown kind %q (one of: runbook, pack)", a.Kind))
}

// scriptInferKindOfID guesses the kind of an id when the caller left kind
// empty: a custom runbook file wins over a custom pack file, and when neither
// exists the catalogue decides.
func scriptInferKindOfID(id string) string {
	if runbookCustomPath(id, runbook.UserDir()) != "" {
		return "runbook"
	}
	if scriptCustomPath(id, checks.UserDir()) != "" {
		return "pack"
	}
	for _, e := range runbook.List() {
		if e.ID == id {
			return "runbook"
		}
	}
	for _, e := range checks.ListEntries() {
		if e.ID == id {
			return e.Kind
		}
	}
	return "runbook"
}

// runbookCustomPath returns the file in dir that holds the custom runbook id,
// or "" when there is none. It never builds a path from user input that is
// not inside dir: the id is validated first and the directory listing is what
// resolves a file whose name differs from its id.
func runbookCustomPath(id, dir string) string {
	if dir == "" || runbook.ValidateName(id) != nil {
		return ""
	}
	target := filepath.Join(dir, id+".json")
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		return target
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if r, lerr := runbook.LoadFile(p); lerr == nil && r.ID == id {
			return p
		}
	}
	return ""
}

// scriptCustomPath is runbookCustomPath for a policy pack (checks only saves
// the flat ~/.hufu-ssh/policies/<id>.json file).
func scriptCustomPath(id, dir string) string {
	if dir == "" || checks.ValidateName("pack", id) != nil {
		return ""
	}
	target := filepath.Join(dir, id+".json")
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		return target
	}
	return ""
}

// ── script_export ──────────────────────────────────────────────────────────

// scriptExport answers script_export: write one script's JSON document under
// ~/.hufu-ssh/exports (the same place the window's 导出 JSON writes) so it can
// be shared or imported again. The dry run returns the document itself and the
// path it would take, and writes nothing.
func scriptExport(d Deps, name string, data []byte) Result {
	var a struct {
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		return Usage("id is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	kind := scriptKind(a.Kind)
	if kind == "" {
		kind = scriptInferKindOfID(id)
	}
	var (
		doc any
		err error
	)
	switch kind {
	case "runbook":
		doc, err = runbook.LoadByName(id)
	case "pack":
		doc, err = checks.LoadPack(id)
	case "profile":
		doc, err = checks.LoadProfile(id)
	default:
		return Usage(fmt.Sprintf("unknown kind %q (one of: runbook, pack, profile)", a.Kind))
	}
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return errorResult(proto.ErrInternal, err.Error())
	}
	b = append(b, '\n')
	dir, derr := scriptExportDir()
	if derr != nil {
		return errorResult(proto.ErrConfig, derr.Error())
	}
	target := filepath.Join(dir, scriptSafeFileName("script-"+id+"-"+time.Now().UTC().Format("20060102-150405")+".json"))
	plan := []string{
		"导出 " + kind + " " + id + " → " + target,
		fmt.Sprintf("写入 %d 字节的 JSON（与窗口的 导出 JSON 同一目录）", len(b)),
	}
	extra := map[string]any{
		"kind": kind, "id": id, "path": target,
		"bytes": len(b), "document": json.RawMessage(b),
	}
	if !execute {
		return scriptPlanResult(name, plan, extra)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	if err := os.WriteFile(target, b, 0o600); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	return scriptDoneResult(name, plan, extra)
}

// scriptExportDir is the directory the window's exports go to.
func scriptExportDir() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "exports"), nil
}

// scriptSafeFileName keeps one name to a single path component (the same
// character class the window's export helper uses).
func scriptSafeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "script.json"
	}
	return b.String()
}
