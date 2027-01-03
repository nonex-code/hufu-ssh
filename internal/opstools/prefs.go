package opstools

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The last of the window's local write surfaces, as shared operations for the
// AI copilot and the MCP hufu_op catalog:
//
//   - completer_abbr_add / completer_abbr_delete / completer_prefs /
//     completer_clear_host (F23): the 命令补全 page's local writes — the
//     abbreviation table, the recording switches and one host's recorded
//     history — through the same completer.FileStore the window uses
//     (~/.hufu-ssh/complete/prefs.json + history/<hash>.jsonl).
//   - settings_get / settings_set (F25–F27): a whitelist of the window's own
//     preferences in ~/.hufu-ssh/gui.json — the theme name, the terminal
//     palette preset and the interface language. Nothing else in that file is
//     touched (geometry, recent connections, update choices and the monitor
//     panel state keep their values). ai.* and mcp.* live in the vault and are
//     never reachable from here (F28/F29 stay closed: an AI must not widen its
//     own participation, approval or tool servers).
//   - ai_session_list / ai_session_delete (F85): the AI panel's saved
//     conversations (~/.hufu-ssh/ai-sessions), list and delete (one or many).
//     F86 (start a clean conversation) stays in the window: it is about the
//     panel's live conversation, which no tool call owns.
//
// Every changing one is plan-first and goes through the AI participation gate
// (DecideWrite with AIParticipation): deny refuses everything, ask allows only
// the dry run, allow performs the write. These are local files: no daemon
// approval dialog and no daemon audit entry (nothing is sent to the daemon),
// so `allow` is the human's consent — the same rule the script library ops
// follow. `completer_clear_host` and `ai_session_delete` are irreversible, and
// their dry run states exactly what would be removed.

// ── paths and small file helpers ───────────────────────────────────────────

// completerStoreDir is the window's completer store directory
// (~/.hufu-ssh/complete).
func completerStoreDir() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "complete"), nil
}

// aiSessionsDir is where the AI panel keeps its saved conversations
// (~/.hufu-ssh/ai-sessions).
func aiSessionsDir() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ai-sessions"), nil
}

// guiStatePath is the window's own preferences file: gui.json next to the
// vault (the window resolves it the same way from the vault path, and
// HUFU_VAULT is how a non-default vault is named).
func guiStatePath() (string, error) {
	if v := strings.TrimSpace(os.Getenv("HUFU_VAULT")); v != "" {
		return filepath.Join(filepath.Dir(v), "gui.json"), nil
	}
	vault, err := appdir.VaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(vault), "gui.json"), nil
}

// writeLocalFileAtomic writes data to path through a temporary file in the
// same directory and a rename, so a crash never leaves half a settings file.
func writeLocalFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hufu-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// localPlanResult builds the dry-run answer of a local file write.
func localPlanResult(name string, plan []string, extra map[string]any) Result {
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
	out["note"] = "未执行：真正执行需要 confirm=true 且 dry_run=false；本机文件的写入还要求 AI 参与程度为 allow（默认 ask 下会被拒绝）。"
	return Result{Value: out}
}

