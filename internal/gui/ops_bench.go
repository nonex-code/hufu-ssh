package gui

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// This file is the host workbench's shared vocabulary (issue #41): the
// per-host conclusion that survives a restart, the plain-language text of a
// finding, the mapping from a failed check to the action or runbook that fixes
// it, and the facts grouped the way an operator reads them. Nothing here talks
// to a host or changes a kernel: it is the presentation layer the 运维 window
// and its entries on the title bar, the server manager and a session tab read.

// opsTone is a verdict colour role shared by the status dot, the conclusion
// banner and the fact markers.
type opsTone int

const (
	opsToneNone opsTone = iota // never checked (grey dot, no title-bar dot)
	opsToneOK
	opsToneWarn
	opsToneFail
)

// opsToneColor maps a tone to the theme's role colour.
func opsToneColor(tone opsTone, t *ui.Theme) ui.Color {
	switch tone {
	case opsToneOK:
		return t.Success
	case opsToneWarn:
		return t.Warning
	case opsToneFail:
		return t.Danger
	}
	return t.TextMuted
}

// opsStatusTone is the verdict of one host's last check run: any failure is
// red, only warnings yellow, clean green, never checked grey.
func opsStatusTone(ok bool, c checks.Counts) opsTone {
	if !ok {
		return opsToneNone
	}
	switch {
	case c.Fail > 0:
		return opsToneFail
	case c.Warn > 0:
		return opsToneWarn
	}
	return opsToneOK
}

// opsAction is one entry of the per-host "最近做过的动作" list.
type opsAction struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// opsHostStatus is what the workbench remembers about one host across
// restarts: the last conclusion and when it was taken, the pack it came from,
// the non-pass findings (so the overview still says what to fix), the last
// few changing actions the window ran there, and the history of its checkups
// (issue #41 phase 3, see ops_history.go).
type opsHostStatus struct {
	At      time.Time        `json:"at"`
	Target  string           `json:"target,omitempty"`
	Profile bool             `json:"profile,omitempty"`
	Counts  checks.Counts    `json:"counts"`
	Worst   []checks.Finding `json:"worst,omitempty"`
	Actions []opsAction      `json:"actions,omitempty"`
	// History is the host's last opsHistoryMax finished checkups, oldest
	// first. Absent in a v1/v2 file; migration seeds it from the fields
	// above (ops_history.go).
	History []opsHistoryEntry `json:"history,omitempty"`
	// TrendOpen is whether the overview's history list is expanded. It is
	// view state, never written to the file.
	TrendOpen bool `json:"-"`
}

// opsSceneRun is one scene's last run on a host (issue #43): when it ran and
// how it ended. Verdict is a machine word (ok / warn / fail) so the file stays
// language-neutral; the window turns it into words.
type opsSceneRun struct {
	At      time.Time `json:"at"`
	Verdict string    `json:"verdict,omitempty"`
	Dry     bool      `json:"dry,omitempty"`
}

// Verdicts of a scene's last run.
const (
	opsSceneVerdictOK   = "ok"
	opsSceneVerdictWarn = "warn"
	opsSceneVerdictFail = "fail"
)

// UnmarshalJSON reads both the current object shape and the v1 shape, which
// stored only the time ("scenes": {"prod": {"ssh-baseline": "2026-…"}}), so
// a status file written by an older build keeps loading.
func (r *opsSceneRun) UnmarshalJSON(b []byte) error {
	var at time.Time
	if err := json.Unmarshal(b, &at); err == nil {
		*r = opsSceneRun{At: at}
		return nil
	}
	type plain opsSceneRun
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*r = opsSceneRun(p)
	return nil
}

// opsStatusFile is ~/.hufu-ssh/ops-status.json: per host the last conclusion
// and actions, per host the last run of each scene (its verdict and time). A
// file that is missing or unreadable is an empty state, never a startup
// failure.
type opsStatusFile struct {
	Version int                               `json:"version"`
	Hosts   map[string]opsHostStatus          `json:"hosts,omitempty"`
	Scenes  map[string]map[string]opsSceneRun `json:"scenes,omitempty"` // host → scene id → last run
}

// opsStatusVersion 1 stored a bare timestamp per scene; 2 added the verdict
// beside it; 3 adds each host's checkup history (ops_history.go). All three
// shapes load: see opsSceneRun.UnmarshalJSON and migrateHistory.
const opsStatusVersion = 3

func opsStatusPath() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ops-status.json"), nil
}

func loadOpsStatusFile() opsStatusFile {
	out := opsStatusFile{
		Version: opsStatusVersion,
		Hosts:   map[string]opsHostStatus{},
		Scenes:  map[string]map[string]opsSceneRun{},
	}
	p, err := opsStatusPath()
	if err != nil {
		return out
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	var f opsStatusFile
	if err := json.Unmarshal(b, &f); err != nil {
		return out
	}
	if f.Hosts == nil {
		f.Hosts = map[string]opsHostStatus{}
	}
	if f.Scenes == nil {
		f.Scenes = map[string]map[string]opsSceneRun{}
	}
	f.migrateHistory()
	return f
}

func saveOpsStatusFile(f opsStatusFile) {
	p, err := opsStatusPath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return
	}
	b = append(b, '\n')
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
	}
}

