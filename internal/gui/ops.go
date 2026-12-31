package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// 脚本库 is the window's script library. It only maintains the scripts — the
// policy packs, the profiles and the runbooks installed on this machine — and
// never connects to a host: no host selector, no facts collection, no run.
// Running a script is the session tab's 脚本 pane (script.go), one host per
// tab; the two entries are separate on purpose (the user's final call on the
// split).
//
// What lives here: the catalogue the lists read (from checks.ListPacks /
// ListProfiles and runbook.List), the expanded item's full definition, the
// JSON editors of the custom runbooks and packs, copying a built-in as a
// custom one, deleting a custom one and importing / exporting JSON.

// Shared types of the script subsystem.

// opsField is one argument of a safe wrapper, read from its JSON schema. The
// value the human typed lives here too, so the form is one addressable slice
// and the arguments are built from the same fields the view renders.
type opsField struct {
	name     string
	kind     string
	itemKind string
	desc     string
	enum     []string
	required bool
	value    string
}

// opsResult is what one OpExec answered. It carries exactly the fields
// runbook.StepOutput needs, so the runbook executor and the pane read the same
// answer.
type opsResult struct {
	stdout     string
	stderr     string
	exit       int
	approval   string
	errCode    string
	errMsg     string
	durationMs int64
}

// opsHooks is the seam a headless test replaces: call sends one Request to the
// daemon. Production leaves it nil and opsCall is used.
type opsHooks struct {
	call func(ctx context.Context, req proto.Request) opsResult
}

// opsRecheck is the outcome of 体检一次 after a remediation: the new counts
// and which findings changed since the run before it.
type opsRecheck struct {
	At      time.Time
	Target  string
	Counts  checks.Counts
	Changed []string
}

// opsRbEditor is the in-window JSON editor of a custom runbook. mode is "new"
// (新建自定义流程), "copy" (复制为自定义) or "edit" (编辑); text is the document
// being edited and err the Chinese reason the last 校验并保存 refused it.
type opsRbEditor struct {
	mode string
	text string
	err  string
}

// opsPackEditor is the in-window JSON editor of a custom policy pack, the same
// shape as opsRbEditor: mode is "new" (新建自定义策略包), "copy" (复制为自定义)
// or "edit" (编辑).
type opsPackEditor struct {
	mode string
	text string
	err  string
}

// opsState is the 脚本库 window: the open flag, the local script catalogue and
// the library's own view state (filter, search, the expanded script and its
// editors). It lives on App, one per server (a.opss, a.ops being the one of the
// server in front), and shares the persisted host store with every session's
// 脚本 pane (a.opsStore). The status document behind that store is the
// server's (ops_status_get / ops_status_save), so the whole state is the
// server's too.
type opsState struct {
	// serverID is the registry entry whose server this state belongs to.
	serverID string

	open bool
	err  string

	// the persisted per-host status store (ops-status.json), shared by every
	// 脚本 pane of the window; the library itself never reads it.
	store opsStore

	// the local script catalogue: packs, profiles, runbooks and their metadata
	opsCatalogue

	// The library view: the category filter, the search box, the expanded
	// script (查看完整定义) and the custom-pack editor.
	sceneCat   string
	sceneQuery string
	sceneSel   string

	// runbook editor / delete confirmation of the expanded custom runbook
	rbEdit *opsRbEditor
	rbDel  bool
	rbMsg  string
	rbErr  string

	// pack editor / delete confirmation of the expanded custom pack
	packEdit *opsPackEditor
	packDel  bool
	packMsg  string
	packErr  string

	// the JSON import editor (导入 JSON)
	importOpen bool
	importText string
	importMsg  string
	importErr  string

	// exportMsg is the path/result of the last 导出 JSON / 导出报告.
	exportMsg string
}

// ensureOps returns the library state of the server in front, creating it on
// first use.
func (a *App) ensureOps() *opsState {
	return a.ensureOpsFor(a.curServerID())
}

// ensureOpsFor is the library state of one server, creating it on first use.
// Each server has its own: its own status document, its own chosen script and
// its own search.
func (a *App) ensureOpsFor(serverID string) *opsState {
	if a.opss == nil {
		a.opss = map[string]*opsState{}
	}
	op := a.opss[serverID]
	if op == nil {
		op = &opsState{serverID: serverID}
		a.opss[serverID] = op
	}
	if serverID == a.curServerID() {
		a.ops = op
	}
	// The server's user runbooks ride in the catalogue (script_list), read from a
	// cache so a page render never waits for the network.
	op.opsCatalogue.userRunbooks = a.cachedUserRunbooksFor(serverID)
	return op
}

// opsFor is one server's library state, or nil when it was never built: what
// the window has opened on the server in front is not another server's.
func (a *App) opsFor(serverID string) *opsState {
	if a.opss == nil {
		return nil
	}
	return a.opss[serverID]
}

// openOps shows the 脚本库 page, a tab of the main window (pages.go); a second
// call only brings the open tab to the front. It reads the local catalogue
// only: it never talks to a host.
func (a *App) openOps() {
	op := a.ensureOps()
	op.open = true
	op.err = ""
	op.load()
	a.openPage(pageOps)
}

// closeOps used to close the 运维 pane, so that a tab showed one pane at a
// time. That pane is gone: the 脚本 pane has closeScript and every showX calls
// it, so this stays a no-op for the callers in files.go.
func (tb *terminalTab) closeOps() {}

// opsInvalidate repaints the 脚本库 page where it is shown.
func (a *App) opsInvalidate() {
	a.invalidatePage(pageOps)
}

// ── the script catalogue ───────────────────────────────────────────────────