// localDoneResult builds the answer of a performed local file write.
func localDoneResult(name string, plan []string, extra map[string]any) Result {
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

// ── completer_abbr_add / completer_abbr_delete ─────────────────────────────

// completerAbbrAdd answers completer_abbr_add: add one abbreviation (key typed
// at a token boundary expands to value). A key that already exists takes the
// new value instead of leaving a duplicate row.
func completerAbbrAdd(d Deps, name string, data []byte) Result {
	var a struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	key := strings.TrimSpace(a.Key)
	val := strings.TrimSpace(a.Value)
	if key == "" || strings.ContainsAny(key, " \t") {
		return Usage("key is required and must not contain a space or a tab（缩写键不能为空或含空格）")
	}
	if val == "" {
		return Usage("value is required（缩写展开后的内容不能为空）")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	dir, err := completerStoreDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	st, err := completer.Open(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	abbrs := st.Abbr()
	replaced := false
	for i := range abbrs {
		if abbrs[i].K == key {
			abbrs[i].V = val
			replaced = true
			break
		}
	}
	if !replaced {
		abbrs = append(abbrs, completer.Abbr{K: key, V: val})
	}
	what := "新增缩写 " + key + " → " + val
	if replaced {
		what = "替换缩写 " + key + " → " + val
	}
	plan := []string{what, "写入 ~/.hufu-ssh/complete/prefs.json 的缩写表（与本机补全页的「添加」同一张表）"}
	extra := map[string]any{"key": key, "value": val, "path": filepath.Join(dir, "prefs.json"), "replaced": replaced}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	if err := st.SetAbbr(abbrs); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	return localDoneResult(name, plan, extra)
}

// completerAbbrDelete answers completer_abbr_delete: remove one abbreviation.
func completerAbbrDelete(d Deps, name string, data []byte) Result {
	var a struct {
		Key     string `json:"key"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	key := strings.TrimSpace(a.Key)
	if key == "" {
		return Usage("key is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	dir, err := completerStoreDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	st, err := completer.Open(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	abbrs := st.Abbr()
	out := make([]completer.Abbr, 0, len(abbrs))
	found := false
	for _, ab := range abbrs {
		if ab.K == key {
			found = true
			continue
		}
		out = append(out, ab)
	}
	if !found {
		return errorResult(proto.ErrUsage, fmt.Sprintf("没有这个缩写 %q（completer_abbr_add 可添加；缩写表在 ~/.hufu-ssh/complete/prefs.json）", key))
	}
	plan := []string{"删除缩写 " + key, "写入 ~/.hufu-ssh/complete/prefs.json 的缩写表（与本机补全页的「删除」同一张表）"}
	extra := map[string]any{"key": key, "path": filepath.Join(dir, "prefs.json")}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	if err := st.SetAbbr(out); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	return localDoneResult(name, plan, extra)
}

// ── completer_prefs ────────────────────────────────────────────────────────

// completerPrefs answers completer_prefs: flip the completer's recording
// switches and the retention policy. Only the fields the call carries change;
// the abbreviation table and the pinned/hidden lists are left alone.
func completerPrefs(d Deps, name string, data []byte) Result {
	var a struct {
		Paused        *bool `json:"paused"`
		Sanitize      *bool `json:"sanitize"`
		RetentionDays *int  `json:"retention_days"`
		Confirm       bool  `json:"confirm"`
		DryRun        *bool `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if a.Paused == nil && a.Sanitize == nil && a.RetentionDays == nil {
		return Usage("至少给一项：paused / sanitize / retention_days")
	}
	if a.RetentionDays != nil && (*a.RetentionDays < 1 || *a.RetentionDays > 3650) {
		return Usage(fmt.Sprintf("retention_days 必须在 1..3650 之间（给的是 %d）", *a.RetentionDays))
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	dir, err := completerStoreDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	st, err := completer.Open(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	p := st.Prefs()
	var plan []string
	if a.Paused != nil {
		plan = append(plan, fmt.Sprintf("暂停记录：%v → %v", p.Paused, *a.Paused))
		p.Paused = *a.Paused
	}
	if a.Sanitize != nil {
		plan = append(plan, fmt.Sprintf("落盘前脱敏：%v → %v", p.Sanitize, *a.Sanitize))
		p.Sanitize = *a.Sanitize
	}
	if a.RetentionDays != nil {
		plan = append(plan, fmt.Sprintf("保留天数：%d → %d（超过天数的记录在下次整理时删除）", p.RetentionDays, *a.RetentionDays))
		p.RetentionDays = *a.RetentionDays
	}
	plan = append(plan, "写入 ~/.hufu-ssh/complete/prefs.json（与本机补全页「数据」段的开关同一份偏好）")
	extra := map[string]any{"path": filepath.Join(dir, "prefs.json")}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	if err := st.SetPrefs(p); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	extra["paused"] = p.Paused
	extra["sanitize"] = p.Sanitize
	extra["retention_days"] = p.RetentionDays
	return localDoneResult(name, plan, extra)
}

// ── completer_clear_host ───────────────────────────────────────────────────

// completerClearHost answers completer_clear_host: empty one host's recorded
// completion history. It is irreversible, so the dry run counts what is there
// and says exactly which file would be emptied.
func completerClearHost(d Deps, name string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return Usage("host is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	dir, err := completerStoreDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	histPath := completerHistoryPath(dir, host)
	lines, size := countHistoryLines(histPath)
	plan := []string{
		"清空主机 " + host + " 的补全历史记录（不可恢复；其它主机的记录不受影响）",
		fmt.Sprintf("将清空 %s：当前 %d 条记录，%d 字节", histPath, lines, size),
	}
	extra := map[string]any{"host": host, "path": histPath, "records": lines, "bytes": size}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	st, err := completer.Open(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	if err := st.ClearHost(host); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	extra["cleared"] = true
	return localDoneResult(name, plan, extra)
}

// completerHistoryPath mirrors the completer store's per-host file name: the
// alias is hashed because it is free text (it may hold a slash).
func completerHistoryPath(dir, host string) string {
	sum := sha256.Sum256([]byte(host))
	return filepath.Join(dir, "history", hex.EncodeToString(sum[:])[:16]+".jsonl")
}

// countHistoryLines reports how many non-empty lines (records) and bytes one
// host's history file holds. A missing file is 0 / 0.
func countHistoryLines(path string) (int, int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n, size
}

// ── settings_get / settings_set (F25–F27 whitelist) ────────────────────────

// The three preference keys the whitelist covers, with the values the window
// accepts (the theme gallery keys, the terminal palette presets and the three
// language settings — see internal/gui/theme.go and lang.go).
var (
	settingThemes = []string{"system", "light", "dark", "paper", "mint", "navy", "charcoal", "forest", "night"}
	settingDark   = map[string]bool{"dark": true, "navy": true, "charcoal": true, "night": true}
	settingTerm   = []string{"window", "catppuccin", "tokyonight", "onedark", "solarized"}
	settingLangs  = []string{"system", "zh", "en"}
)

// appearanceOf maps a theme key onto gui.json's older appearance field, the way
// the window derives it (themeSpec.appearance).
func appearanceOf(theme string) string {
	switch {
	case theme == "system":
		return "system"
	case settingDark[theme]:
		return "dark"
	default:
		return "light"
	}
}

func settingString(m map[string]any, key, def string) string {
	if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

// readGUIState reads gui.json as a plain object so every key this tool does not
// own (window geometry, recent connections, update choices, monitor state)
// survives a settings write untouched.
func readGUIState(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		// A corrupt file is the window's to repair; never overwrite it here.
		return nil, fmt.Errorf("gui.json is not a JSON object: %v", err)
	}
	return m, nil
}

// settingsGet answers settings_get: the theme, terminal palette and language
// the window would use (defaults when gui.json has nothing yet).
func settingsGet(name string, data []byte) Result {
	if r, ok := decodeWriteArgs(name, data, &struct{}{}); !ok {
		return r
	}
	path, err := guiStatePath()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	m, err := readGUIState(path)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	theme := settingString(m, "theme", "")
	if theme == "" {
		switch settingString(m, "appearance", "") {
		case "light":
			theme = "light"
		case "dark":
			theme = "dark"
		default:
			theme = "system"
		}
	}
	term := settingString(m, "terminal_theme", "window")
	lang := settingString(m, "language", "system")
	return Result{Value: map[string]any{
		"ok":             true,
		"path":           path,
		"theme":          theme,
		"appearance":     appearanceOf(theme),
		"terminal_theme": term,
		"language":       lang,
		"note":           "只白名单这三项（主题 / 终端配色 / 界面语言）；AI 与 MCP 设置（ai.* / mcp.*）不经这里改。",
	}}
}

// settingsSet answers settings_set: change one or more of theme /
// terminal_theme / language in gui.json. Every other key of the file is kept.
func settingsSet(d Deps, name string, data []byte) Result {
	var a struct {
		Theme         *string `json:"theme"`
		TerminalTheme *string `json:"terminal_theme"`
		Language      *string `json:"language"`
		Confirm       bool    `json:"confirm"`
		DryRun        *bool   `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if a.Theme == nil && a.TerminalTheme == nil && a.Language == nil {
		return Usage("至少给一项：theme / terminal_theme / language")
	}
	if a.Theme != nil && !oneOf(*a.Theme, settingThemes) {
		return Usage(fmt.Sprintf("unknown theme %q (one of: %s)", *a.Theme, strings.Join(settingThemes, ", ")))
	}
	if a.TerminalTheme != nil && !oneOf(*a.TerminalTheme, settingTerm) {
		return Usage(fmt.Sprintf("unknown terminal_theme %q (one of: %s)", *a.TerminalTheme, strings.Join(settingTerm, ", ")))
	}
	if a.Language != nil && !oneOf(*a.Language, settingLangs) {
		return Usage(fmt.Sprintf("unknown language %q (one of: %s)", *a.Language, strings.Join(settingLangs, ", ")))
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	path, err := guiStatePath()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	m, err := readGUIState(path)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	var plan []string
	if a.Theme != nil {
		plan = append(plan, fmt.Sprintf("主题：%s → %s（appearance 随之为 %s）", settingString(m, "theme", "system"), *a.Theme, appearanceOf(*a.Theme)))
		m["theme"] = *a.Theme
		m["appearance"] = appearanceOf(*a.Theme)
	}
	if a.TerminalTheme != nil {
		plan = append(plan, fmt.Sprintf("终端配色：%s → %s", settingString(m, "terminal_theme", "window"), *a.TerminalTheme))
		m["terminal_theme"] = *a.TerminalTheme
	}
	if a.Language != nil {
		plan = append(plan, fmt.Sprintf("界面语言：%s → %s", settingString(m, "language", "system"), *a.Language))
		m["language"] = *a.Language
	}
	plan = append(plan,
		"写入 "+path+"（只改这三个键，窗口位置、最近连接、更新与监控面板状态原样保留）",
		"注意：正在运行的窗口持有一份内存里的偏好，关闭时会把整份 gui.json 写回 —— 本改动在窗口下次启动时生效，若窗口此刻开着它可能覆盖这次写入；最稳妥是关掉窗口后再改。")
	extra := map[string]any{"path": path}
	if a.Theme != nil {
		extra["theme"] = *a.Theme
	}
	if a.TerminalTheme != nil {
		extra["terminal_theme"] = *a.TerminalTheme
	}
	if a.Language != nil {
		extra["language"] = *a.Language
	}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return errorResult(proto.ErrInternal, err.Error())
	}
	out = append(out, '\n')
	if err := writeLocalFileAtomic(path, out, 0o600); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	return localDoneResult(name, plan, extra)
}

func oneOf(v string, list []string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// ── ai_session_list / ai_session_delete (F85) ──────────────────────────────

// aiSessionSummary is one row of the AI panel's saved-conversation index.
type aiSessionSummary struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Updated  string `json:"updated"`
	Messages int    `json:"messages"`
}

// validAISessionID mirrors the window's check: a session id is one file name
// inside ai-sessions, never a path and never the index itself.
func validAISessionID(id string) bool {
	if id == "" || id == "index" {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// readAISessionIndex reads the saved conversations: the index first (the
// window's own source), else the session files themselves — the same fallback
// the window uses. The list comes back newest first, exactly the order the
// window's history page shows (sortSessions by Updated, stable on ties).
func readAISessionIndex(dir string) ([]aiSessionSummary, error) {
	var out []aiSessionSummary
	if data, err := os.ReadFile(filepath.Join(dir, "index.json")); err == nil {
		var idx struct {
			Sessions []aiSessionSummary `json:"sessions"`
		}
		if json.Unmarshal(data, &idx) == nil {
			sortSessions(idx.Sessions)
			return idx.Sessions, nil
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "index.json" {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var f struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Updated  string `json:"updated"`
			Messages []any  `json:"messages"`
		}
		if json.Unmarshal(data, &f) != nil || !validAISessionID(f.ID) {
			continue
		}
		out = append(out, aiSessionSummary{ID: f.ID, Title: f.Title, Updated: f.Updated, Messages: len(f.Messages)})
	}
	sortSessions(out)
	return out, nil
}

// sessionTime parses one stored "updated" timestamp; an unparsable value
// sorts as zero so it falls to the end instead of breaking the order.
func sessionTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// sortSessions orders sessions newest first, keeping the incoming order on
// ties — the window's own sortSessions.
func sortSessions(list []aiSessionSummary) {
	sort.SliceStable(list, func(i, j int) bool {
		return sessionTime(list[i].Updated).After(sessionTime(list[j].Updated))
	})
}

// aiSessionList answers ai_session_list: the AI panel's saved conversations.
func aiSessionList(name string, data []byte) Result {
	if r, ok := decodeWriteArgs(name, data, &struct{}{}); !ok {
		return r
	}
	dir, err := aiSessionsDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	list, err := readAISessionIndex(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	if list == nil {
		list = []aiSessionSummary{}
	}
	return Result{Value: map[string]any{
		"ok":       true,
		"path":     dir,
		"count":    len(list),
		"sessions": list,
	}}
}

// aiSessionDelete answers ai_session_delete: delete one or many saved AI
// conversations (their files and their index rows). Irreversible, so the dry
// run names every session it would remove.
func aiSessionDelete(d Deps, name string, data []byte) Result {
	var a struct {
		IDs     []string `json:"ids"`
		Confirm bool     `json:"confirm"`
		DryRun  *bool    `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if len(a.IDs) == 0 {
		return Usage("ids is required（要删除的会话 id，来自 ai_session_list；一次可给多个）")
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(a.IDs))
	for _, id := range a.IDs {
		id = strings.TrimSpace(id)
		if !validAISessionID(id) {
			return Usage(fmt.Sprintf("invalid session id %q (letters, digits, '-' and '_' only)", id))
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	dir, err := aiSessionsDir()
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	list, err := readAISessionIndex(dir)
	if err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	titles := map[string]string{}
	for _, s := range list {
		titles[s.ID] = s.Title
	}
	plan := []string{fmt.Sprintf("删除 %d 个 AI 会话（不可恢复；文件在 %s）", len(ids), dir)}
	for _, id := range ids {
		ttl := titles[id]
		if ttl == "" {
			plan = append(plan, "· "+id+"（不在索引里；文件若存在也会删掉）")
			continue
		}
		plan = append(plan, "· "+id+"「"+ttl+"」")
	}
	extra := map[string]any{"ids": ids, "path": dir}
	if !execute {
		return localPlanResult(name, plan, extra)
	}
	for _, id := range ids {
		if err := os.Remove(filepath.Join(dir, id+".json")); err != nil && !os.IsNotExist(err) {
			return errorResult(proto.ErrConfig, err.Error())
		}
	}
	keep := make([]aiSessionSummary, 0, len(list))
	for _, s := range list {
		if seen[s.ID] {
			continue
		}
		keep = append(keep, s)
	}
	payload, err := json.MarshalIndent(struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}{keep}, "", "  ")
	if err != nil {
		return errorResult(proto.ErrInternal, err.Error())
	}
	if err := writeLocalFileAtomic(filepath.Join(dir, "index.json"), append(payload, '\n'), 0o600); err != nil {
		return errorResult(proto.ErrConfig, err.Error())
	}
	extra["deleted"] = len(ids)
	return localDoneResult(name, plan, extra)
}

// prefsOp runs the completer / settings / AI-session operations.
func prefsOp(ctx context.Context, d Deps, name string, data []byte) Result {
	switch name {
	case "completer_abbr_add":
		return completerAbbrAdd(d, name, data)
	case "completer_abbr_delete":
		return completerAbbrDelete(d, name, data)
	case "completer_prefs":
		return completerPrefs(d, name, data)
	case "completer_clear_host":
		return completerClearHost(d, name, data)
	case "settings_get":
		return settingsGet(name, data)
	case "settings_set":
		return settingsSet(d, name, data)
	case "ai_session_list":
		return aiSessionList(name, data)
	case "ai_session_delete":
		return aiSessionDelete(d, name, data)
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// prefsSchema is the input schema of the eight completer / settings /
// AI-session operations.
func prefsSchema(name string) map[string]any {
	switch name {
	case "completer_abbr_add":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key":     map[string]any{"type": "string", "description": "缩写键（不能为空或含空格/制表符），例如 kl"},
				"value":   map[string]any{"type": "string", "description": "展开后的内容，例如 kubectl logs"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"key", "value"},
		}
	case "completer_abbr_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key":     map[string]any{"type": "string", "description": "要删除的缩写键"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"key"},
		}
	case "completer_prefs":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"paused":         map[string]any{"type": "boolean", "description": "暂停记录（新命令不再写入磁盘）；不给不改"},
				"sanitize":       map[string]any{"type": "boolean", "description": "落盘前脱敏（token、password= 之类的样式）；不给不改"},
				"retention_days": map[string]any{"type": "integer", "description": "保留天数 1..3650；不给不改"},
				"confirm":        confirmProp(),
				"dry_run":        dryRunProp(),
			},
		}
	case "completer_clear_host":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名：清空这台主机的补全历史记录（不可恢复）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host"},
		}
	case "settings_get":
		return map[string]any{"type": "object", "properties": map[string]any{}}
	case "settings_set":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"theme":          map[string]any{"type": "string", "enum": toAnySlice(settingThemes), "description": "窗口主题（主题名）；不给不改"},
				"terminal_theme": map[string]any{"type": "string", "enum": toAnySlice(settingTerm), "description": "终端配色预设；不给不改"},
				"language":       map[string]any{"type": "string", "enum": toAnySlice(settingLangs), "description": "界面语言；不给不改"},
				"confirm":        confirmProp(),
				"dry_run":        dryRunProp(),
			},
		}
	case "ai_session_list":
		return map[string]any{"type": "object", "properties": map[string]any{}}
	case "ai_session_delete":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ids":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "要删除的会话 id（来自 ai_session_list；一次可给多个）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"ids"},
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