// ensureStatuses loads the persisted workbench state once.
func (p *opsState) ensureStatuses() {
	if p.statusLoaded {
		return
	}
	p.statusLoaded = true
	f := loadOpsStatusFile()
	if p.statuses == nil {
		p.statuses = f.Hosts
	}
	if p.sceneRuns == nil {
		p.sceneRuns = f.Scenes
	}
	if p.statuses == nil {
		p.statuses = map[string]opsHostStatus{}
	}
	if p.sceneRuns == nil {
		p.sceneRuns = map[string]map[string]opsSceneRun{}
	}
}

func (p *opsState) saveStatuses() {
	saveOpsStatusFile(opsStatusFile{
		Version: opsStatusVersion,
		Hosts:   p.statuses,
		Scenes:  p.sceneRuns,
	})
}

// status returns the last remembered conclusion of one host.
func (p *opsState) status(host string) (opsHostStatus, bool) {
	if host == "" {
		return opsHostStatus{}, false
	}
	p.ensureStatuses()
	st, ok := p.statuses[host]
	return st, ok
}

// recordConclusion stores one check run's outcome for the host and persists
// it, keeping the action list that already belonged to the host. A run that
// explored the cached snapshot offline is not a new checkup, so it updates the
// last conclusion but appends nothing to the history (ops_history.go).
func (p *opsState) recordConclusion(host, target string, profile bool, counts checks.Counts, findings []checks.Finding, at time.Time) {
	if host == "" {
		return
	}
	p.ensureStatuses()
	st := p.statuses[host]
	st.At = at
	st.Target = target
	st.Profile = profile
	st.Counts = counts
	st.Worst = opsWorst(findings, 20)
	p.statuses[host] = st
	if !p.findingsCache {
		p.recordHistory(host, target, profile, counts, findings, at)
	}
	p.saveStatuses()
}

// addAction remembers one changing action the window ran on the host (safe
// run or runbook), newest last, at most six.
func (p *opsState) addAction(host, text string) {
	if host == "" || strings.TrimSpace(text) == "" {
		return
	}
	p.ensureStatuses()
	st := p.statuses[host]
	st.Actions = append(st.Actions, opsAction{At: time.Now(), Text: text})
	if len(st.Actions) > 6 {
		st.Actions = st.Actions[len(st.Actions)-6:]
	}
	p.statuses[host] = st
	p.saveStatuses()
}

// recentActions is the host's action log, newest first, capped at n.
func (p *opsState) recentActions(host string, n int) []opsAction {
	st, ok := p.status(host)
	if !ok || len(st.Actions) == 0 {
		return nil
	}
	out := make([]opsAction, 0, n)
	for i := len(st.Actions) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, st.Actions[i])
	}
	return out
}

// setSceneRun remembers when a scene last ran on a host and how it ended,
// and persists it, so the card still says it after a restart.
func (p *opsState) setSceneRun(host, scene string, run opsSceneRun) {
	if host == "" || scene == "" || run.At.IsZero() {
		return
	}
	p.ensureStatuses()
	if p.sceneRuns[host] == nil {
		p.sceneRuns[host] = map[string]opsSceneRun{}
	}
	p.sceneRuns[host][scene] = run
	p.saveStatuses()
}

// sceneRun is the last run of one scene on a host.
func (p *opsState) sceneRun(host, scene string) (opsSceneRun, bool) {
	p.ensureStatuses()
	if m := p.sceneRuns[host]; m != nil {
		if run, ok := m[scene]; ok && !run.At.IsZero() {
			return run, true
		}
	}
	return opsSceneRun{}, false
}

// recordSceneRun stores one finished run under its scene id. Only an id that
// is a scene card of the catalogue is remembered: running a pack that is not a
// scene (a *-post re-check) leaves the file alone.
func (p *opsState) recordSceneRun(host, id string, run opsSceneRun) {
	if _, ok := p.sceneByID(id); !ok {
		return
	}
	p.setSceneRun(host, id, run)
}

// conclusion is what the window's banner, one-line conclusion and overview
// read: the current session's run when there is one, else the persisted
// conclusion of the host.
func (p *opsState) conclusion() (checks.Counts, time.Time, bool) {
	if p.counts != nil {
		return *p.counts, p.findingsAt, true
	}
	if st, ok := p.status(p.host); ok && !st.At.IsZero() {
		return st.Counts, st.At, true
	}
	return checks.Counts{}, time.Time{}, false
}

// currentFindings returns the findings the overview and the report list: the
// current session's run, or the persisted worst findings after a restart.
func (p *opsState) currentFindings() []checks.Finding {
	if len(p.findings) > 0 {
		return p.findings
	}
	if st, ok := p.status(p.host); ok {
		return st.Worst
	}
	return nil
}

// opsVerdictWord is the one-word conclusion the banner and the header show.
func opsVerdictWord(c checks.Counts) string {
	switch {
	case c.Fail > 0:
		return tr("有风险")
	case c.Warn > 0:
		return tr("需注意")
	}
	return tr("正常")
}

// opsCheckedAgo is "10 分钟前体检" / "还没体检过".
func opsCheckedAgo(at time.Time) string {
	if at.IsZero() {
		return tr("还没体检过")
	}
	return fmt.Sprintf(tr("%s体检"), shortAgo(at))
}