// opsCatalogue is the local list of scripts an operator can pick: the policy
// packs, the profiles and the runbooks installed on this machine, plus the
// metadata the lists show (Chinese title, category, source, size, AI mode).
// Both the 脚本库 window and a session's 脚本 pane embed one.
type opsCatalogue struct {
	packs      []string
	profiles   []string
	runbooks   []runbook.Entry
	packTitles map[string]string
	profTitles map[string]string
	rbInfo     map[string]opsRunbookInfo
	// localRunbooks is runbook.List() read once (embedded + this machine's
	// files); userRunbooks is the current server's list (script_list),
	// injected by the App before load(). runbooks is the merge of both and
	// runbooksKey is its signature, so a change rebuilds the derived parts.
	localRunbooks []runbook.Entry
	userRunbooks  []runbook.Entry
	runbooksKey   string
	// scripts is the catalogue the lists read: one entry per pack, profile
	// and runbook (ops.go, buildScenes).
	scripts []opsScene
}

// mergeRunbooks is the local (embedded + file) runbooks plus the current
// server's user ones, one entry per id: an id the server also holds takes the
// server's entry (that is the stored copy).
func mergeRunbooks(local, user []runbook.Entry) []runbook.Entry {
	out := append([]runbook.Entry(nil), local...)
	idx := make(map[string]int, len(local))
	for i, e := range local {
		idx[e.ID] = i
	}
	for _, e := range user {
		if i, ok := idx[e.ID]; ok {
			out[i] = e
			continue
		}
		idx[e.ID] = len(out)
		out = append(out, e)
	}
	return out
}

// runbookListKey is a cheap signature of a runbook list (ids and step counts).
func runbookListKey(list []runbook.Entry) string {
	var b strings.Builder
	for _, e := range list {
		b.WriteString(e.ID)
		b.WriteByte(':')
		b.WriteByte(byte('0' + e.Steps%10))
		b.WriteByte(',')
	}
	return b.String()
}

// load fills the catalogue once from the local directories; none of it touches
// a host.
func (c *opsCatalogue) load() {
	if c.packs == nil {
		c.packs = checks.ListPacks()
	}
	if c.profiles == nil {
		c.profiles = checks.ListProfiles()
	}
	if c.localRunbooks == nil {
		// The embedded runbooks plus any local file (a headless window, a test);
		// read once.
		c.localRunbooks = runbook.List()
	}
	// The current server's user runbooks (injected by the App from its cache)
	// are merged on EVERY load, so a background refresh shows up without
	// rebuilding the catalogue.
	c.runbooks = mergeRunbooks(c.localRunbooks, c.userRunbooks)
	if key := runbookListKey(c.runbooks); key != c.runbooksKey {
		// The list changed (a save, a delete, a refreshed server list): the
		// per-runbook info and the scene list are derived from it.
		c.runbooksKey = key
		c.rbInfo = nil
		c.scripts = nil
	}
	if c.packTitles == nil {
		c.packTitles = map[string]string{}
		for _, name := range c.packs {
			if pk, err := checks.LoadPack(name); err == nil && pk.Title != "" {
				c.packTitles[name] = pk.Title
			}
		}
	}
	if c.profTitles == nil {
		c.profTitles = map[string]string{}
		for _, name := range c.profiles {
			if pr, err := checks.LoadProfile(name); err == nil && pr.Title != "" {
				c.profTitles[name] = pr.Title
			}
		}
	}
	c.loadRunbookInfo()
	if c.scripts == nil {
		c.scripts = c.buildScenes()
	}
}

// packLabel is the Chinese title of one pack (the machine name is shown as a
// small subtitle next to it).
func (c *opsCatalogue) packLabel(name string) string {
	if t := c.packTitles[name]; t != "" {
		return tr(t)
	}
	return name
}

// profileLabel is the Chinese title of one profile.
func (c *opsCatalogue) profileLabel(name string) string {
	if t := c.profTitles[name]; t != "" {
		return tr(t)
	}
	return name
}

// ── the script list (packs, profiles, runbooks) ────────────────────────────

// A script is one thing the operator can run from the 脚本 pane: a policy
// pack, a profile (several packs run together) or a runbook. There is no new
// DSL and no new runner: the catalogue is the packs, profiles and runbooks
// already on this machine plus their optional metadata, and selecting one
// drives the very same kernels.
const (
	opsSceneKindPack    = "pack"
	opsSceneKindProfile = "profile"
	opsSceneKindRunbook = "runbook"

	opsSceneSourceBuiltin = "builtin"
	opsSceneSourceUser    = "user"
	opsSceneSourceProject = "project"
)

// opsScene is one item of the script catalogue (the Go name is kept from the
// old 场景 page; every user-visible string calls it a 脚本).
type opsScene struct {
	id       string
	kind     string // opsSceneKindPack | opsSceneKindProfile | opsSceneKindRunbook
	title    string // the document's own title, through tr
	desc     string // the document's description; empty means a fallback sentence
	category string // one of checks.Categories
	tags     []string
	applies  *checks.AppliesTo
	source   string // opsSceneSourceBuiltin | opsSceneSourceUser | opsSceneSourceProject
	items    int    // checks of a pack, packs of a profile, steps of a runbook
	// ai is the effective AI participation of the script: the document's own
	// `ai` declaration (for a runbook fused with its steps' declarations),
	// else the global setting. It is displayed only: the enforcement lives in
	// opstools and the AI tools.
	ai string // checks.AIModeAllow | checks.AIModeAsk | checks.AIModeDeny
}

