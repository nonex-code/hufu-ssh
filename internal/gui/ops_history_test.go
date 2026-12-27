package gui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// opsWriteStatusFile puts a raw ops-status.json under the test home, the way an
// older build left it on disk.
func opsWriteStatusFile(t *testing.T, home, body string) string {
	t.Helper()
	dir := filepath.Join(home, ".hufu-ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "ops-status.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// opsFindID is one finding of a run: opsFindID("a", checks.Fail).
func opsFindID(id string, r checks.Result) checks.Finding {
	return checks.Finding{ID: id, Title: "Title " + id, Result: r}
}

// ── storage: v3 shape, v1/v2 migration ─────────────────────────────────────

// A v2 file (top-level conclusion fields, no history array) loads as a history
// of length one: the old fields are the single history entry, and the last-run
// records still load. A host without counts keeps an entry with no verdict, so
// nothing later invents differences from it.
func TestOpsStatusV2LoadsAsHistoryOfOne(t *testing.T) {
	home := opsHome(t)
	opsWriteStatusFile(t, home, `{
  "version": 2,
  "hosts": {
    "prod": {
      "at": "2026-01-02T03:04:05Z",
      "target": "ssh-baseline",
      "counts": {"pass": 9, "fail": 2, "warn": 1, "skip": 0},
      "worst": [
        {"id": "ssh.no-root-login", "result": "FAIL"},
        {"id": "ssh.config-perms", "result": "WARN"},
        {"id": "ssh.max-auth-tries", "result": "FAIL"}
      ]
    },
    "legacy": {"at": "2026-01-02T03:04:05Z"}
  },
  "scenes": {"prod": {"ssh-baseline": {"at": "2026-01-02T03:04:05Z", "verdict": "fail"}}}
}`)
	f := loadOpsStatusFile()
	if f.Version != opsStatusVersion {
		t.Fatalf("version = %d, want %d after migration", f.Version, opsStatusVersion)
	}
	st := f.Hosts["prod"]
	if len(st.History) != 1 {
		t.Fatalf("v2 host has %d history entries, want 1: %+v", len(st.History), st.History)
	}
	e := st.History[0]
	if e.Verdict != opsSceneVerdictFail || e.Pass != 9 || e.Fail != 2 || e.Warn != 1 || e.Skip != 0 {
		t.Fatalf("migrated entry = %+v", e)
	}
	if e.Target != "ssh-baseline" || e.Profile {
		t.Fatalf("migrated target = %q profile=%v", e.Target, e.Profile)
	}
	if !e.At.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("migrated time = %v", e.At)
	}
	if got := strings.Join(e.Fails, ","); got != "ssh.max-auth-tries,ssh.no-root-login" {
		t.Fatalf("migrated failed ids = %q, want the failed findings sorted", got)
	}
	// The v2 conclusion fields the pane reads are untouched.
	if st.Counts.Fail != 2 || st.Target != "ssh-baseline" || st.At.IsZero() {
		t.Fatalf("the v2 conclusion fields were changed: %+v", st)
	}
	// A host that recorded no counts: one entry, no verdict, not comparable.
	le := f.Hosts["legacy"].History
	if len(le) != 1 || le[0].Verdict != "" || le[0].hasCounts() {
		t.Fatalf("legacy host history = %+v, want one entry without counts", le)
	}
	if d := opsCompareRuns(le, time.Time{}, "ssh-baseline", false, nil); !d.Unknown || d.comparable() {
		t.Fatalf("a snapshot without counts compared: %+v", d)
	}
	// The v2 last-run records still load.
	s := &opsStore{loaded: true, statuses: f.Hosts, sceneRuns: f.Scenes}
	if run, ok := s.sceneRun("prod", "ssh-baseline"); !ok || run.Verdict != opsSceneVerdictFail {
		t.Fatalf("v2 scene run = %+v ok=%v", run, ok)
	}
}

// A v1 file (scenes as bare timestamps, no hosts at all) still loads, and its
// last-run times survive; there is simply no history to show.
func TestOpsStatusV1StillLoads(t *testing.T) {
	home := opsHome(t)
	opsWriteStatusFile(t, home, `{
  "version": 1,
  "scenes": {"prod": {"ssh-baseline": "2026-01-02T03:04:05Z"}}
}`)
	f := loadOpsStatusFile()
	if len(f.Hosts) != 0 {
		t.Fatalf("v1 hosts = %+v, want none", f.Hosts)
	}
	run := f.Scenes["prod"]["ssh-baseline"]
	if run.At.IsZero() || run.Verdict != "" {
		t.Fatalf("v1 scene run = %+v", run)
	}
	s := &opsStore{loaded: true, statuses: f.Hosts, sceneRuns: f.Scenes}
	if got, ok := s.sceneRun("prod", "ssh-baseline"); !ok || !got.At.Equal(run.At) {
		t.Fatalf("v1 scene run read back = %+v ok=%v", got, ok)
	}
	if h := s.history("prod"); len(h) != 0 {
		t.Fatalf("v1 host has history %+v, want none", h)
	}
}

// The history keeps the last 20 runs per host, oldest first, with the verdict,
// the counts, the target and the failed check ids, and it is written to
// ops-status.json as version 3 — a fresh load reads the same entries back.
func TestOpsHistoryAppendsTrimsAndPersists(t *testing.T) {
	home := opsHome(t)
	a := opsApp(opsTab())
	stubScript(opsTab(), nil)
	a.openOps()
	store := a.opsStore()
	now := time.Now()

	for i := 0; i < 25; i++ {
		counts := checks.Counts{Pass: i, Fail: 1, Warn: 2, Skip: 3}
		findings := []checks.Finding{
			opsFindID(fmt.Sprintf("check-%02d", i), checks.Fail),
			opsFindID("ok-one", checks.Pass),
		}
		store.recordConclusion("prod", "ssh-baseline", false, counts, findings, now.Add(time.Duration(i)*time.Minute), true)
	}
	h := store.history("prod")
	if len(h) != opsHistoryMax {
		t.Fatalf("history has %d entries, want %d", len(h), opsHistoryMax)
	}
	if !h[0].At.Equal(now.Add(5*time.Minute)) || !h[len(h)-1].At.Equal(now.Add(24*time.Minute)) {
		t.Fatalf("the oldest entries were not the ones trimmed: first=%v last=%v", h[0].At, h[len(h)-1].At)
	}
	last := h[len(h)-1]
	if last.Verdict != opsSceneVerdictFail || last.Pass != 24 || last.Fail != 1 || last.Warn != 2 || last.Skip != 3 {
		t.Fatalf("last entry = %+v", last)
	}
	if last.Target != "ssh-baseline" || len(last.Fails) != 1 || last.Fails[0] != "check-24" {
		t.Fatalf("last entry target/fails = %+v", last)
	}
	// Two hosts keep separate histories.
	if got := store.history("staging"); len(got) != 0 {
		t.Fatalf("staging history = %+v, want empty", got)
	}

	// On disk: version 3 with the same 20 entries.
	raw, err := os.ReadFile(filepath.Join(home, ".hufu-ssh", "ops-status.json"))
	if err != nil {
		t.Fatalf("status file: %v", err)
	}
	var doc struct {
		Version int `json:"version"`
		Hosts   map[string]struct {
			History []opsHistoryEntry `json:"history"`
			At      time.Time         `json:"at"`
			Counts  checks.Counts     `json:"counts"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("status file: %v\n%s", err, raw)
	}
	if doc.Version != opsStatusVersion {
		t.Errorf("version = %d, want %d", doc.Version, opsStatusVersion)
	}
	got := doc.Hosts["prod"].History
	if len(got) != opsHistoryMax {
		t.Fatalf("persisted history has %d entries, want %d", len(got), opsHistoryMax)
	}
	if !got[len(got)-1].At.Equal(last.At) || got[len(got)-1].Fail != 1 || got[len(got)-1].Fails[0] != "check-24" {
		t.Fatalf("persisted last entry = %+v, want %+v", got[len(got)-1], last)
	}
	// The v2 conclusion fields are still written beside it.
	if doc.Hosts["prod"].Counts.Fail != 1 || doc.Hosts["prod"].At.IsZero() {
		t.Fatalf("the conclusion fields were lost: %+v", doc.Hosts["prod"])
	}

	// A fresh App on the same home reads the history back.
	b := opsApp(opsTab())
	if hb := b.opsStore().history("prod"); len(hb) != len(h) || !hb[len(hb)-1].At.Equal(last.At) {
		t.Fatalf("a fresh window read %d entries (%v), want %d", len(hb), hb[len(hb)-1], len(h))
	}
}

// ── only a real checkup is appended ────────────────────────────────────────

// A real 体检 (which collects the facts) appends one history entry; an offline
// rerun against the cached snapshot does not, though it still updates the last
// conclusion.
func TestOpsHistoryRecordsOnlyRealCheckups(t *testing.T) {
	a, tb, st, seen := scriptTestApp(t, opsAnswerFacts)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptRunChecks(tb, true)
	_ = seen
	store := a.opsStore()
	h := store.history("prod")
	if len(h) != 1 {
		t.Fatalf("after one 体检 the history has %d entries, want 1", len(h))
	}
	if h[0].Target != "ssh-baseline" || h[0].Verdict != opsCheckVerdict(*st.counts) || len(h[0].Fails) == 0 {
		t.Fatalf("history entry = %+v, counts = %+v", h[0], *st.counts)
	}

	// The offline rerun: the pane forgets its snapshot first, so the run reads
	// the cached file and evaluates it without touching the host.
	st.facts = nil
	st.factsAt = time.Time{}
	a.scriptRunChecks(tb, false)
	if len(store.history("prod")) != 1 {
		t.Fatalf("an offline rerun was appended to the history: %+v", store.history("prod"))
	}
	// The last conclusion still follows the rerun.
	if s, ok := store.status("prod"); !ok || s.At.IsZero() {
		t.Fatalf("the rerun did not update the conclusion: %+v", s)
	}
}

// ── the comparison rule ────────────────────────────────────────────────────

func TestOpsCompareRunsNewFailsAndFixed(t *testing.T) {
	now := time.Now()
	pack := func(id string, r checks.Result) checks.Finding {
		return checks.Finding{ID: id, Title: "T " + id, Result: r}
	}
	entry := func(at time.Time, target string, fails ...string) opsHistoryEntry {
		return opsHistoryEntry{At: at, Target: target, Verdict: opsSceneVerdictFail, Fail: 1, Pass: 3, Fails: fails}
	}

	// No history: the first checkup.
	if d := opsCompareRuns(nil, now, "ssh-baseline", false, []checks.Finding{pack("a", checks.Fail)}); !d.First {
		t.Fatalf("empty history = %+v, want First", d)
	}
	// The last entry is the current run itself: the one before it is 上次.
	prev := now.Add(-time.Hour)
	cur := []checks.Finding{pack("a", checks.Fail), pack("b", checks.Pass), pack("c", checks.Pass)}
	entries := []opsHistoryEntry{entry(prev, "ssh-baseline", "a", "b"), entry(now, "ssh-baseline", "a")}
	d := opsCompareRuns(entries, now, "ssh-baseline", false, cur)
	if len(d.NewFails) != 0 || len(d.Fixed) != 1 || d.Fixed[0] != "b" {
		t.Fatalf("compare = %+v, want b fixed", d)
	}
	// A new failure: c fails now, it did not before.
	cur2 := []checks.Finding{pack("a", checks.Pass), pack("c", checks.Fail)}
	d = opsCompareRuns(entries[:1], time.Time{}, "ssh-baseline", false, cur2)
	if len(d.NewFails) != 1 || d.NewFails[0] != "c" || len(d.Fixed) != 1 || d.Fixed[0] != "a" {
		t.Fatalf("compare = %+v, want a fixed and c new", d)
	}
	// A failure that turned into SKIP is not 已修复; one that turned into WARN
	// is not either; a check the pack no longer has is neither.
	cur3 := []checks.Finding{pack("a", checks.Skip), pack("b", checks.Warn)}
	d = opsCompareRuns(entries[:1], time.Time{}, "ssh-baseline", false, cur3)
	if len(d.Fixed) != 0 || len(d.NewFails) != 0 {
		t.Fatalf("skip/warn counted as fixed/new: %+v", d)
	}
	// An earlier run of another pack is not compared.
	other := []opsHistoryEntry{entry(prev, "dengbao-l3", "a")}
	d = opsCompareRuns(other, time.Time{}, "ssh-baseline", false, cur)
	if !d.Different || d.Other != "dengbao-l3" || d.comparable() {
		t.Fatalf("another pack = %+v, want Different", d)
	}
	// An entry without counts or without a target is not compared.
	d = opsCompareRuns([]opsHistoryEntry{{At: prev, Target: "ssh-baseline"}}, time.Time{}, "ssh-baseline", false, cur)
	if !d.Unknown || d.comparable() {
		t.Fatalf("entry without counts = %+v, want Unknown", d)
	}
	// Identical runs: nothing changed.
	d = opsCompareRuns([]opsHistoryEntry{entry(prev, "ssh-baseline", "a")}, time.Time{}, "ssh-baseline", false, cur)
	if len(d.NewFails) != 0 || len(d.Fixed) != 0 {
		t.Fatalf("identical runs differ: %+v", d)
	}
}

// ── the comparison card on the 脚本 pane ───────────────────────────────────

// The 上次 vs 本次 card: 第一次体检 on the first run, then 新失败 and 已修复 as
// the host changes between checkups.
func TestOpsCheckCompareView(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1400)

	// Run 1: the first checkup of this host.
	a.scriptCheckup(tb)
	tt.Frame()
	if !tt.HasText("上次 vs 本次") || !tt.HasText("第一次体检") {
		t.Fatalf("the first run has no 第一次体检 card: %v", tt.Texts())
	}

	// Run 2: root login is closed, so ssh.no-root-login is fixed and nothing new fails.
	stubScript(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsGoldenPassing()}
		}
		return opsResult{stdout: "ok\n"}
	})
	a.scriptCheckup(tb)
	tt.Frame()
	if !tt.HasText("已修复 1") || !tt.HasText("新失败 0") {
		t.Fatalf("run 2 does not report 已修复 1 / 新失败 0: %v", tt.Texts())
	}
	if !tt.HasText("禁止 root 直接登录") || !tt.HasText("ssh.no-root-login") {
		t.Fatalf("the fixed check is not named: %v", tt.Texts())
	}

	// Run 3: auditd went down, a check that passed before now fails.
	stubScript(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: strings.Replace(opsGoldenPassing(), "auditd=active", "auditd=inactive", 1)}
		}
		return opsResult{stdout: "ok\n"}
	})
	a.scriptCheckup(tb)
	tt.Frame()
	if !tt.HasText("新失败 1") || !tt.HasText("已修复 0") {
		t.Fatalf("run 3 does not report 新失败 1 / 已修复 0: %v", tt.Texts())
	}
	if !tt.HasText("auditd 正在运行") || !tt.HasText("audit.auditd-active") {
		t.Fatalf("the new failure is not named: %v", tt.Texts())
	}

	// Run 4: the same host again — nothing changed.
	a.scriptCheckup(tb)
	tt.Frame()
	if !tt.HasText("和上次一致：没有新失败，也没有已修复。") {
		t.Fatalf("an unchanged host does not say 和上次一致: %v", tt.Texts())
	}
	if st.counts == nil {
		t.Fatal("counts missing")
	}
}

// Switching the pack between checkups: the previous run evaluated another pack,
// whose check ids are not this pack's checks, so the card says so and draws no
// 新失败 / 已修复 at all.
func TestOpsCheckCompareDifferentTargetNotCompared(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	// An earlier dengbao-l3 checkup with two failures of that pack.
	a.opsStore().recordConclusion("prod", "dengbao-l3", false, checks.Counts{Pass: 10, Fail: 2},
		[]checks.Finding{
			opsFindID("db.sshd.no-root-login", checks.Fail),
			opsFindID("db.sshd.config-perms", checks.Fail),
		},
		time.Now().Add(-time.Hour), true)
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	a.scriptCheckup(tb)
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1400)
	tt.Frame()
	if !tt.HasText("上次体检用的是另一个目标（dengbao-l3），不对比。") {
		t.Fatalf("a run of another pack is compared anyway: %v", tt.Texts())
	}
	if tt.HasText("新失败 1") || tt.HasText("已修复 1") {
		t.Fatalf("the card drew a diff across two packs: %v", tt.Texts())
	}
}

// ── the trend card: bar, history list, export ──────────────────────────────

// opsTrendApp records three checkups for prod — red, amber and green — so the
// trend bar has one square of each colour, and opens the 脚本 pane on prod.
func opsTrendApp(t *testing.T) (*App, *terminalTab, *scriptState) {
	t.Helper()
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	store := a.opsStore()
	now := time.Now()
	store.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 6, Fail: 3, Warn: 1},
		[]checks.Finding{opsFindID("ssh.no-root-login", checks.Fail), opsFindID("ssh.config-perms", checks.Warn)},
		now.Add(-30*time.Minute), true)
	store.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 8, Fail: 0, Warn: 2}, nil, now.Add(-20*time.Minute), true)
	store.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 10}, nil, now.Add(-10*time.Minute), true)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
	return a, tb, st
}

func TestOpsTrendCardBarHistoryAndExport(t *testing.T) {
	home := opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubScript(tb, opsAnswerFacts)
	a.showScript(tb)
	store := a.opsStore()
	now := time.Now()
	store.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 6, Fail: 3, Warn: 1},
		[]checks.Finding{opsFindID("ssh.no-root-login", checks.Fail)}, now.Add(-30*time.Minute), true)
	store.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 8, Warn: 2}, nil, now.Add(-20*time.Minute), true)
	store.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 10}, nil, now.Add(-10*time.Minute), true)
	st := tb.scriptPane.state()
	a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")

	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	// The three squares: red (fail), amber (warn only), green (clean).
	if c := opsPixel(t, tt, "趋势点:1"); !opsIsRed(c) {
		t.Fatalf("the failing run's square is %v, want red", c)
	}
	if c := opsPixel(t, tt, "趋势点:2"); !opsIsAmber(c) {
		t.Fatalf("the warning run's square is %v, want amber", c)
	}
	if c := opsPixel(t, tt, "趋势点:3"); opsIsRed(c) || opsIsAmber(c) {
		t.Fatalf("the clean run's square is %v, want green", c)
	}
	if !tt.HasText("上次体检：失败 0 · 警告 0 · 10 分钟前") {
		t.Fatalf("the 上次体检 line is missing: %v", tt.Texts())
	}
	if tt.HasText("通过 6 / 失败 3 / 警告 1 / 跳过 0") {
		t.Fatalf("the history list is open before the bar was clicked: %v", tt.Texts())
	}

	// A click on the bar opens the history list: every run with its counts and target.
	if err := tt.Click("体检趋势：点开历史列表"); err != nil {
		t.Fatalf("click the trend bar: %v", err)
	}
	tt.Frame()
	if !a.opsStore().trendOpen("prod") {
		t.Fatalf("the trend bar click did not open the history list")
	}
	for _, want := range []string{
		"通过 6 / 失败 3 / 警告 1 / 跳过 0", "通过 8 / 失败 0 / 警告 2 / 跳过 0", "通过 10 / 失败 0 / 警告 0 / 跳过 0",
		"有风险", "需注意", "正常", "ssh-baseline",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the history list is missing %q: %v", want, tt.Texts())
		}
	}

	// Another host's tab has no history; prod keeps its list open.
	tb2 := &terminalTab{id: 2, host: "staging", forwardPane: newForwardPane()}
	a.tabs = append(a.tabs, tb2)
	stubScript(tb2, nil)
	a.showScript(tb2)
	a.scriptChoose(tb2, opsSceneKindPack, "ssh-baseline")
	tt2 := ui.NewTester(scriptViewer(a, tb2), 1200, 1200)
	tt2.Frame()
	if !tt2.HasText("还没有体检历史：体检一次后这里会出现趋势。") {
		t.Fatalf("staging has no empty-history text: %v", tt2.Texts())
	}
	a.showScript(tb)
	tt.Frame()
	if !tt.HasText("通过 6 / 失败 3 / 警告 1 / 跳过 0") {
		t.Fatalf("prod lost its open history list after switching tabs: %v", tt.Texts())
	}

	// 导出历史报告… writes a Markdown report under ~/.hufu-ssh/exports and
	// says where it went.
	if err := tt.Click("导出历史报告…"); err != nil {
		t.Fatalf("click 导出历史报告…: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已导出历史报告：") {
		t.Fatalf("the export path is not shown on the page: %v", tt.Texts())
	}
	path := strings.TrimPrefix(st.exportMsg, "已导出历史报告：")
	if want := filepath.Join(home, ".hufu-ssh", "exports"); !strings.HasPrefix(path, want) {
		t.Fatalf("export path = %q, want under %q", path, want)
	}
	if !strings.Contains(path, "ops-history-prod-") || !strings.HasSuffix(path, ".md") {
		t.Fatalf("export path = %q, want ops-history-prod-<time>.md", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the exported history: %v", err)
	}
	md := string(body)
	for _, want := range []string{
		"# 体检历史报告 — prod",
		"- 主机：prod",
		"- 保留条数：3 次（最多保留 20 次）",
		"## 历史记录",
		"· 有风险", "· 需注意", "· 正常",
		"- 计数：通过 6 / 失败 3 / 警告 1 / 跳过 0",
		"- 目标：ssh-baseline",
		"- 失败项：ssh.no-root-login",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("the exported history is missing %q:\n%s", want, md)
		}
	}
	// Newest first: the clean run is above the failing one.
	if strings.Index(md, "· 正常") > strings.Index(md, "· 有风险") {
		t.Fatalf("the exported history is not newest first:\n%s", md)
	}
	// The status file is v3 and never stores the view state.
	raw, err := os.ReadFile(filepath.Join(home, ".hufu-ssh", "ops-status.json"))
	if err != nil {
		t.Fatalf("status file: %v", err)
	}
	if !strings.Contains(string(raw), `"history"`) || strings.Contains(string(raw), "TrendOpen") {
		t.Fatalf("ops-status.json = %s", raw)
	}
}

// The trend bar and the history list hold both window sizes: no control is
// squeezed away, leaves the window or overlaps another.
func TestOpsTrendLayoutFitsBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, tb, _ := opsTrendApp(t)
		if !a.opsStore().trendOpen("prod") {
			a.opsStore().toggleTrend("prod")
		}
		// The pane's confirm strip is not armed, so the trend card sits inside
		// the scrolling page; measure the labels that are above the fold.
		tt := ui.NewTester(scriptViewer(a, tb), size.w, size.h)
		tt.Frame()
		tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, 1200)
		tt.Frame()
		opsCheckRects(t, tt, "trend", size.w, size.h, []string{
			"体检趋势", "体检趋势：收起历史列表", "导出历史报告…",
			"有风险", "通过 6 / 失败 3 / 警告 1 / 跳过 0", "ssh-baseline",
		})
		// The trend row stays on one line: the title, the bar and the export
		// button share a vertical centre.
		title, _ := tt.Find("体检趋势")
		bar, _ := tt.Find("体检趋势：收起历史列表")
		exp, _ := tt.Find("导出历史报告…")
		mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
		if d := mid(bar) - mid(title); d > 6 || d < -6 {
			t.Errorf("%dx%d: the trend bar wrapped off the title's line: %.0f vs %.0f", size.w, size.h, mid(bar), mid(title))
		}
		if d := mid(exp) - mid(title); d > 6 || d < -6 {
			t.Errorf("%dx%d: 导出历史报告… wrapped off the title's line: %.0f vs %.0f", size.w, size.h, mid(exp), mid(title))
		}
	}
}

// The 上次 vs 本次 card fits both sizes with a new failure and a fixed check
// listed.
func TestOpsCheckCompareLayoutFitsBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		opsHome(t)
		tb := opsTab()
		a := opsApp(tb)
		stubScript(tb, opsAnswerFacts)
		a.showScript(tb)
		a.opsStore().recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 9, Fail: 1, Warn: 0},
			[]checks.Finding{{ID: "audit.auditd-active", Title: "auditd 正在运行", Result: checks.Fail}},
			time.Now().Add(-time.Hour), true)
		a.scriptChoose(tb, opsSceneKindPack, "ssh-baseline")
		a.scriptCheckup(tb)
		tt := ui.NewTester(scriptViewer(a, tb), size.w, size.h)
		tt.Frame()
		// The compare card is below the verdict and counts; scroll it into view.
		tt.Scroll(float32(size.w)/2, float32(size.h)/2, 0, 300)
		tt.Frame()
		opsCheckRects(t, tt, "compare", size.w, size.h, []string{
			"上次 vs 本次", "新失败", "已修复",
		})
		// The two summary pills carry the counts of this comparison.
		var newPill, fixedPill bool
		for _, txt := range tt.Texts() {
			if strings.HasPrefix(txt, "新失败 ") && len(txt) > len("新失败 ") {
				newPill = true
			}
			if strings.HasPrefix(txt, "已修复 ") && len(txt) > len("已修复 ") {
				fixedPill = true
			}
		}
		if !newPill || !fixedPill {
			t.Errorf("%dx%d: the compare summary pills are missing: %v", size.w, size.h, tt.Texts())
		}
	}
}

// No Chinese leaks into the English interface: the trend card, the history
// list and the 上次 vs 本次 card render in English too.
func TestOpsTrendsHaveEnglishText(t *testing.T) {
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	a, tb, _ := opsTrendApp(t)
	a.opsStore().toggleTrend("prod")
	a.opsStore().recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 9, Warn: 1},
		[]checks.Finding{opsFindID("ssh.config-perms", checks.Warn)}, time.Now().Add(-time.Minute), true)
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	tt := ui.NewTester(scriptViewer(a, tb), 1200, 1200)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the trend/compare cards leaked Chinese into English: %q", text)
		}
	}
	// The exported history report is English too.
	st := tb.scriptPane.state()
	if md := a.scriptHistoryMarkdown(st); containsHan(md) {
		t.Fatalf("the English history report has Chinese:\n%s", md)
	}
}

var _ = fmt.Sprintf
var _ = proto.OpExec