// opsConclusionLine is the header's one-line conclusion, e.g.
// 「需注意 · 失败 3 · 警告 3 · 10 分钟前体检」.
func opsConclusionLine(st opsHostStatus, ok bool) string {
	if !ok {
		return tr("还没体检过")
	}
	c := st.Counts
	if st.At.IsZero() {
		return fmt.Sprintf(tr("%s · 失败 %d · 警告 %d"), opsVerdictWord(c), c.Fail, c.Warn)
	}
	return fmt.Sprintf(tr("%s · 失败 %d · 警告 %d · %s"),
		opsVerdictWord(c), c.Fail, c.Warn, opsCheckedAgo(st.At))
}

// opsMenuConclusion is the title-bar button's right-click line:
// 「通过 6 · 失败 3 · 警告 3 · 10 分钟前」.
func opsMenuConclusion(st opsHostStatus, ok bool) string {
	if !ok || st.At.IsZero() {
		return tr("还没体检过")
	}
	c := st.Counts
	return fmt.Sprintf(tr("通过 %d · 失败 %d · 警告 %d · %s"),
		c.Pass, c.Fail, c.Warn, shortAgo(st.At))
}

// ── findings in plain words ────────────────────────────────────────────────

// opsResultWord is the Chinese word of one finding result.
func opsResultWord(r checks.Result) string {
	switch r {
	case checks.Pass:
		return tr("通过")
	case checks.Fail:
		return tr("失败")
	case checks.Warn:
		return tr("警告")
	case checks.Skip:
		return tr("跳过")
	}
	return string(r)
}

// opsResultRank orders the checks page: failure first, then warnings, skips and
// passes last.
func opsResultRank(r checks.Result) int {
	switch r {
	case checks.Fail:
		return 0
	case checks.Warn:
		return 1
	case checks.Skip:
		return 2
	}
	return 3
}

// opsSortedFindings returns a copy sorted fail → warn → skip → pass, stable
// inside one result so a pack's own order survives.
func opsSortedFindings(in []checks.Finding) []checks.Finding {
	out := append([]checks.Finding(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		return opsResultRank(out[i].Result) < opsResultRank(out[j].Result)
	})
	return out
}

// opsWorst is the first n failed/warned findings in that order.
func opsWorst(in []checks.Finding, n int) []checks.Finding {
	out := make([]checks.Finding, 0, n)
	for _, f := range opsSortedFindings(in) {
		if f.Result != checks.Fail && f.Result != checks.Warn {
			continue
		}
		out = append(out, f)
		if len(out) >= n {
			break
		}
	}
	return out
}

// opsFindingTitle is the finding's own title, falling back to its id for a
// pack that left the title out.
func opsFindingTitle(f checks.Finding) string {
	if strings.TrimSpace(f.Title) != "" {
		// A check's title comes from the pack's JSON (Chinese); the English
		// catalog carries it when there is one (lang_checks_packs.go).
		return tr(f.Title)
	}
	return f.ID
}

var opsEvidenceRe = regexp.MustCompile(`^(.+?) = (.*), want (\w+) (.*)$`)

// opsPlainEvidence turns the raw condition string ("sshd.effective.
// PermitRootLogin = \"yes\", want eq \"no\"") into one sentence an operator
// reads; the raw string stays under 详情.
func opsPlainEvidence(f checks.Finding) string {
	ev := strings.TrimSpace(f.Evidence)
	if f.Result == checks.Skip {
		if strings.HasSuffix(ev, " is not present in the snapshot") {
			path := strings.TrimSuffix(ev, " is not present in the snapshot")
			return fmt.Sprintf(tr("快照里没有这一项（%s），无法判断"), strings.TrimSpace(path))
		}
		return tr("快照里没有这一项，无法判断")
	}
	if m := opsEvidenceRe.FindStringSubmatch(ev); m != nil {
		got := strings.Trim(m[2], `"`)
		op, want := m[3], strings.Trim(m[4], `"`)
		switch op {
		case "eq":
			return fmt.Sprintf(tr("当前值 %s，要求为 %s"), got, want)
		case "ne":
			return fmt.Sprintf(tr("当前值 %s，不能是 %s"), got, want)
		case "lt":
			return fmt.Sprintf(tr("当前值 %s，要求小于 %s"), got, want)
		case "gt":
			return fmt.Sprintf(tr("当前值 %s，要求大于 %s"), got, want)
		case "matches":
			return fmt.Sprintf(tr("当前值 %s，要求匹配 %s"), got, want)
		case "not_matches":
			return fmt.Sprintf(tr("当前值 %s，要求不匹配 %s"), got, want)
		}
	}
	if f.Result == checks.Pass {
		return tr("满足这条检查的取值要求")
	}
	return tr("不满足这条检查的取值要求")
}

// ── recommendations: failed finding → the action or runbook that fixes it ──

// opsSuggestion is one row of 「针对这次巡检的建议」: the finding that failed
// and the action or runbook that addresses it, in words a human reads.
type opsSuggestion struct {
	FindingID    string
	FindingTitle string
	Kind         string // "safe" or "runbook"
	Target       string // safe wrapper name or runbook id
	Title        string // Chinese display name of the target
	What         string // 会改什么
	Rollback     string // 怎么回滚
}

// opsRemedyRule maps one class of failed checks to the action or runbook that
// fixes it. The keywords are matched against the finding's id and title, so a
// user pack written in the same style maps too.
type opsRemedyRule struct {
	keywords []string
	kind     string
	target   string
	what     string
	rollback string
}