// opsSceneCategoryDefaults is the fallback category of the built-in objects:
// they ship without the optional metadata, so their category comes from here.
// A document carrying its own category always wins; anything else without one
// is 自定义.
var opsSceneCategoryDefaults = map[string]string{
	"dengbao-l3":         checks.CategoryCompliance, // the pack, and the profile of the same id
	"ssh-baseline":       checks.CategoryPatrol,
	"net-firewall":       checks.CategoryPatrol,
	"ssh-hardening":      checks.CategoryHardening, // the runbook
	"ssh-hardening-post": checks.CategoryHardening, // its closing re-check
	"openssh-upgrade":    checks.CategoryUpgrade,   // the runbook
	"ssh-upgrade-post":   checks.CategoryUpgrade,   // its closing re-check
	"cve-remediate":      checks.CategoryVuln,
	"account-rotate":     checks.CategoryAccount,
}

// opsSceneDescDefaults is the one-sentence description of the built-in scripts
// that predate the description field. A document's own description wins.
var opsSceneDescDefaults = map[string]string{
	"dengbao-l3":      "按等保 2.0 三级要求检查 sshd 配置与账号基线",
	"ssh-baseline":    "禁止 root 登录、口令认证等 OpenSSH 基础项",
	"net-firewall":    "检查 sshd 端口与监听端口是否被防火墙放行",
	"ssh-hardening":   "逐键改 sshd_config，每步备份校验，失败自动回滚",
	"openssh-upgrade": "升级 openssh-server 并 reload sshd，再复检",
	"cve-remediate":   "升级 OpenSSL / OpenSSH 补丁并复检版本与配置",
	"account-rotate":  "锁定默认/临时账户口令并复检空口令账号",
}

// opsRunbookEntry returns the list entry of a runbook shown in the list.
func (c *opsCatalogue) opsRunbookEntry(id string) (runbook.Entry, bool) {
	for _, e := range c.runbooks {
		if e.ID == id {
			return e, true
		}
	}
	return runbook.Entry{}, false
}

// sceneByID finds one item of the catalogue.
func (c *opsCatalogue) sceneByID(id string) (opsScene, bool) {
	for _, sc := range c.scripts {
		if sc.id == id {
			return sc, true
		}
	}
	return opsScene{}, false
}

// buildScenes is the script catalogue: checks.ListEntries() (packs and
// profiles) plus runbook.List(), one item per id. A shared id resolves the way
// the pane runs it: a pack wins over a profile of the same name (the built-in
// dengbao-l3 is both, and its item has always been the pack), and a runbook
// answers for an id neither of them claims. A *-post pack is the closing
// re-check of a runbook (ssh-hardening-post of ssh-hardening,
// ssh-upgrade-post of openssh-upgrade), so it is no script of its own and
// stays selectable when the pack list is offered in 直接做.
func (c *opsCatalogue) buildScenes() []opsScene {
	var out []opsScene
	seen := map[string]bool{}
	add := func(sc opsScene) {
		if sc.id == "" || seen[sc.id] || opsSceneHidden(sc) {
			return
		}
		seen[sc.id] = true
		out = append(out, sc)
	}
	// The global AI participation is the fallback of every script's AI badge
	// (the declaration wins over it; both are displayed, nothing runs here).
	globalAI := opstools.AIParticipation()
	entries := checks.ListEntries()
	for _, e := range entries {
		if e.Kind != checks.KindPack {
			continue
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindPack, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: opsSceneSource(e.Source), items: e.Items,
			ai: checks.EffectiveAIMode(e.AI, globalAI),
		})
	}
	for _, e := range entries {
		if e.Kind != checks.KindProfile {
			continue
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindProfile, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: opsSceneSource(e.Source), items: e.Items,
			ai: checks.EffectiveAIMode(e.AI, globalAI),
		})
	}
	for _, e := range c.runbooks {
		src := opsSceneSourceProject
		switch {
		case runbook.IsBuiltin(e):
			src = opsSceneSourceBuiltin
		case runbook.InUserDir(e):
			src = opsSceneSourceUser
		}
		// A runbook's AI mode fuses its own declaration with every step's,
		// so the badge says what runbook_run would really enforce.
		ai := checks.EffectiveAIMode(e.AI, globalAI)
		if rb, rerr := runbook.LoadByName(e.ID); rerr == nil {
			ai = runbook.AIMode(rb, globalAI)
		}
		add(opsScene{
			id: e.ID, kind: opsSceneKindRunbook, title: e.Title, desc: e.Desc,
			category: opsSceneCategory(e.ID, e.Category), tags: e.Tags,
			applies: e.AppliesTo, source: src, items: e.Steps,
			ai: ai,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := opsSceneKindRank(out[i].kind), opsSceneKindRank(out[j].kind); ri != rj {
			return ri < rj
		}
		return out[i].id < out[j].id
	})
	return out
}

// opsSceneKindRank orders the items: packs, then profiles, then runbooks.
func opsSceneKindRank(kind string) int {
	switch kind {
	case opsSceneKindPack:
		return 0
	case opsSceneKindProfile:
		return 1
	}
	return 2
}

// opsSceneHidden reports whether a listed object is not a script of its own: a
// *-post pack is the closing re-check of a runbook.
func opsSceneHidden(sc opsScene) bool {
	return sc.kind == opsSceneKindPack && strings.HasSuffix(sc.id, "-post")
}

// opsSceneCategory is the item's category: the document's own, else the
// built-in table, else 自定义.
func opsSceneCategory(id, own string) string {
	if own != "" {
		return own
	}
	if c, ok := opsSceneCategoryDefaults[id]; ok {
		return c
	}
	return checks.CategoryCustom
}

// opsSceneSource maps a checks source level to an item source.
func opsSceneSource(level string) string {
	switch level {
	case checks.SourceEmbedded:
		return opsSceneSourceBuiltin
	case checks.SourceUser:
		return opsSceneSourceUser
	}
	return opsSceneSourceProject
}

