package gui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// This file is the script pane's shared vocabulary (issue #41): the per-host
// conclusion that survives a restart, the plain-language text of a finding,
// the mapping from a failed check to the action or runbook that fixes it, and
// the facts grouped the way an operator reads them. Nothing here talks to a
// host or changes a kernel: it is the presentation layer the session's 脚本
// pane and the 脚本库 window read.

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

// opsStore is the persisted per-host memory of the script pane
// (~/.hufu-ssh/ops-status.json): the last conclusion of every host, its recent
// changing actions, the history of its checkups and the last run of every
// script. It hangs off the server's opsState (a.ops.store, one per server) so
// every session's 脚本 pane of that server reads and writes the same document;
// the 脚本库 window itself never touches it.
type opsStore struct {
	// serverID is whose document this store holds: the status lives with the
	// server (ops_status_get / ops_status_save), so two servers never share
	// one store.
	serverID  string
	loaded    bool
	app       *App // the window whose server holds the document (nil in tests)
	statuses  map[string]opsHostStatus
	sceneRuns map[string]map[string]opsSceneRun
}

// loadOpsStatus reads the ops workbench's per-host memory of the server in
// front (ops_status_get). The first time the server has nothing yet and this
// machine carries a pre-mux ops-status.json, that file is imported (saved
// through ops_status_save) so an upgrade does not look like lost history.
// Without a connection (a headless window) the local file is read
// directly.
func (a *App) loadOpsStatus() opsStatusFile {
	return a.loadOpsStatusFor(a.curServerID())
}

// loadOpsStatusFor is loadOpsStatus on one server's connection: the document is
// that server's, so loading it never reads another server's status.
func (a *App) loadOpsStatusFor(serverID string) opsStatusFile {
	rc := a.serverClientFor(serverID)
	if rc == nil {
		return loadOpsStatusFile()
	}
	resp, err := rc.DoTimeout(proto.Request{Op: proto.OpOpsStatusGet})
	if err != nil || resp.Error != nil {
		return emptyOpsStatusFile()
	}
	f := parseOpsStatus(resp.Data)
	if opsStatusEmpty(f) {
		if local := loadOpsStatusFile(); !opsStatusEmpty(local) {
			a.saveOpsStatusFor(serverID, local)
			return local
		}
	}
	return f
}

// saveOpsStatus writes the document to the server in front (ops_status_save);
// without a connection it writes the local file.
func (a *App) saveOpsStatus(f opsStatusFile) {
	a.saveOpsStatusFor(a.curServerID(), f)
}

// saveOpsStatusFor writes one server's document to that server.
func (a *App) saveOpsStatusFor(serverID string, f opsStatusFile) {
	rc := a.serverClientFor(serverID)
	if rc == nil {
		saveOpsStatusFile(f)
		return
	}
	data, err := json.Marshal(f)
	if err != nil {
		return
	}
	if resp, derr := rc.DoTimeout(proto.Request{Op: proto.OpOpsStatusSave, Args: data}); derr != nil || resp.Error != nil {
		if derr == nil {
			derr = errors.New(resp.Error.Message)
		}
		log.Printf("hufu-ssh: save ops status: %v", derr)
	}
}

// emptyOpsStatusFile is the zero document.
func emptyOpsStatusFile() opsStatusFile {
	return opsStatusFile{
		Version: opsStatusVersion,
		Hosts:   map[string]opsHostStatus{},
		Scenes:  map[string]map[string]opsSceneRun{},
	}
}

// parseOpsStatus turns the document ops_status_get answered with into the store
// shape, migrating an older version on the way.
func parseOpsStatus(data []byte) opsStatusFile {
	out := emptyOpsStatusFile()
	if len(data) == 0 {
		return out
	}
	var f opsStatusFile
	if err := json.Unmarshal(data, &f); err != nil {
		return out
	}
	if f.Hosts == nil {
		f.Hosts = map[string]opsHostStatus{}
	}
	if f.Scenes == nil {
		f.Scenes = map[string]map[string]opsSceneRun{}
	}
	if f.Version == 0 {
		f.Version = opsStatusVersion
	}
	f.migrateHistory()
	return f
}