var opsRemedyRules = []opsRemedyRule{
	{
		keywords: []string{"no-root-login", "permitrootlogin"},
		kind:     "runbook", target: "ssh-hardening",
		what:     "逐键修改 sshd_config：禁止 root 直接登录、关闭口令认证、降低 MaxAuthTries；每步先备份再改，改完用 sshd -t 校验。",
		rollback: "每步改前备份在 /var/backups/hufu-ssh/；校验失败会自动回滚，也可按步骤卡里的备份路径拷回。",
	},
	{
		keywords: []string{"max-auth-tries"},
		kind:     "runbook", target: "ssh-hardening",
		what:     "把 sshd_config 的 MaxAuthTries 降到 3，改前备份、改后 sshd -t 校验。",
		rollback: "改前备份在 /var/backups/hufu-ssh/；校验失败会自动回滚。",
	},
	{
		keywords: []string{"authentication-off", "auth-off"},
		kind:     "runbook", target: "ssh-hardening",
		what:     "把 sshd_config 的 PasswordAuthentication 改为 no，改前备份、改后校验并 reload。",
		rollback: "改前备份在 /var/backups/hufu-ssh/；校验失败会自动回滚。",
	},
	{
		keywords: []string{"config-perms"},
		kind:     "safe", target: "ssh_safe_chmod",
		what:     "把 /etc/ssh/sshd_config 的权限收紧为 600。",
		rollback: "改前权限会记在计划里，按它 chmod 回去即可。",
	},
	{
		keywords: []string{"no-empty-", "空口令"},
		kind:     "runbook", target: "account-rotate",
		what:     "锁定空口令账户的口令（passwd -l），备份 passwd/shadow/group/sudoers/sshd_config 后重采事实复检。",
		rollback: "账户备份是一个目录，报告里给出路径与人工还原步骤。",
	},
	{
		keywords: []string{"sudo-nopasswd", "nopasswd"},
		kind:     "safe", target: "ssh_safe_account",
		what:     "改 sudoers 去掉 NOPASSWD 条目，改前备份并校验 sudo 仍可用。",
		rollback: "改前备份在 /var/backups/hufu-ssh/，校验失败会自动回滚。",
	},
	{
		keywords: []string{"openssh", "openssh-server"},
		kind:     "runbook", target: "openssh-upgrade",
		what:     "升级 openssh-server 包并 reload sshd，再复检版本与配置语法。",
		rollback: "包升级没有自动回滚点：失败即停，按升级前采集的事实和包管理器提示人工处理。",
	},
	{
		keywords: []string{"openssl", "cve"},
		kind:     "runbook", target: "cve-remediate",
		what:     "升级 OpenSSL / OpenSSH 补丁并 reload sshd，再复检版本与配置。",
		rollback: "包升级没有自动回滚点：失败即停，按升级前事实人工处理。",
	},
}

// opsRuleFor finds the rule for one failed finding.
func opsRuleFor(f checks.Finding) (opsRemedyRule, bool) {
	hay := strings.ToLower(f.ID + " " + f.Title)
	for _, r := range opsRemedyRules {
		for _, k := range r.keywords {
			if strings.Contains(hay, strings.ToLower(k)) {
				return r, true
			}
		}
	}
	return opsRemedyRule{}, false
}

// opsRemedyAvailable reports whether the action or runbook a rule names exists
// on this machine: a suggestion never points at something that cannot run.
func (a *App) opsRemedyAvailable(op *opsState, r opsRemedyRule) bool {
	switch r.kind {
	case "safe":
		return safeops.Known(r.target)
	case "runbook":
		op.loadRunbookInfo()
		_, ok := op.rbInfo[r.target]
		return ok
	}
	return false
}

// remedyTitle is the Chinese name of the suggested target.
func (a *App) opsRemedyTitle(op *opsState, r opsRemedyRule) string {
	if r.kind == "runbook" {
		// A runbook is recommended by the title of its own file: since issue
		// #43 the 场景 page names every card by that title too, so the
		// suggestion and the scene card read the same.
		op.loadRunbookInfo()
		if info, ok := op.rbInfo[r.target]; ok && info.Title != "" {
			return tr(info.Title)
		}
		return r.target
	}
	return opsSafeDisplayName(r.target)
}

// opsSuggestionFor is the suggestion for one finding, if it has one.
func (a *App) opsSuggestionFor(op *opsState, f checks.Finding) (opsSuggestion, bool) {
	r, ok := opsRuleFor(f)
	if !ok || !a.opsRemedyAvailable(op, r) {
		return opsSuggestion{}, false
	}
	return opsSuggestion{
		FindingID:    f.ID,
		FindingTitle: opsFindingTitle(f),
		Kind:         r.kind,
		Target:       r.target,
		Title:        a.opsRemedyTitle(op, r),
		What:         tr(r.what),
		Rollback:     tr(r.rollback),
	}, true
}

// opsSuggestions lists the fixes for the host's failed findings, one per
// target, in the severity order the checks page uses.
func (a *App) opsSuggestions(op *opsState) []opsSuggestion {
	var out []opsSuggestion
	seen := map[string]bool{}
	for _, f := range opsSortedFindings(op.currentFindings()) {
		if f.Result != checks.Fail {
			continue
		}
		s, ok := a.opsSuggestionFor(op, f)
		if !ok || seen[s.Kind+"\x00"+s.Target] {
			continue
		}
		seen[s.Kind+"\x00"+s.Target] = true
		out = append(out, s)
	}
	return out
}

// ── safe actions: Chinese names, purpose groups, plan wording ──────────────