// titleText is the item's title in the current language.
func (sc opsScene) titleText() string { return tr(sc.title) }

// descText is the item's one sentence: the document's description, the
// built-in one-sentence, or a sentence naming what the script holds.
func (sc opsScene) descText() string {
	if sc.desc != "" {
		return tr(sc.desc)
	}
	if d, ok := opsSceneDescDefaults[sc.id]; ok {
		return tr(d)
	}
	switch sc.kind {
	case opsSceneKindPack:
		return fmt.Sprintf(tr("策略包，共 %d 条检查"), sc.items)
	case opsSceneKindProfile:
		return fmt.Sprintf(tr("配置档，合跑 %d 个策略包"), sc.items)
	}
	return fmt.Sprintf(tr("处置流程，共 %d 步"), sc.items)
}

// itemsText is the count on the item: 检查条数, 策略包个数 or 步骤数.
func (sc opsScene) itemsText() string {
	switch sc.kind {
	case opsSceneKindPack:
		return fmt.Sprintf(tr("%d 条检查"), sc.items)
	case opsSceneKindProfile:
		return fmt.Sprintf(tr("%d 个策略包"), sc.items)
	}
	return fmt.Sprintf(tr("%d 步"), sc.items)
}

// opsSceneSourceLabel is the short source marker of an item: 内置 / 自定义 /
// 工作区.
func opsSceneSourceLabel(source string) string {
	switch source {
	case opsSceneSourceBuiltin:
		return "内置"
	case opsSceneSourceUser:
		return "自定义"
	}
	return "工作区"
}

// opsSceneSourcePill is the source marker of the detail panel: every read-only
// level says so, only the user level is writable.
func opsSceneSourcePill(source string) string {
	switch source {
	case opsSceneSourceBuiltin:
		return "内置·只读"
	case opsSceneSourceUser:
		return "自定义"
	}
	return "工作区·只读"
}

// opsSceneSourceTone is the pill colour: the writable user level is the green
// one, the read-only levels are muted.
func opsSceneSourceTone(t *ui.Theme, source string) ui.Color {
	if source == opsSceneSourceUser {
		return t.Success
	}
	return t.TextMuted
}

// sceneCategories lists the categories the catalogue really has, in the
// vocabulary's order, for the filter chips (全部 is drawn separately).
func (c *opsCatalogue) sceneCategories() []string {
	have := map[string]bool{}
	for _, sc := range c.scripts {
		have[sc.category] = true
	}
	var out []string
	for _, cat := range checks.Categories {
		if have[cat] {
			out = append(out, cat)
		}
	}
	return out
}

// visibleScenes is the items the filters leave: the category chip and the
// search box (title, id, description, tags and category, case-insensitive).
func (c *opsCatalogue) visibleScenes(cat, query string) []opsScene {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]opsScene, 0, len(c.scripts))
	for _, sc := range c.scripts {
		if cat != "" && sc.category != cat {
			continue
		}
		if q != "" && !sc.matches(q) {
			continue
		}
		out = append(out, sc)
	}
	return out
}