// opsStatusEmpty reports a document that holds no host and no scene run.
func opsStatusEmpty(f opsStatusFile) bool {
	return len(f.Hosts) == 0 && len(f.Scenes) == 0
}

// opsStore returns the status store of the server in front, loading it once.
func (a *App) opsStore() *opsStore {
	return a.opsStoreFor(a.curServerID())
}

// opsStoreFor is one server's status store, loaded once from that server's
// connection: two servers keep two documents.
func (a *App) opsStoreFor(serverID string) *opsStore {
	s := &a.ensureOpsFor(serverID).store
	if s.loaded {
		return s
	}
	s.loaded = true
	s.app = a
	s.serverID = serverID
	f := a.loadOpsStatusFor(serverID)
	s.statuses = f.Hosts
	s.sceneRuns = f.Scenes
	if s.statuses == nil {
		s.statuses = map[string]opsHostStatus{}
	}
	if s.sceneRuns == nil {
		s.sceneRuns = map[string]map[string]opsSceneRun{}
	}
	return s
}

// save writes the store back through the server (ops_status_save).
func (s *opsStore) save() {
	doc := opsStatusFile{
		Version: opsStatusVersion,
		Hosts:   s.statuses,
		Scenes:  s.sceneRuns,
	}
	if s.app != nil {
		s.app.saveOpsStatusFor(s.serverID, doc)
		return
	}
	saveOpsStatusFile(doc)
}

// status returns the last remembered conclusion of one host.
func (s *opsStore) status(host string) (opsHostStatus, bool) {
	if host == "" {
		return opsHostStatus{}, false
	}
	st, ok := s.statuses[host]
	return st, ok
}

// recordConclusion stores one check run's outcome for the host and persists
// it, keeping the action list that already belonged to the host. appendHistory
// is false for a rerun against cached facts: it updates the last conclusion
// but appends nothing to the history (ops_history.go).
func (s *opsStore) recordConclusion(host, target string, profile bool, counts checks.Counts, findings []checks.Finding, at time.Time, appendHistory bool) {
	if host == "" {
		return
	}
	st := s.statuses[host]
	st.At = at
	st.Target = target
	st.Profile = profile
	st.Counts = counts
	st.Worst = opsWorst(findings, 20)
	s.statuses[host] = st
	if appendHistory {
		s.recordHistory(host, target, profile, counts, findings, at)
	}
	s.save()
}

// addAction remembers one changing action the script pane ran on the host
// (safe run or runbook), newest last, at most six.
func (s *opsStore) addAction(host, text string) {
	if host == "" || strings.TrimSpace(text) == "" {
		return
	}
	st := s.statuses[host]
	st.Actions = append(st.Actions, opsAction{At: time.Now(), Text: text})
	if len(st.Actions) > 6 {
		st.Actions = st.Actions[len(st.Actions)-6:]
	}
	s.statuses[host] = st
	s.save()
}

// recentActions is the host's action log, newest first, capped at n.
func (s *opsStore) recentActions(host string, n int) []opsAction {
	st, ok := s.status(host)
	if !ok || len(st.Actions) == 0 {
		return nil
	}
	out := make([]opsAction, 0, n)
	for i := len(st.Actions) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, st.Actions[i])
	}
	return out
}

// setSceneRun remembers when a script last ran on a host and how it ended,
// and persists it, so the picker still says it after a restart.
func (s *opsStore) setSceneRun(host, scene string, run opsSceneRun) {
	if host == "" || scene == "" || run.At.IsZero() {
		return
	}
	if s.sceneRuns[host] == nil {
		s.sceneRuns[host] = map[string]opsSceneRun{}
	}
	s.sceneRuns[host][scene] = run
	s.save()
}

// sceneRun is the last run of one script on a host.
func (s *opsStore) sceneRun(host, scene string) (opsSceneRun, bool) {
	if m := s.sceneRuns[host]; m != nil {
		if run, ok := m[scene]; ok && !run.At.IsZero() {
			return run, true
		}
	}
	return opsSceneRun{}, false
}