// opsSafeMeta is the Chinese name and the purpose group of one safe wrapper.
// The wrapper id stays as the small subtitle, never the title.
type opsSafeMeta struct {
	Group string
	Name  string
}

var opsSafeMetas = map[string]opsSafeMeta{
	"ssh_safe_write":      {"文件与配置", "安全写文件"},
	"ssh_safe_rm":         {"文件与配置", "安全删除文件"},
	"ssh_safe_chmod":      {"文件与配置", "安全改权限"},
	"ssh_safe_chown":      {"文件与配置", "安全改属主"},
	"ssh_safe_rsync":      {"文件与配置", "安全同步目录"},
	"ssh_safe_dd":         {"文件与配置", "安全写盘"},
	"ssh_safe_mkfs":       {"文件与配置", "安全格式化磁盘"},
	"ssh_safe_mount":      {"文件与配置", "安全挂载或卸载"},
	"ssh_safe_config_set": {"文件与配置", "安全改配置项"},
	"ssh_safe_service":    {"服务与系统", "安全服务操作"},
	"ssh_safe_system":     {"服务与系统", "安全系统操作"},
	"ssh_safe_kill":       {"服务与系统", "安全结束进程"},
	"ssh_safe_package":    {"服务与系统", "安全包操作"},
	"ssh_safe_account":    {"账号与安全", "安全账号操作"},
	"ssh_safe_firewall":   {"账号与安全", "安全防火墙规则"},
	"ssh_safe_cron":       {"账号与安全", "安全计划任务"},
}

// opsSafeGroupOrder is the order the 整改 page lists the purpose groups in.
var opsSafeGroupOrder = []string{"文件与配置", "服务与系统", "账号与安全", "其它"}

// opsSafeDisplayName is the Chinese name of one safe wrapper.
func opsSafeDisplayName(id string) string {
	if m, ok := opsSafeMetas[id]; ok {
		return tr(m.Name)
	}
	if d, ok := safeops.Describe(id); ok && d != "" {
		return d
	}
	return id
}

// opsSafeGroupKey is the untranslated purpose group of one wrapper; a wrapper
// this build does not know lands in 其它 rather than disappearing.
func opsSafeGroupKey(id string) string {
	if m, ok := opsSafeMetas[id]; ok {
		return m.Group
	}
	return "其它"
}

// opsFieldText is a Chinese field label and hint for the remediation form.
type opsFieldText struct {
	Label string
	Hint  string
}

var opsFieldTexts = map[string]opsFieldText{
	"path":         {"路径", "主机上的文件或目录路径"},
	"paths":        {"路径列表", "一个或多个路径，用逗号或换行分隔"},
	"content":      {"内容", "写入文件的新内容"},
	"mode":         {"权限", "如 0644 或 u+x"},
	"owner":        {"属主", "用户名或 uid"},
	"group":        {"属组", "组名或 gid"},
	"name":         {"名称", "服务名、进程名或账户名，按动作而定"},
	"action":       {"操作", "要执行的动作，从选项里选一个"},
	"command":      {"命令", "要执行的命令文本"},
	"args":         {"参数", "附加参数，可选"},
	"package":      {"软件包", "包名"},
	"source":       {"源", "源目录、文件或设备"},
	"target":       {"目标", "目标目录或挂载点"},
	"input":        {"输入", "输入普通文件"},
	"output":       {"输出", "输出普通文件"},
	"bs":           {"块大小", "如 4M"},
	"count":        {"块数", "0 表示全部"},
	"allow_device": {"允许块设备", "true 或 false"},
	"device":       {"设备", "块设备路径"},
	"fstype":       {"文件系统类型", "如 ext4"},
	"options":      {"挂载选项", "mount -o 的可选参数"},
	"recursive":    {"递归", "true 或 false"},
	"signal":       {"信号", "如 TERM、KILL"},
	"force":        {"强制", "true 或 false"},
	"pid":          {"PID", "进程号"},
	"backend":      {"防火墙后端", "iptables、nft、ufw 或 firewalld"},
	"key":          {"配置键", "要修改的配置键名"},
	"value":        {"配置值", "配置键的新值"},
	"user":         {"账号", "目标用户名"},
	"delete":       {"删除多余文件", "true 或 false"},
}

// opsFieldLabel is the Chinese label of one form field.
func opsFieldLabel(f opsField) string {
	if t, ok := opsFieldTexts[f.name]; ok {
		return tr(t.Label)
	}
	return f.name
}

// opsFieldHint is the Chinese hint of one form field, falling back to the
// schema's own description (authored by safeops) when the field is unknown.
func opsFieldHint(f opsField) string {
	if t, ok := opsFieldTexts[f.name]; ok {
		return tr(t.Hint)
	}
	return f.desc
}

// opsFieldValueOf reads one form field's current text.
func opsFieldValueOf(fields []opsField, name string) string {
	for _, f := range fields {
		if f.name == name {
			return strings.TrimSpace(f.value)
		}
	}
	return ""
}