// matches reports whether the lower-cased query q names this script: its
// title, id, description, category or one of its tags.
func (sc opsScene) matches(q string) bool {
	for _, s := range []string{sc.id, sc.title, sc.descText(), sc.category} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	for _, tag := range sc.tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

// sceneGroups is the visible items grouped by category, in the vocabulary's
// order (the 脚本 pane's picker lists them this way).
func (c *opsCatalogue) sceneGroups(cat, query string) []struct {
	Cat   string
	Items []opsScene
} {
	vis := c.visibleScenes(cat, query)
	var out []struct {
		Cat   string
		Items []opsScene
	}
	index := map[string]int{}
	order := append([]string{}, checks.Categories...)
	for _, sc := range vis {
		i, ok := index[sc.category]
		if !ok {
			i = len(out)
			index[sc.category] = i
			out = append(out, struct {
				Cat   string
				Items []opsScene
			}{Cat: sc.category})
		}
		out[i].Items = append(out[i].Items, sc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return catRank(order, out[i].Cat) < catRank(order, out[j].Cat)
	})
	return out
}

// catRank is a category's position in the vocabulary, unknown ones last.
func catRank(order []string, cat string) int {
	for i, c := range order {
		if c == cat {
			return i
		}
	}
	return len(order)
}

// scriptPickText is what the pane shows after a run: a script of the
// catalogue reads its verdict in words.
func opsCheckVerdict(c checks.Counts) string {
	switch {
	case c.Fail > 0:
		return opsSceneVerdictFail
	case c.Warn > 0:
		return opsSceneVerdictWarn
	}
	return opsSceneVerdictOK
}

// opsSceneRunVerdictText is the word beside 上次运行: a check script reads 正常
// / 需注意 / 有风险, a runbook 完成 / 未通过 (with the dry-run note).
func opsSceneRunVerdictText(sc opsScene, run opsSceneRun) string {
	if sc.kind != opsSceneKindRunbook {
		switch run.Verdict {
		case opsSceneVerdictFail:
			return tr("有风险")
		case opsSceneVerdictWarn:
			return tr("需注意")
		}
		return tr("正常")
	}
	if run.Dry {
		if run.Verdict == opsSceneVerdictFail {
			return tr("未通过（试运行）")
		}
		return tr("完成（试运行）")
	}
	if run.Verdict == opsSceneVerdictFail {
		return tr("未通过")
	}
	return tr("完成")
}

// opsSceneRunLine is the picker's 上次运行 line: 「上次运行：结论 · 时间」,
// or just the time when a status file written before the verdict recorded none.
func opsSceneRunLine(sc opsScene, run opsSceneRun) string {
	if run.Verdict == "" {
		return fmt.Sprintf(tr("上次运行：%s"), shortAgo(run.At))
	}
	return fmt.Sprintf(tr("上次运行：%s · %s"), opsSceneRunVerdictText(sc, run), shortAgo(run.At))
}

// ── the library's view state ───────────────────────────────────────────────

// opsSetCat is a click on one category chip ("" is 全部).
func (a *App) opsSetCat(cat string) {
	op := a.ensureOps()
	if op.sceneCat == cat {
		return
	}
	op.sceneCat = cat
	a.opsInvalidate()
}

// opsSceneToggle opens or closes one item's definition panel.
func (a *App) opsSceneToggle(id string) {
	op := a.ensureOps()
	if op.sceneSel == id {
		op.sceneSel = ""
	} else {
		op.sceneSel = id
	}
	op.rbEdit = nil
	op.rbDel = false
	op.rbMsg = ""
	op.rbErr = ""
	op.packEdit = nil
	op.packDel = false
	op.packMsg = ""
	op.packErr = ""
	a.opsInvalidate()
}

// opsReloadScenes rebuilds every script catalogue after a save, a delete or an
// import: the 脚本库 window and any open 脚本 pane show the new state.
func (a *App) opsReloadScenes() {
	op := a.ensureOps()
	op.opsCatalogue = opsCatalogue{}
	// The fresh catalogue starts empty: the cached server list has to be put
	// back before load() merges it (ensureOps injected it into the old one).
	op.opsCatalogue.userRunbooks = a.cachedUserRunbooks()
	op.load()
	for _, tb := range a.tabs {
		if tb != nil && tb.scriptPane != nil && tb.scriptPane.st != nil {
			tb.scriptPane.st.opsCatalogue = opsCatalogue{}
			tb.scriptPane.st.opsCatalogue.userRunbooks = a.cachedUserRunbooksFor(a.tabServer(tb))
		}
	}
}

// opsReloadScenesIfLoaded rebuilds the script catalogues only when the library
// already built one: changing the global AI participation (ai.policy.
// participation) must update the AI badges on the cards at once, without
// forcing the catalogue to load on a window that never opened it.
func (a *App) opsReloadScenesIfLoaded() {
	if a.ops == nil {
		return
	}
	a.opsReloadScenes()
}

// opsPackFreshID returns base, or base-2, base-3 … when a pack or profile of
// that name exists, so 新建 and 复制为自定义 never silently replace one.
func (c *opsCatalogue) opsPackFreshID(base string) string {
	taken := map[string]bool{}
	for _, n := range c.packs {
		taken[n] = true
	}
	for _, n := range c.profiles {
		taken[n] = true
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// opsRunbookFreshID returns base, or base-2, base-3 … when a runbook with that
// id already exists, so 新建 and 复制为自定义 never silently replace one.
func (c *opsCatalogue) opsRunbookFreshID(base string) string {
	taken := map[string]bool{}
	for _, e := range c.runbooks {
		taken[e.ID] = true
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// ── custom runbooks (新建 / 复制 / 编辑 / 删除) ─────────────────────────────

// opsRunbookNew opens the JSON editor for a brand-new custom runbook, seeded
// with the smallest valid document.
func (a *App) opsRunbookNew() {
	op := a.ensureOps()
	op.load()
	tpl := runbook.Runbook{
		Schema:    runbook.Schema,
		ID:        op.opsRunbookFreshID("custom-runbook"),
		Title:     tr("新自定义流程"),
		OnFailure: runbook.OnFailureStop,
		Steps:     []runbook.Step{{Name: tr("采集事实"), Facts: []string{"os"}}},
	}
	b, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "new", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookCopy opens the JSON editor seeded with the expanded runbook under
// a fresh id (<id>-custom, never colliding with the original), so copying a
// built-in runbook cannot overwrite it.
func (a *App) opsRunbookCopy() {
	op := a.ensureOps()
	op.load()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindRunbook {
		op.rbErr = tr("先展开一个处置流程（Runbook）")
		a.opsInvalidate()
		return
	}
	rb, err := a.runbookByID(sc.id)
	if err != nil {
		op.rbErr = fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	rb.ID = op.opsRunbookFreshID(sc.id + "-custom")
	rb.Title = strings.TrimSpace(rb.Title + " " + tr("（自定义）"))
	b, err := json.MarshalIndent(rb, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "copy", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookEdit opens the expanded custom runbook in the JSON editor. A
// built-in runbook or one in the project level is refused: the editor never
// writes outside ~/.hufu-ssh/runbooks.
func (a *App) opsRunbookEdit() {
	op := a.ensureOps()
	op.load()
	if !a.opsRunbookEditable() {
		op.rbErr = tr("只能编辑或删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程")
		a.opsInvalidate()
		return
	}
	rb, err := a.runbookByID(op.sceneSel)
	if err != nil {
		op.rbErr = fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	b, err := json.MarshalIndent(rb, "", "  ")
	if err != nil {
		op.rbErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.rbEdit = &opsRbEditor{mode: "edit", text: string(b)}
	op.rbErr = ""
	op.rbMsg = ""
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookEditable reports whether the expanded script can be edited or
// deleted: only a custom runbook living in ~/.hufu-ssh/runbooks. Built-in
// runbooks and the project level ./.hufu/runbooks stay read-only.
func (a *App) opsRunbookEditable() bool {
	op := a.ensureOps()
	sc, ok := op.sceneByID(op.sceneSel)
	return ok && sc.kind == opsSceneKindRunbook && sc.source == opsSceneSourceUser
}

// opsRunbookEditorClose drops the editor without saving anything.
func (a *App) opsRunbookEditorClose() {
	op := a.ensureOps()
	op.rbEdit = nil
	a.opsInvalidate()
}

// opsRunbookSave is 校验并保存: the JSON is parsed, the id checked with
// ValidateName and the runbook with Validate before runbook.Save writes it
// atomically to ~/.hufu-ssh/runbooks/<id>.json. An invalid document is
// reported in Chinese and nothing is written.
func (a *App) opsRunbookSave() {
	op := a.ensureOps()
	ed := op.rbEdit
	if ed == nil {
		return
	}
	var rb runbook.Runbook
	if err := json.Unmarshal([]byte(ed.text), &rb); err != nil {
		ed.err = fmt.Sprintf(tr("JSON 解析失败：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	if err := runbook.ValidateName(rb.ID); err != nil {
		ed.err = opsRunbookErrText(err)
		a.opsInvalidate()
		return
	}
	if err := runbook.Validate(rb); err != nil {
		ed.err = opsRunbookErrText(err)
		a.opsInvalidate()
		return
	}
	path, err := a.saveRunbookOrLocal(rb)
	if err != nil {
		ed.err = fmt.Sprintf(tr("保存失败：%s"), opsRunbookErrText(err))
		a.opsInvalidate()
		return
	}
	ed.err = ""
	op.rbEdit = nil
	a.opsReloadScenes()
	op.sceneSel = rb.ID
	op.packEdit = nil
	op.packDel = false
	op.packErr = ""
	op.rbMsg = fmt.Sprintf(tr("已保存自定义流程 %s：%s"), rb.ID, path)
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookAskDelete arms the delete confirmation for the expanded custom
// runbook: a built-in one or one in the project level can never be deleted.
func (a *App) opsRunbookAskDelete() {
	op := a.ensureOps()
	op.load()
	if !a.opsRunbookEditable() {
		op.rbErr = tr("只能删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程；内置流程是只读的")
		a.opsInvalidate()
		return
	}
	op.rbDel = true
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookCancelDelete drops the armed delete.
func (a *App) opsRunbookCancelDelete() {
	op := a.ensureOps()
	op.rbDel = false
	a.opsInvalidate()
}

// opsRunbookDelete removes the expanded custom runbook from the user directory
// after the human confirmed it.
func (a *App) opsRunbookDelete() {
	op := a.ensureOps()
	if !op.rbDel {
		return
	}
	id := op.sceneSel
	op.rbDel = false
	if !a.opsRunbookEditable() {
		op.rbErr = tr("只能删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程；内置流程是只读的")
		a.opsInvalidate()
		return
	}
	if err := a.deleteRunbookOrLocal(id); err != nil {
		op.rbErr = fmt.Sprintf(tr("删除失败：%s"), opsRunbookErrText(err))
		a.opsInvalidate()
		return
	}
	op.sceneSel = ""
	a.opsReloadScenes()
	op.rbMsg = fmt.Sprintf(tr("已删除自定义流程 %s"), id)
	op.rbErr = ""
	a.opsInvalidate()
}

// opsRunbookErrText says a runbook validation or file error in Chinese: the
// kernel keeps its messages in English (the CLI prints them as they are), so
// the library maps the known ones and falls back to the original text.
func opsRunbookErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "runbook id is required"):
		return tr("流程 id 不能为空")
	case strings.HasPrefix(msg, "invalid runbook id"):
		return fmt.Sprintf(tr("流程 id 不合法（不能包含斜杠、冒号或 ..）：%s"), msg)
	case strings.Contains(msg, "runbook has no steps"):
		return tr("流程没有步骤（steps 不能为空）")
	case strings.Contains(msg, "is newer than this build"):
		return fmt.Sprintf(tr("schema 版本比当前程序新：%s"), msg)
	case strings.Contains(msg, "unknown on_failure"):
		return fmt.Sprintf(tr("on_failure 只能是 stop 或 rollback：%s"), msg)
	case strings.Contains(msg, "exec steps are not supported"):
		return fmt.Sprintf(tr("暂不支持 exec 步骤（只允许 safe / check / facts）：%s"), msg)
	case strings.Contains(msg, "skip_if is not supported"):
		return fmt.Sprintf(tr("暂不支持 skip_if：%s"), msg)
	case strings.Contains(msg, "needs exactly one of safe, check or facts"):
		return fmt.Sprintf(tr("每一步只能填 safe、check、facts 其中一个：%s"), msg)
	case strings.Contains(msg, "unknown safe tool"):
		return fmt.Sprintf(tr("未知的安全动作（safe）工具：%s"), msg)
	case strings.Contains(msg, "args must not name a host"):
		return fmt.Sprintf(tr("args 里不能写 host（主机由运行时的选择决定）：%s"), msg)
	case strings.Contains(msg, "args must be a JSON object"):
		return fmt.Sprintf(tr("args 必须是 JSON 对象：%s"), msg)
	case strings.Contains(msg, "unknown pack"):
		return fmt.Sprintf(tr("未知的检查包（check）：%s"), msg)
	case strings.Contains(msg, "facts sections must not be empty"):
		return fmt.Sprintf(tr("facts 的段名不能为空：%s"), msg)
	case strings.Contains(msg, "cannot locate the user runbooks directory"):
		return tr("找不到用户目录（~/.hufu-ssh/runbooks）")
	case strings.Contains(msg, "is not a custom runbook"):
		return fmt.Sprintf(tr("这不是用户目录里的自定义流程，不能删除：%s"), msg)
	}
	return msg
}

// ── custom packs (新建 / 复制 / 编辑 / 删除) ───────────────────────────────

// opsPackNew opens the JSON editor for a brand-new custom pack, seeded with
// the smallest valid document.
func (a *App) opsPackNew() {
	op := a.ensureOps()
	op.load()
	tpl := checks.Pack{
		Schema:   checks.Schema,
		ID:       op.opsPackFreshID("custom-pack"),
		Title:    "新自定义策略包",
		Category: checks.CategoryCustom,
		Checks: []checks.Check{{
			ID: "custom.os", Title: "发行版是 ubuntu", Path: "os.id", Op: "eq", Value: "ubuntu",
		}},
	}
	b, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "new", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackCopy opens the JSON editor seeded with the expanded pack under a
// fresh id (<id>-custom, never colliding with the original), so copying a
// built-in pack cannot overwrite it.
func (a *App) opsPackCopy() {
	op := a.ensureOps()
	op.load()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack {
		op.packErr = tr("先展开一个策略包")
		a.opsInvalidate()
		return
	}
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		op.packErr = fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	pk.ID = op.opsPackFreshID(sc.id + "-custom")
	pk.Title = strings.TrimSpace(pk.Title + " " + tr("（自定义）"))
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "copy", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackEdit opens the expanded custom pack in the JSON editor. A built-in
// pack, a pack of the project level and a directory-shaped pack are refused:
// the editor never writes outside ~/.hufu-ssh/policies/<id>.json.
func (a *App) opsPackEdit() {
	op := a.ensureOps()
	op.load()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能编辑或删除用户目录（~/.hufu-ssh/policies）里的自定义策略包")
		a.opsInvalidate()
		return
	}
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		op.packErr = fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		op.packErr = err.Error()
		a.opsInvalidate()
		return
	}
	op.packEdit = &opsPackEditor{mode: "edit", text: string(b)}
	op.packErr = ""
	op.packMsg = ""
	op.packDel = false
	a.opsInvalidate()
}

// opsPackEditorClose drops the editor without saving anything.
func (a *App) opsPackEditorClose() {
	op := a.ensureOps()
	op.packEdit = nil
	a.opsInvalidate()
}

// opsPackSave is 校验并保存: the JSON is parsed, the id checked with
// ValidateName and the pack with its metadata by checks.SavePack, which writes
// it atomically to ~/.hufu-ssh/policies/<id>.json. An invalid document is
// reported in Chinese and nothing is written.
func (a *App) opsPackSave() {
	op := a.ensureOps()
	ed := op.packEdit
	if ed == nil {
		return
	}
	var pk checks.Pack
	if err := json.Unmarshal([]byte(ed.text), &pk); err != nil {
		ed.err = fmt.Sprintf(tr("JSON 解析失败：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	path, err := checks.SavePack(pk)
	if err != nil {
		ed.err = opsPackErrText(err)
		a.opsInvalidate()
		return
	}
	id := strings.TrimSpace(pk.ID)
	ed.err = ""
	op.packEdit = nil
	a.opsReloadScenes()
	op.sceneSel = id
	op.packDel = false
	op.rbEdit = nil
	op.rbDel = false
	op.rbErr = ""
	op.packMsg = fmt.Sprintf(tr("已保存自定义策略包 %s：%s"), id, path)
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackAskDelete arms the delete confirmation for the expanded custom pack:
// a built-in, project-level or directory-shaped pack can never be deleted.
func (a *App) opsPackAskDelete() {
	op := a.ensureOps()
	op.load()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能删除用户目录（~/.hufu-ssh/policies）里的自定义策略包；内置策略包是只读的")
		a.opsInvalidate()
		return
	}
	op.packDel = true
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackCancelDelete drops the armed delete.
func (a *App) opsPackCancelDelete() {
	op := a.ensureOps()
	op.packDel = false
	a.opsInvalidate()
}

// opsPackDelete removes the expanded custom pack from the user directory after
// the human confirmed it, then rebuilds the catalogue.
func (a *App) opsPackDelete() {
	op := a.ensureOps()
	if !op.packDel {
		return
	}
	id := op.sceneSel
	op.packDel = false
	sc, ok := op.sceneByID(id)
	if !ok || sc.kind != opsSceneKindPack || sc.source != opsSceneSourceUser {
		op.packErr = tr("只能删除用户目录（~/.hufu-ssh/policies）里的自定义策略包；内置策略包是只读的")
		a.opsInvalidate()
		return
	}
	if err := checks.DeletePack(id); err != nil {
		op.packErr = fmt.Sprintf(tr("删除失败：%s"), opsPackErrText(err))
		a.opsInvalidate()
		return
	}
	op.sceneSel = ""
	a.opsReloadScenes()
	op.packMsg = fmt.Sprintf(tr("已删除自定义策略包 %s"), id)
	op.packErr = ""
	a.opsInvalidate()
}

// opsPackErrText says a pack validation or file error in Chinese: the kernel
// keeps its messages in English (the CLI prints them as they are), so the
// library maps the known ones and falls back to the original text.
func opsPackErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "pack name is required"):
		return tr("策略包 id 不能为空")
	case strings.HasPrefix(msg, "invalid pack name"):
		return fmt.Sprintf(tr("策略包 id 不合法（不能包含斜杠、冒号或 ..）：%s"), msg)
	case strings.Contains(msg, "pack has no checks"):
		return tr("策略包没有检查项（checks 不能为空）")
	case strings.Contains(msg, "is newer than this build"):
		return fmt.Sprintf(tr("schema 版本比当前程序新：%s"), msg)
	case strings.Contains(msg, "unknown category"):
		return fmt.Sprintf(tr("未知的分类（category）：%s"), msg)
	case strings.Contains(msg, "must not contain NUL or a line break"):
		return fmt.Sprintf(tr("元数据不能包含 NUL 或换行：%s"), msg)
	case strings.Contains(msg, "is too long"):
		return fmt.Sprintf(tr("元数据超长：%s"), msg)
	case strings.Contains(msg, "too many"):
		return fmt.Sprintf(tr("标签或适用项太多：%s"), msg)
	case strings.Contains(msg, "is empty"):
		return fmt.Sprintf(tr("标签或适用项不能为空：%s"), msg)
	case strings.Contains(msg, "duplicate check id"):
		return fmt.Sprintf(tr("检查项 id 重复：%s"), msg)
	case strings.Contains(msg, "has no id"):
		return fmt.Sprintf(tr("有检查项缺少 id：%s"), msg)
	case strings.Contains(msg, "needs exactly one of path, all or any"):
		return fmt.Sprintf(tr("每条检查只能填 path、all、any 其中一个：%s"), msg)
	case strings.Contains(msg, "unknown operator"):
		return fmt.Sprintf(tr("未知的比较符（op）：%s"), msg)
	case strings.Contains(msg, "needs a string pattern"):
		return fmt.Sprintf(tr("matches / not_matches 需要字符串：%s"), msg)
	case strings.Contains(msg, "cannot locate the user policies directory"):
		return tr("找不到用户目录（~/.hufu-ssh/policies）")
	case strings.Contains(msg, "is not a custom pack"):
		return fmt.Sprintf(tr("这不是用户目录里的自定义策略包，不能删除：%s"), msg)
	}
	return msg
}

// ── import / export JSON ───────────────────────────────────────────────────

// opsImportOpen toggles the 导入 JSON editor.
func (a *App) opsImportOpen() {
	op := a.ensureOps()
	op.importOpen = !op.importOpen
	op.importErr = ""
	op.importMsg = ""
	if op.importOpen && strings.TrimSpace(op.importText) == "" {
		op.importText = "{\n  \n}"
	}
	a.opsInvalidate()
}

// opsImportClose drops the import editor without writing anything.
func (a *App) opsImportClose() {
	op := a.ensureOps()
	op.importOpen = false
	op.importErr = ""
	a.opsInvalidate()
}

// opsImportSave imports one JSON document from the 导入 JSON editor: a runbook
// (a document with "steps") or a policy pack. The document is validated and
// saved into the user directory (~/.hufu-ssh/runbooks or ~/.hufu-ssh/policies)
// exactly like a save from the editor; an invalid document is refused in
// Chinese and nothing is written.
func (a *App) opsImportSave() {
	op := a.ensureOps()
	op.load()
	text := strings.TrimSpace(op.importText)
	if text == "" {
		op.importErr = tr("先把要导入的 JSON 粘贴进来")
		a.opsInvalidate()
		return
	}
	var probe struct {
		Steps json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal([]byte(text), &probe); err != nil {
		op.importErr = fmt.Sprintf(tr("JSON 解析失败：%s"), err.Error())
		a.opsInvalidate()
		return
	}
	var (
		id   string
		path string
		err  error
	)
	if len(probe.Steps) > 0 && string(probe.Steps) != "null" {
		var rb runbook.Runbook
		if e := json.Unmarshal([]byte(text), &rb); e != nil {
			op.importErr = fmt.Sprintf(tr("JSON 解析失败：%s"), e.Error())
			a.opsInvalidate()
			return
		}
		if e := runbook.ValidateName(rb.ID); e != nil {
			op.importErr = opsRunbookErrText(e)
			a.opsInvalidate()
			return
		}
		if e := runbook.Validate(rb); e != nil {
			op.importErr = opsRunbookErrText(e)
			a.opsInvalidate()
			return
		}
		path, err = a.saveRunbookOrLocal(rb)
		id = rb.ID
		if err != nil {
			op.importErr = fmt.Sprintf(tr("保存失败：%s"), opsRunbookErrText(err))
			a.opsInvalidate()
			return
		}
	} else {
		var pk checks.Pack
		if e := json.Unmarshal([]byte(text), &pk); e != nil {
			op.importErr = fmt.Sprintf(tr("JSON 解析失败：%s"), e.Error())
			a.opsInvalidate()
			return
		}
		path, err = checks.SavePack(pk)
		id = strings.TrimSpace(pk.ID)
		if err != nil {
			op.importErr = opsPackErrText(err)
			a.opsInvalidate()
			return
		}
	}
	op.importOpen = false
	op.importErr = ""
	a.opsReloadScenes()
	op.sceneSel = id
	op.importMsg = fmt.Sprintf(tr("已导入脚本 %s：%s"), id, path)
	a.opsInvalidate()
}

// opsExportScriptJSON writes the expanded script's JSON document under
// ~/.hufu-ssh/exports and shows where it went, so it can be shared or imported
// again on another machine.
func (a *App) opsExportScriptJSON() {
	op := a.ensureOps()
	op.load()
	sc, ok := op.sceneByID(op.sceneSel)
	if !ok {
		op.exportMsg = tr("先展开一个脚本")
		a.opsInvalidate()
		return
	}
	var (
		doc any
		err error
	)
	switch sc.kind {
	case opsSceneKindProfile:
		doc, err = checks.LoadProfile(sc.id)
	case opsSceneKindRunbook:
		doc, err = a.runbookByID(sc.id)
	default:
		doc, err = checks.LoadPack(sc.id)
	}
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
		a.opsInvalidate()
		return
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
		a.opsInvalidate()
		return
	}
	b = append(b, '\n')
	path, err := opsWriteExport("script-"+sc.id+"-"+time.Now().Format("20060102-150405")+".json", string(b))
	if err != nil {
		op.exportMsg = tr("导出失败：") + err.Error()
	} else {
		op.exportMsg = tr("已导出脚本 JSON：") + path
	}
	a.opsInvalidate()
}