// scriptConclusion is what the pane's banner and one-line conclusion read: the
// current run when there is one, else the persisted conclusion of the host.
func (a *App) scriptConclusion(st *scriptState) (checks.Counts, time.Time, bool) {
	if st.counts != nil {
		return *st.counts, st.findingsAt, true
	}
	if s, ok := a.opsStore().status(st.host); ok && !s.At.IsZero() {
		return s.Counts, s.At, true
	}
	return checks.Counts{}, time.Time{}, false
}

// scriptFindings is the findings the report and the suggestion links read: the
// current run, or the persisted worst findings after a restart.
func (a *App) scriptFindings(st *scriptState) []checks.Finding {
	if len(st.findings) > 0 {
		return st.findings
	}
	if s, ok := a.opsStore().status(st.host); ok {
		return s.Worst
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
func (a *App) opsRemedyAvailable(cat *opsCatalogue, r opsRemedyRule) bool {
	switch r.kind {
	case "safe":
		return safeops.Known(r.target)
	case "runbook":
		cat.loadRunbookInfo()
		_, ok := cat.rbInfo[r.target]
		return ok
	}
	return false
}

// remedyTitle is the Chinese name of the suggested target.
func (a *App) opsRemedyTitle(cat *opsCatalogue, r opsRemedyRule) string {
	if r.kind == "runbook" {
		// A runbook is recommended by the title of its own file: the script
		// list names every item by that title too, so the suggestion and the
		// list read the same.
		cat.loadRunbookInfo()
		if info, ok := cat.rbInfo[r.target]; ok && info.Title != "" {
			return tr(info.Title)
		}
		return r.target
	}
	return opsSafeDisplayName(r.target)
}

// opsSuggestionFor is the suggestion for one finding, if it has one.
func (a *App) opsSuggestionFor(cat *opsCatalogue, f checks.Finding) (opsSuggestion, bool) {
	r, ok := opsRuleFor(f)
	if !ok || !a.opsRemedyAvailable(cat, r) {
		return opsSuggestion{}, false
	}
	return opsSuggestion{
		FindingID:    f.ID,
		FindingTitle: opsFindingTitle(f),
		Kind:         r.kind,
		Target:       r.target,
		Title:        a.opsRemedyTitle(cat, r),
		What:         tr(r.what),
		Rollback:     tr(r.rollback),
	}, true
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

// loadRunbookInfo loads the runbook metadata once, after load filled the
// entry list.
func (c *opsCatalogue) loadRunbookInfo() {
	if c.rbInfo != nil {
		return
	}
	c.rbInfo = map[string]opsRunbookInfo{}
	for _, e := range c.runbooks {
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
		c.rbInfo[e.ID] = info
	}
}

// runbookInfo returns one runbook's metadata.
func (c *opsCatalogue) runbookInfo(id string) opsRunbookInfo {
	c.loadRunbookInfo()
	if info, ok := c.rbInfo[id]; ok {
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

// scriptReportMarkdown is the exported report: host, time, counts, every
// failed/warned finding with its evidence, and the actions the pane ran.
func (a *App) scriptReportMarkdown(st *scriptState) string {
	var b strings.Builder
	host := st.host
	b.WriteString(fmt.Sprintf(tr("# 主机体检报告 — %s"), host) + "\n\n")
	if addr := a.opsHostAddr(host); addr != "" {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s（%s）"), host, addr) + "\n")
	} else {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s"), host) + "\n")
	}
	counts, at, ok := a.scriptConclusion(st)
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
	if st.findingsFor != "" {
		b.WriteString(fmt.Sprintf(tr("- 策略：%s"), st.findingsFor) + "\n")
	} else if s, ok := a.opsStore().status(host); ok && s.Target != "" {
		b.WriteString(fmt.Sprintf(tr("- 策略：%s"), s.Target) + "\n")
	}
	b.WriteString("\n" + tr("## 失败与警告") + "\n\n")
	n := 0
	for _, f := range opsSortedFindings(a.scriptFindings(st)) {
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
	if acts := a.opsStore().recentActions(host, 3); len(acts) > 0 {
		for _, act := range acts {
			b.WriteString(fmt.Sprintf("- %s %s\n", act.At.Format("2006-01-02 15:04"), act.Text))
		}
	} else {
		b.WriteString(tr("（还没有做过改动主机的动作）") + "\n")
	}
	return b.String()
}

// ── evaluating a pack or profile ───────────────────────────────────────────

// opsEvaluate runs the selected pack or profile against one snapshot. It is
// purely local, which is what makes the offline rerun (cached facts) work.
func opsEvaluate(target string, isProfile bool, snap facts.Facts) ([]checks.Finding, *checks.Counts, error) {
	var (
		findings []checks.Finding
		err      error
	)
	if isProfile {
		p, e := checks.LoadProfile(target)
		if e != nil {
			return nil, nil, e
		}
		findings, err = checks.RunProfile(p, snap)
	} else {
		p, e := checks.LoadPack(target)
		if e != nil {
			return nil, nil, e
		}
		findings = checks.RunPack(p, snap)
	}
	if err != nil {
		return nil, nil, err
	}
	counts := checks.Count(findings)
	return findings, &counts, nil
}

// firstLine is the shortest useful text of a failed command: stderr when it has
// anything, stdout otherwise.
func firstLine(stderr, stdout string) string {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
	}
	if i := strings.IndexByte(msg, '\n'); i > 0 {
		msg = msg[:i]
	}
	return msg
}

// opsResultColor is the verdict colour of one finding: green pass, red fail,
// amber warn, muted skip.
func opsResultColor(res checks.Result, t *ui.Theme) ui.Color {
	switch res {
	case checks.Pass:
		return t.Success
	case checks.Fail:
		return t.Danger
	case checks.Warn:
		return t.Warning
	}
	return t.TextMuted
}

// opsCountsText is the one-line summary of a pack run.
func opsCountsText(c checks.Counts) string {
	return fmt.Sprintf(tr("通过 %d / 失败 %d / 警告 %d / 跳过 %d"), c.Pass, c.Fail, c.Warn, c.Skip)
}

// opsConfigTestText is the sshd -t verdict. -1 means the host did not report
// one, which is not the same as a passing config.
func opsConfigTestText(rc int) string {
	switch {
	case rc < 0:
		return "—"
	case rc == 0:
		return tr("通过")
	}
	return fmt.Sprintf(tr("失败（rc=%d）"), rc)
}

func opsYesNo(b bool) string {
	if b {
		return tr("需要")
	}
	return tr("不需要")
}

// opsNamesText lists the accounts a users fact found. A nil slice is "could not
// read" (that is a SKIP for the pack, #17 D-7) and must not read as "none".
func opsNamesText(names []string) string {
	if names == nil {
		return "—"
	}
	if len(names) == 0 {
		return tr("没有")
	}
	shown := names
	if len(shown) > 5 {
		shown = shown[:5]
	}
	out := fmt.Sprintf(tr("%d 个：%s"), len(names), strings.Join(shown, ", "))
	if len(names) > len(shown) {
		out += " …"
	}
	return out
}

// opsListText joins a list fact and caps what it shows, so a host with fifty
// listening sockets does not push the rest of the table off the window.
func opsListText(items []string, max int) string {
	if len(items) == 0 {
		return "—"
	}
	shown := items
	if max > 0 && len(shown) > max {
		shown = shown[:max]
	}
	out := strings.Join(shown, " · ")
	if len(items) > len(shown) {
		out += fmt.Sprintf(tr(" … 共 %d 条"), len(items))
	}
	return out
}

// opsAuditText is the audit/NTP row: which audit services answered and whether
// NTP says it is synchronised.
func opsAuditText(a facts.AuditFact) string {
	var parts []string
	if len(a.Services) > 0 {
		names := make([]string, 0, len(a.Services))
		for n := range a.Services {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			parts = append(parts, n+"="+a.Services[n])
		}
	}
	if a.NTPSynchronized != nil {
		if *a.NTPSynchronized {
			parts = append(parts, tr("NTP 已同步"))
		} else {
			parts = append(parts, tr("NTP 未同步"))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

// ── safe actions: the form fields and the plan arguments ───────────────────

// opsFieldRank pins the three arguments the pane owns first, then names the
// rest alphabetically, so the form never reorders between opens.
func opsFieldRank(name string) int {
	switch name {
	case "host":
		return 0
	case "confirm":
		return 1
	case "dry_run":
		return 2
	}
	return 3
}

// opsFields lists the properties of one safe tool's JSON schema in a stable
// order, with the type, the description and whether the tool requires it.
func opsFields(schema map[string]any) []opsField {
	props, _ := schema["properties"].(map[string]any)
	required := map[string]bool{}
	switch r := schema["required"].(type) {
	case []string:
		for _, n := range r {
			required[n] = true
		}
	case []any:
		for _, v := range r {
			if s, ok := v.(string); ok {
				required[s] = true
			}
		}
	}
	out := make([]opsField, 0, len(props))
	for name, raw := range props {
		f := opsField{name: name, kind: "string", required: required[name]}
		if m, ok := raw.(map[string]any); ok {
			if t, ok := m["type"].(string); ok && t != "" {
				f.kind = t
			}
			if d, ok := m["description"].(string); ok {
				f.desc = d
			}
			if items, ok := m["items"].(map[string]any); ok {
				if t, ok := items["type"].(string); ok {
					f.itemKind = t
				}
			}
			switch e := m["enum"].(type) {
			case []any:
				for _, v := range e {
					if s, ok := v.(string); ok {
						f.enum = append(f.enum, s)
					}
				}
			case []string:
				f.enum = append(f.enum, e...)
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := opsFieldRank(out[i].name), opsFieldRank(out[j].name)
		if ri != rj {
			return ri < rj
		}
		return out[i].name < out[j].name
	})
	return out
}

// opsEditableFields drops the three arguments the pane owns: the host is the
// tab's, and confirm/dry_run are the plan-first switches the buttons drive. A
// form that let a human type confirm=true by hand would defeat the point.
func opsEditableFields(schema map[string]any) []opsField {
	all := opsFields(schema)
	out := make([]opsField, 0, len(all))
	for _, f := range all {
		if opsFieldRank(f.name) < 3 {
			continue
		}
		out = append(out, f)
	}
	return out
}

// opsFieldValue converts one text field to the JSON type its schema names, so
// the pane sends the same shape an AI or MCP caller sends. A bad value is
// refused in Chinese: what is wrong and what to type instead.
func opsFieldValue(f opsField, raw string) (any, error) {
	switch f.kind {
	case "boolean":
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		}
		return nil, errors.New(tr("要填 true 或 false"))
	case "integer":
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New(tr("要填整数"))
		}
		return n, nil
	case "number":
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, errors.New(tr("要填数字"))
		}
		return n, nil
	case "array":
		out, err := opsArrayValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		return out, nil
	}
	return raw, nil
}

// opsArrayValue reads an array argument two ways: as JSON when the field starts
// with a bracket (an operator pasting a real array), otherwise as a list
// separated by commas, semicolons or newlines.
func opsArrayValue(raw string) ([]string, error) {
	if strings.HasPrefix(raw, "[") {
		var out []string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, errors.New(tr("JSON 数组格式不对，例如 [\"/etc/a\",\"/etc/b\"]"))
		}
		return out, nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// opsPlanArgs builds the JSON arguments safeops.Plan reads: the pane's field
// values plus the host and the intent (a plan is always confirm=false,
// dry_run=true, a real run the opposite). An empty field is left out so the
// tool's own default applies.
func opsPlanArgs(fields []opsField, host string, confirm, dryRun bool) (json.RawMessage, error) {
	m := map[string]any{"host": host, "confirm": confirm, "dry_run": dryRun}
	for _, f := range fields {
		raw := strings.TrimSpace(f.value)
		if raw == "" {
			continue
		}
		v, err := opsFieldValue(f, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", opsFieldLabel(f), err)
		}
		m[f.name] = v
	}
	return json.Marshal(m)
}