// opsActionSummary is the short Chinese phrase of what a safe action does to
// its target, e.g. 「写入 /etc/motd」 (the confirm bar and the plan read it).
func opsActionSummary(tool string, fields []opsField, spec *safeops.Spec) string {
	val := func(name string) string { return opsFieldValueOf(fields, name) }
	switch tool {
	case "ssh_safe_write":
		if p := val("path"); p != "" {
			return fmt.Sprintf(tr("写入 %s"), p)
		}
	case "ssh_safe_rm":
		if p := val("paths"); p != "" {
			return fmt.Sprintf(tr("删除 %s"), p)
		}
	case "ssh_safe_chmod":
		if p := val("path"); p != "" {
			if m := val("mode"); m != "" {
				return fmt.Sprintf(tr("改 %s 的权限为 %s"), p, m)
			}
			return fmt.Sprintf(tr("改 %s 的权限"), p)
		}
	case "ssh_safe_chown":
		if p := val("path"); p != "" {
			return fmt.Sprintf(tr("改 %s 的属主"), p)
		}
	case "ssh_safe_config_set":
		if p := val("path"); p != "" {
			if k := val("key"); k != "" {
				return fmt.Sprintf(tr("改 %s 的 %s"), p, k)
			}
			return fmt.Sprintf(tr("修改 %s"), p)
		}
	case "ssh_safe_service":
		if n := val("name"); n != "" {
			if a := val("action"); a != "" {
				return fmt.Sprintf(tr("%s 服务 %s"), a, n)
			}
			return fmt.Sprintf(tr("操作服务 %s"), n)
		}
	case "ssh_safe_system":
		if a := val("action"); a != "" {
			if a == "sysctl" && val("key") != "" {
				return fmt.Sprintf(tr("改内核参数 %s"), val("key"))
			}
			if a == "sysctl" {
				return tr("改内核参数")
			}
			return fmt.Sprintf(tr("执行系统动作 %s"), a)
		}
	case "ssh_safe_account":
		if a := val("action"); a != "" {
			if u := val("user"); u != "" {
				return fmt.Sprintf(tr("%s 账号 %s"), a, u)
			}
			return fmt.Sprintf(tr("执行账号动作 %s"), a)
		}
	case "ssh_safe_package":
		if pkg := val("package"); pkg != "" {
			if a := val("action"); a != "" {
				return fmt.Sprintf(tr("%s 软件包 %s"), a, pkg)
			}
			return fmt.Sprintf(tr("操作软件包 %s"), pkg)
		}
	case "ssh_safe_firewall":
		if b := val("backend"); b != "" {
			return fmt.Sprintf(tr("修改 %s 防火墙规则"), b)
		}
	case "ssh_safe_cron":
		if a := val("action"); a != "" {
			return fmt.Sprintf(tr("修改计划任务（%s）"), a)
		}
	case "ssh_safe_kill":
		if p := val("pid"); p != "" {
			return fmt.Sprintf(tr("结束进程 %s"), p)
		}
		if n := val("name"); n != "" {
			return fmt.Sprintf(tr("结束进程 %s"), n)
		}
	}
	if spec != nil && len(spec.Plan) > 0 {
		return spec.Plan[0]
	}
	return opsSafeDisplayName(tool)
}

// opsActionImpact says in one Chinese sentence what the action interrupts:
// restarts, disconnects, network — or nothing.
func opsActionImpact(tool string, fields []opsField) string {
	val := func(name string) string { return opsFieldValueOf(fields, name) }
	switch tool {
	case "ssh_safe_service":
		name, act := strings.ToLower(val("name")), val("action")
		if name == "sshd" || name == "ssh" {
			if act == "restart" {
				return tr("会重启 sshd：现有 SSH 会话会被断开，新登录会短暂失败。")
			}
			if act == "reload" {
				return tr("会 reload sshd：不断开现有会话，配置立即生效。")
			}
		}
		if act == "stop" || act == "disable" || act == "mask" {
			return fmt.Sprintf(tr("会停止或禁用服务 %s：依赖它的功能会中断。"), val("name"))
		}
		return fmt.Sprintf(tr("会变更服务 %s 的状态。"), val("name"))
	case "ssh_safe_system":
		switch val("action") {
		case "reboot", "shutdown":
			return tr("主机会重启或关机：所有会话都会断开。")
		case "sysctl":
			return tr("改内核参数并立即生效，可能影响网络或内存行为。")
		}
	case "ssh_safe_firewall":
		return tr("改防火墙规则：可能断开现有连接或挡住某些端口。")
	case "ssh_safe_kill":
		return tr("结束进程：依赖它的服务或会话会中断。")
	case "ssh_safe_mkfs", "ssh_safe_dd", "ssh_safe_mount":
		return tr("会写盘或改挂载：数据可能丢失，挂载点会短暂不可用。")
	case "ssh_safe_package":
		return tr("安装、升级或卸载软件包：相关服务可能需要重启。")
	case "ssh_safe_config_set":
		if strings.Contains(val("path"), "sshd") {
			return tr("会改 sshd_config 并在改后校验，失败自动回滚；reload 才会断开新连接所需的重载。")
		}
		return tr("只改这一个配置键，改后立即校验，失败自动回滚。")
	case "ssh_safe_account":
		return tr("改账号、口令或 sudoers：登录方式与权限会变化。")
	}
	return tr("不重启服务、不断开连接，只改上面列出的目标。")
}

// opsActionRollback says where the backup is and how to restore it.
func opsActionRollback(spec *safeops.Spec) string {
	if spec == nil {
		return tr("先生成计划，才知道备份在哪、怎么恢复。")
	}
	switch {
	case spec.Backup != "" && spec.Rollback != "":
		return fmt.Sprintf(tr("备份在 %s；恢复：%s"), spec.Backup, spec.Rollback)
	case spec.Backup != "":
		return fmt.Sprintf(tr("备份在 %s；出问题时把它拷回原处。"), spec.Backup)
	case spec.Rollback != "":
		return spec.Rollback
	}
	return tr("这个动作不改主机，不需要回滚。")
}

// ── runbook info (Chinese name, one sentence, steps, read-only or changing) ─

// opsRunbookInfo is what the 整改 page shows for one runbook without reading
// it off disk every frame.
type opsRunbookInfo struct {
	ID      string
	Title   string
	Desc    string
	Steps   int
	Changes bool // has a safe step, so it may change the host
}

// loadRunbookInfo loads the runbook metadata once, after loadLists filled the
// entry list.
func (p *opsState) loadRunbookInfo() {
	if p.rbInfo != nil {
		return
	}
	p.rbInfo = map[string]opsRunbookInfo{}
	for _, e := range p.runbooks {
		info := opsRunbookInfo{ID: e.ID, Title: e.Title, Steps: e.Steps}
		if rb, err := runbook.LoadByName(e.ID); err == nil {
			if rb.Title != "" {
				info.Title = rb.Title
			}
			info.Desc = rb.Description
			info.Steps = len(rb.Steps)
			for _, s := range rb.Steps {
				if s.Kind() == runbook.KindSafe {
					info.Changes = true
					break
				}
			}
		}
		p.rbInfo[e.ID] = info
	}
}

// runbookInfo returns one runbook's metadata.
func (p *opsState) runbookInfo(id string) opsRunbookInfo {
	p.loadRunbookInfo()
	if info, ok := p.rbInfo[id]; ok {
		return info
	}
	return opsRunbookInfo{ID: id, Title: id}
}

// ── facts grouped the way an operator reads them ───────────────────────────

// opsFactRow is one row of the 事实 page: the Chinese label, the value in
// monospace, and an optional status marker.
type opsFactRow struct {
	Label string
	Value string
	Mono  bool
	Badge string
	Tone  opsTone
}

// opsFactGroup is one card of the 事实 page.
type opsFactGroup struct {
	Title string
	Rows  []opsFactRow
}

var opsPortServices = map[int]string{
	22:    "sshd",
	25:    "smtp",
	53:    "dns",
	80:    "nginx/httpd",
	443:   "nginx/httpd",
	3306:  "mysql/mariadb",
	5432:  "postgresql",
	6379:  "redis",
	27017: "mongod",
}

// opsPortOf reads the local port out of one listening socket line
// ("tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*").
func opsPortOf(listen string) int {
	fields := strings.Fields(listen)
	for i := len(fields) - 1; i >= 0; i-- {
		f := fields[i]
		if strings.HasSuffix(f, ":*") {
			continue
		}
		if j := strings.LastIndex(f, ":"); j >= 0 && j < len(f)-1 {
			if n, err := strconv.Atoi(f[j+1:]); err == nil {
				return n
			}
		}
	}
	return 0
}

// opsPortService names the service listening on a socket line, when the port
// is one the well-known table knows.
func opsPortService(listen string) string {
	if svc, ok := opsPortServices[opsPortOf(listen)]; ok {
		return svc
	}
	return ""
}

// opsListenText joins the listening sockets and annotates each one with the
// service that listens there when it can be matched.
func opsListenText(items []string, max int) string {
	if len(items) == 0 {
		return "—"
	}
	shown := items
	if max > 0 && len(shown) > max {
		shown = shown[:max]
	}
	parts := make([]string, 0, len(shown))
	for _, it := range shown {
		if svc := opsPortService(it); svc != "" {
			parts = append(parts, fmt.Sprintf(tr("%s（由 %s 在听）"), it, svc))
		} else {
			parts = append(parts, it)
		}
	}
	out := strings.Join(parts, " · ")
	if len(items) > len(shown) {
		out += fmt.Sprintf(tr(" … 共 %d 条"), len(items))
	}
	return out
}

// opsFactGroups splits a snapshot into the five cards the 事实 page draws:
// 系统 / SSH / 账号 / 网络与服务 / 审计与时钟.
func opsFactGroups(f facts.Facts) []opsFactGroup {
	dash := func(s string) string {
		if strings.TrimSpace(s) == "" {
			return "—"
		}
		return s
	}
	sys := []opsFactRow{
		{Label: tr("发行版"), Value: dash(strings.TrimSpace(f.OS.ID + " " + f.OS.VersionID)), Mono: true},
		{Label: tr("内核"), Value: dash(strings.TrimSpace(f.OS.Kernel + " " + f.OS.Arch)), Mono: true},
		{Label: tr("重启需求"), Value: opsYesNo(f.Reboot.Required)},
	}
	if f.Reboot.Required {
		sys[2].Badge = tr("需要重启")
		sys[2].Tone = opsToneWarn
	}
	if len(f.Unsupported) > 0 {
		sys = append(sys, opsFactRow{Label: tr("未支持"), Value: strings.Join(f.Unsupported, "; ")})
	}
	ssh := []opsFactRow{
		{Label: tr("sshd 版本"), Value: dash(f.SSHd.Version), Mono: true},
		{Label: tr("sshd 配置检查"), Value: opsConfigTestText(f.SSHd.ConfigTestRC)},
	}
	switch {
	case f.SSHd.ConfigTestRC == 0:
		ssh[1].Badge = tr("sshd 配置 通过")
		ssh[1].Tone = opsToneOK
	case f.SSHd.ConfigTestRC > 0:
		ssh[1].Badge = tr("sshd 配置 失败")
		ssh[1].Tone = opsToneFail
	}
	acct := []opsFactRow{
		{Label: tr("空密码账号"), Value: opsNamesText(f.Users.EmptyPassword), Mono: true},
		{Label: tr("免密 sudo"), Value: opsNamesText(f.Users.SudoNopasswd), Mono: true},
	}
	if f.Users.EmptyPassword != nil {
		if n := len(f.Users.EmptyPassword); n > 0 {
			acct[0].Badge = fmt.Sprintf(tr("空口令账号 %d 个"), n)
			acct[0].Tone = opsToneFail
		} else {
			acct[0].Badge = tr("没有空口令账号")
			acct[0].Tone = opsToneOK
		}
	}
	if n := len(f.Users.SudoNopasswd); n > 0 {
		acct[1].Badge = fmt.Sprintf(tr("免密 sudo %d 个"), n)
		acct[1].Tone = opsToneWarn
	}
	net := []opsFactRow{
		{Label: tr("监听端口"), Value: opsListenText(f.Net.Listening, 4), Mono: true},
		{Label: tr("防火墙"), Value: opsListText(f.Net.Firewall, 2), Mono: true},
	}
	audit := []opsFactRow{
		{Label: tr("审计与 NTP"), Value: opsAuditText(f.Audit), Mono: true},
	}
	return []opsFactGroup{
		{Title: tr("系统"), Rows: sys},
		{Title: tr("SSH"), Rows: ssh},
		{Title: tr("账号"), Rows: acct},
		{Title: tr("网络与服务"), Rows: net},
		{Title: tr("审计与时钟"), Rows: audit},
	}
}

// ── exports: a Markdown report and a facts snapshot on disk ────────────────

// opsExportDir is where the workbench writes exports: ~/.hufu-ssh/exports.
func opsExportDir() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "exports"), nil
}

// opsSafeFileName turns a host alias into one file name component.
func opsSafeFileName(s string) string {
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
		return "host"
	}
	return b.String()
}

// opsWriteExport writes one export file and returns its path.
func opsWriteExport(name, body string) (string, error) {
	dir, err := opsExportDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, opsSafeFileName(name))
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// opsHostAddr is the host's address without the port, for the confirm bar's
// 「prod（10.0.0.5）」 and the report header. Empty when the host is not a
// saved connection (a temporary one has no address here).
func (a *App) opsHostAddr(host string) string {
	for _, h := range a.snapshot().hosts {
		if h.Alias != host {
			continue
		}
		addr := strings.TrimSpace(h.Addr)
		if addr == "" {
			return ""
		}
		if hst, _, err := net.SplitHostPort(addr); err == nil {
			return hst
		}
		if i := strings.LastIndex(addr, ":"); i > 0 && !strings.Contains(addr, "://") {
			return addr[:i]
		}
		return addr
	}
	return ""
}

// opsReportMarkdown is the exported report: host, time, counts, every
// failed/warned finding with its evidence, and the actions this window ran.
func (a *App) opsReportMarkdown(op *opsState) string {
	var b strings.Builder
	host := op.host
	b.WriteString(fmt.Sprintf(tr("# 主机体检报告 — %s"), host) + "\n\n")
	if addr := a.opsHostAddr(host); addr != "" {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s（%s）"), host, addr) + "\n")
	} else {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s"), host) + "\n")
	}
	counts, at, ok := op.conclusion()
	if ok {
		if !at.IsZero() {
			b.WriteString(fmt.Sprintf(tr("- 体检时间：%s"), at.Format("2006-01-02 15:04:05")) + "\n")
		}
		b.WriteString(fmt.Sprintf(tr("- 结论：%s"), opsVerdictWord(counts)) + "\n")
		b.WriteString(fmt.Sprintf(tr("- 计数：通过 %d / 失败 %d / 警告 %d / 跳过 %d"),
			counts.Pass, counts.Fail, counts.Warn, counts.Skip) + "\n")
	} else {
		b.WriteString(tr("- 结论：还没体检过") + "\n")
	}
	if op.findingsFor != "" {
		b.WriteString(fmt.Sprintf(tr("- 策略：%s"), op.findingsFor) + "\n")
	} else if st, ok := op.status(host); ok && st.Target != "" {
		b.WriteString(fmt.Sprintf(tr("- 策略：%s"), st.Target) + "\n")
	}
	b.WriteString("\n" + tr("## 失败与警告") + "\n\n")
	n := 0
	for _, f := range opsSortedFindings(op.currentFindings()) {
		if f.Result != checks.Fail && f.Result != checks.Warn {
			continue
		}
		n++
		b.WriteString(fmt.Sprintf("- [%s] %s（%s）\n", opsResultWord(f.Result), opsFindingTitle(f), f.ID))
		if f.Evidence != "" {
			b.WriteString("  - " + tr("证据") + ": `" + f.Evidence + "`\n")
		}
	}
	if n == 0 {
		b.WriteString(tr("（没有失败或警告项）") + "\n")
	}
	b.WriteString("\n" + tr("## 做过的动作") + "\n\n")
	if acts := op.recentActions(host, 3); len(acts) > 0 {
		for _, act := range acts {
			b.WriteString(fmt.Sprintf("- %s %s\n", act.At.Format("2006-01-02 15:04"), act.Text))
		}
	} else {
		b.WriteString(tr("（还没有做过改动主机的动作）") + "\n")
	}
	return b.String()
}
