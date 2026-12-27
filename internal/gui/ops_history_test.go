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
// of length one: the old fields are the single history entry, they stay where
// they were for the header and the status dot, and the scene runs still load.
// A host without counts keeps an entry with no verdict, so nothing later
// invents differences from it.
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
	// The v2 fields the header and the status dot read are untouched.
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
	// The scene runs of v2 still load.
	p := &opsState{}
	p.statuses = f.Hosts
	p.sceneRuns = f.Scenes
	if run, ok := p.sceneRun("prod", "ssh-baseline"); !ok || run.Verdict != opsSceneVerdictFail {
		t.Fatalf("v2 scene run = %+v ok=%v", run, ok)
	}
}

// A v1 file (scenes as bare timestamps, no hosts at all) still loads, and its
// scene times survive; there is simply no history to show.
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
	p := &opsState{}
	p.statusLoaded = true
	p.statuses = f.Hosts
	p.sceneRuns = f.Scenes
	if got, ok := p.sceneRun("prod", "ssh-baseline"); !ok || !got.At.Equal(run.At) {
		t.Fatalf("v1 scene run read back = %+v ok=%v", got, ok)
	}
	if h := p.history("prod"); len(h) != 0 {
		t.Fatalf("v1 host has history %+v, want none", h)
	}
}

// The history keeps the last 20 runs per host, oldest first, with the verdict,
// the counts, the target and the failed check ids, and it is written to
// ops-status.json as version 3 — a fresh load reads the same entries back.
func TestOpsHistoryAppendsTrimsAndPersists(t *testing.T) {
	home := opsHome(t)
	a := opsApp(opsTab())
	stubOpsCall(a, nil)
	a.openOps()
	now := time.Now()

	for i := 0; i < 25; i++ {
		counts := checks.Counts{Pass: i, Fail: 1, Warn: 2, Skip: 3}
		findings := []checks.Finding{
			opsFindID(fmt.Sprintf("check-%02d", i), checks.Fail),
			opsFindID("ok-one", checks.Pass),
		}
		a.ops.recordConclusion("prod", "ssh-baseline", false, counts, findings, now.Add(time.Duration(i)*time.Minute))
	}
	h := a.ops.history("prod")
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
	if got := a.ops.history("staging"); len(got) != 0 {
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

	// A fresh window on the same home reads the history back.
	b := opsApp(opsTab())
	stubOpsCall(b, nil)
	b.openOps()
	if hb := b.ops.history("prod"); len(hb) != len(h) || !hb[len(hb)-1].At.Equal(last.At) {
		t.Fatalf("a fresh window read %d entries (%v), want %d", len(hb), hb[len(hb)-1], len(h))
	}
}

// ── only a real checkup is appended ────────────────────────────────────────

// A real 体检 (which collects the facts) appends one history entry; an offline
// rerun against the cached snapshot (「用上次采集离线复算」) does not, though it
// still updates the last conclusion. Each host keeps its own history, so
// switching hosts shows that host's runs.
func TestOpsHistoryRecordsOnlyRealCheckups(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.opsSelectTarget("ssh-baseline", false)
	a.runChecks(true)
	h := a.ops.history("prod")
	if len(h) != 1 {
		t.Fatalf("after one 体检 the history has %d entries, want 1", len(h))
	}
	if h[0].Target != "ssh-baseline" || h[0].Verdict != opsCheckVerdict(*a.ops.counts) || len(h[0].Fails) == 0 {
		t.Fatalf("history entry = %+v, counts = %+v", h[0], *a.ops.counts)
	}

	// Offline rerun against the cached facts: the window forgets its snapshot
	// first, so runChecks reads ~/.hufu-ssh/facts/<host>.json (what the 体检
	// just wrote) without touching the host.
	a.ops.facts = nil
	a.ops.factsFromCache = false
	a.runChecks(false)
	if !a.ops.findingsCache {
		t.Fatalf("the offline rerun did not read the cached facts: findingsCache=%v", a.ops.findingsCache)
	}
	if got := a.ops.history("prod"); len(got) != 1 {
		t.Fatalf("the offline rerun appended to the history: %d entries", len(got))
	}
	// The last conclusion did follow the rerun.
	if st, ok := a.ops.status("prod"); !ok || st.Counts != *a.ops.counts || st.At.IsZero() {
		t.Fatalf("status after the offline rerun = %+v ok=%v", st, ok)
	}

	// Another host has its own history, and switching hosts shows it.
	a.opsSetHost("staging")
	if got := a.ops.history("staging"); len(got) != 0 {
		t.Fatalf("staging history = %+v before any run", got)
	}
	a.opsSelectTarget("ssh-baseline", false)
	a.runChecks(true)
	if got := a.ops.history("staging"); len(got) != 1 {
		t.Fatalf("staging history has %d entries after its 体检, want 1", len(got))
	}
	a.opsSetHost("prod")
	if got := a.ops.history("prod"); len(got) != 1 {
		t.Fatalf("prod history = %d entries after switching back, want 1", len(got))
	}
}

// ── 上次 vs 本次 ────────────────────────────────────────────────────────────

func TestOpsCompareRunsNewFailsAndFixed(t *testing.T) {
	now := time.Now()
	entry := func(at time.Time, fails ...string) opsHistoryEntry {
		return opsHistoryEntry{
			At: at, Verdict: opsSceneVerdictFail,
			Pass: 5, Fail: len(fails), Target: "ssh-baseline", Fails: fails,
		}
	}
	const pack = "ssh-baseline"
	cur := []checks.Finding{
		opsFindID("a", checks.Fail),
		opsFindID("b", checks.Pass),
		opsFindID("c", checks.Fail),
		opsFindID("d", checks.Warn),
	}

	// No history at all: the first checkup.
	if d := opsCompareRuns(nil, now, pack, false, cur); !d.First || d.comparable() {
		t.Fatalf("no history: %+v, want First", d)
	}
	// One entry and it is this run: there is nothing before it.
	one := []opsHistoryEntry{entry(now, "a", "c")}
	if d := opsCompareRuns(one, now, pack, false, cur); !d.First {
		t.Fatalf("the first recorded run compared against itself: %+v", d)
	}
	// Last run failed a and b; this run fails a and c: c is a 新失败, b is 已修复.
	prev := entry(now.Add(-time.Hour), "a", "b")
	two := []opsHistoryEntry{prev, entry(now, "a", "c")}
	d := opsCompareRuns(two, now, pack, false, cur)
	if !d.comparable() {
		t.Fatalf("two runs did not compare: %+v", d)
	}
	if strings.Join(d.NewFails, ",") != "c" || strings.Join(d.Fixed, ",") != "b" {
		t.Fatalf("new fails = %v, fixed = %v; want [c] and [b]", d.NewFails, d.Fixed)
	}
	// Only a check that passes now counts as 已修复: a failure that turned into
	// SKIP (its facts could not be read this time), into WARN, or that the
	// current pack no longer contains is not a repair.
	skipped := []checks.Finding{
		opsFindID("a", checks.Fail),
		opsFindID("b", checks.Skip),
		opsFindID("c", checks.Fail),
		opsFindID("e", checks.Fail),
	}
	prevFail := entry(now.Add(-time.Hour), "a", "b", "c", "e", "gone")
	held := []checks.Finding{
		opsFindID("a", checks.Fail),
		opsFindID("b", checks.Warn),
		opsFindID("c", checks.Pass),
		opsFindID("e", checks.Fail),
		// "gone" is not in this pack at all any more.
	}
	d = opsCompareRuns([]opsHistoryEntry{prevFail}, now.Add(time.Minute), pack, false, skipped)
	if strings.Join(d.Fixed, ",") != "" {
		t.Fatalf("SKIP counted as 已修复: fixed = %v", d.Fixed)
	}
	d = opsCompareRuns([]opsHistoryEntry{prevFail}, now.Add(time.Minute), pack, false, held)
	if got := strings.Join(d.Fixed, ","); got != "c" {
		t.Fatalf("fixed = %q, want only [c] (WARN and a check gone from the pack are not repairs)", got)
	}
	// An offline rerun (not appended) compares with the last recorded run.
	d = opsCompareRuns([]opsHistoryEntry{prev}, now.Add(time.Minute), pack, false, cur)
	if got := strings.Join(d.Fixed, ","); !d.comparable() || got != "b" || strings.Join(d.NewFails, ",") != "c" {
		t.Fatalf("offline rerun compare = %+v", d)
	}
	// A previous run with no counts (an old snapshot) is not compared.
	old := opsHistoryEntry{At: now.Add(-time.Hour)}
	d = opsCompareRuns([]opsHistoryEntry{old}, now.Add(time.Minute), pack, false, cur)
	if !d.Unknown || d.comparable() {
		t.Fatalf("a previous snapshot without counts compared: %+v", d)
	}
	// A previous run of another pack is not compared: its check ids are a
	// different set of checks. Nor is a previous profile run, nor an old
	// snapshot that recorded no target at all.
	other := entry(now.Add(-time.Hour), "x", "y")
	other.Target = "dengbao-l3"
	d = opsCompareRuns([]opsHistoryEntry{other}, now.Add(time.Minute), pack, false, cur)
	if !d.Different || d.comparable() || d.Other != "dengbao-l3" || d.OtherProf {
		t.Fatalf("a run of another pack compared: %+v", d)
	}
	prof := entry(now.Add(-time.Hour), "a")
	prof.Target, prof.Profile = pack, true
	d = opsCompareRuns([]opsHistoryEntry{prof}, now.Add(time.Minute), pack, false, cur)
	if !d.Different || d.comparable() || !d.OtherProf {
		t.Fatalf("a run of another profile compared: %+v", d)
	}
	noTarget := entry(now.Add(-time.Hour), "a")
	noTarget.Target = ""
	d = opsCompareRuns([]opsHistoryEntry{noTarget}, now.Add(time.Minute), pack, false, cur)
	if !d.Unknown || d.comparable() {
		t.Fatalf("a previous snapshot without a target compared: %+v", d)
	}
	// A clean previous run (counts, no failed ids) makes every current failure new.
	clean := []opsHistoryEntry{{At: now.Add(-time.Hour), Verdict: opsSceneVerdictOK, Pass: 9, Target: pack}}
	d = opsCompareRuns(clean, now.Add(time.Minute), pack, false, cur)
	if strings.Join(d.NewFails, ",") != "a,c" || len(d.Fixed) != 0 {
		t.Fatalf("after a clean run: new = %v fixed = %v", d.NewFails, d.Fixed)
	}
	// Same failures twice: nothing new, nothing fixed.
	d = opsCompareRuns([]opsHistoryEntry{entry(now.Add(-time.Hour), "a", "c")}, now.Add(time.Minute), pack, false, cur)
	if len(d.NewFails) != 0 || len(d.Fixed) != 0 {
		t.Fatalf("identical runs differ: %+v", d)
	}
}

// The 巡检 page's 上次 vs 本次 card: 第一次体检 on the first run, then 新失败 and
// 已修复 as the host changes between checkups.
func TestOpsCheckCompareView(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.ops.tab = opsTabChecks
	a.opsSelectTarget("ssh-baseline", false)
	tt := ui.NewTester(a.opsWindowView, 1200, 900)

	// Run 1: the first checkup of this host.
	a.runChecks(true)
	tt.Frame()
	if !tt.HasText("上次 vs 本次") || !tt.HasText("第一次体检") {
		t.Fatalf("the first run has no 第一次体检 card: %v", tt.Texts())
	}

	// Run 2: root login is closed, so ssh.no-root-login is fixed and nothing new fails.
	stubOpsCall(a, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsGoldenPassing()}
		}
		return opsResult{stdout: "ok\n"}
	})
	a.runChecks(true)
	tt.Frame()
	if !tt.HasText("已修复 1") || !tt.HasText("新失败 0") {
		t.Fatalf("run 2 does not report 已修复 1 / 新失败 0: %v", tt.Texts())
	}
	if !tt.HasText("禁止 root 直接登录") || !tt.HasText("ssh.no-root-login") {
		t.Fatalf("the fixed check is not named: %v", tt.Texts())
	}

	// Run 3: auditd went down, a check that passed before now fails.
	stubOpsCall(a, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: strings.Replace(opsGoldenPassing(), "auditd=active", "auditd=inactive", 1)}
		}
		return opsResult{stdout: "ok\n"}
	})
	a.runChecks(true)
	tt.Frame()
	if !tt.HasText("新失败 1") || !tt.HasText("已修复 0") {
		t.Fatalf("run 3 does not report 新失败 1 / 已修复 0: %v", tt.Texts())
	}
	if !tt.HasText("auditd 正在运行") || !tt.HasText("audit.auditd-active") {
		t.Fatalf("the new failure is not named: %v", tt.Texts())
	}

	// Run 4: the same host again — nothing changed.
	a.runChecks(true)
	tt.Frame()
	if !tt.HasText("和上次一致：没有新失败，也没有已修复。") {
		t.Fatalf("an unchanged host does not say 和上次一致: %v", tt.Texts())
	}
}

// Switching the pack between checkups: the previous run evaluated another pack,
// whose check ids are not this pack's checks, so the card says so and draws no
// 新失败 / 已修复 at all.
func TestOpsCheckCompareDifferentTargetNotCompared(t *testing.T) {
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.ops.tab = opsTabChecks
	a.opsSelectTarget("ssh-baseline", false)
	// An earlier dengbao-l3 checkup with two failures of that pack.
	a.ops.recordConclusion("prod", "dengbao-l3", false, checks.Counts{Pass: 10, Fail: 2},
		[]checks.Finding{
			opsFindID("db.sshd.no-root-login", checks.Fail),
			opsFindID("db.sshd.config-perms", checks.Fail),
		},
		time.Now().Add(-time.Hour))
	a.runChecks(true) // ssh-baseline now
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("上次体检用的是另一个目标（dengbao-l3），不对比。") {
		t.Fatalf("a run of another pack is compared anyway: %v", tt.Texts())
	}
	if tt.HasText("新失败") || tt.HasText("已修复") {
		t.Fatalf("the card drew a diff across two packs: %v", tt.Texts())
	}
}

// ── 概览: 体检趋势, history list, export ───────────────────────────────────

// opsTrendApp records three checkups for prod — red, amber and green — so the
// trend bar has one square of each colour.
func opsTrendApp(t *testing.T) (*App, time.Time) {
	t.Helper()
	a, _ := opsBenchApp(t, opsAnswerFacts)
	a.ops.tab = opsTabOverview
	now := time.Now()
	a.ops.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 6, Fail: 3, Warn: 1},
		[]checks.Finding{opsFindID("ssh.no-root-login", checks.Fail), opsFindID("ssh.config-perms", checks.Warn)},
		now.Add(-30*time.Minute))
	a.ops.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 8, Fail: 0, Warn: 2}, nil, now.Add(-20*time.Minute))
	a.ops.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 10}, nil, now.Add(-10*time.Minute))
	return a, now
}

func TestOpsTrendCardBarHistoryAndExport(t *testing.T) {
	home := opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabOverview
	now := time.Now()
	a.ops.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 6, Fail: 3, Warn: 1},
		[]checks.Finding{opsFindID("ssh.no-root-login", checks.Fail)}, now.Add(-30*time.Minute))
	a.ops.recordConclusion("prod", "ssh-baseline", false,
		checks.Counts{Pass: 8, Warn: 2}, nil, now.Add(-20*time.Minute))
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 10}, nil, now.Add(-10*time.Minute))

	tt := ui.NewTester(a.opsWindowView, 1200, 900)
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
	if !a.ops.trendOpen("prod") {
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

	// Switching host and back: another host has no history, prod keeps its list open.
	a.opsSetHost("staging")
	tt.Frame()
	if !tt.HasText("还没有体检历史：体检一次后这里会出现趋势。") {
		t.Fatalf("staging has no empty-history text: %v", tt.Texts())
	}
	a.opsSetHost("prod")
	tt.Frame()
	if !tt.HasText("通过 6 / 失败 3 / 警告 1 / 跳过 0") {
		t.Fatalf("prod lost its open history list after switching back: %v", tt.Texts())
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
	path := strings.TrimPrefix(a.ops.exportMsg, "已导出历史报告：")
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
		a, _ := opsTrendApp(t)
		if !a.ops.trendOpen("prod") {
			a.ops.toggleTrend("prod")
		}
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		opsCheckRects(t, tt, "overview trend", size.w, size.h, []string{
			"体检趋势", "体检趋势：收起历史列表", "导出历史报告…",
			"有风险", "通过 6 / 失败 3 / 警告 1 / 跳过 0", "ssh-baseline",
		})
		// The trend row stays on one line: the title, the bar and the export
		// button share a vertical centre.
		tt.Frame()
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

// The 上次 vs 本次 card of the 巡检 page fits both sizes with a new failure and
// a fixed check listed.
func TestOpsCheckCompareLayoutFitsBothSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 600}} {
		a, _ := opsBenchApp(t, opsAnswerFacts)
		a.ops.tab = opsTabChecks
		a.opsSelectTarget("ssh-baseline", false)
		now := time.Now()
		a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 9, Fail: 1, Warn: 0},
			[]checks.Finding{{ID: "audit.auditd-active", Title: "auditd 正在运行", Result: checks.Fail}},
			now.Add(-time.Hour))
		a.runChecks(true)
		tt := ui.NewTester(a.opsWindowView, size.w, size.h)
		opsCheckRects(t, tt, "checks compare", size.w, size.h, []string{
			"上次 vs 本次", "新失败", "已修复",
		})
		// The two summary pills carry the counts of this comparison.
		tt.Frame()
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
	a, _ := opsTrendApp(t)
	a.ops.toggleTrend("prod")
	a.ops.recordConclusion("prod", "ssh-baseline", false, checks.Counts{Pass: 9, Warn: 1},
		[]checks.Finding{opsFindID("ssh.config-perms", checks.Warn)}, time.Now().Add(-time.Minute))
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	for _, page := range []string{opsTabOverview, opsTabChecks} {
		a.ops.tab = page
		tt := ui.NewTester(a.opsWindowView, 1200, 900)
		tt.Frame()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("page %s leaked Chinese into English: %q", page, text)
			}
		}
	}
	// The exported history report is English too.
	if md := a.opsHistoryMarkdown(a.ops); containsHan(md) {
		t.Fatalf("the English history report has Chinese:\n%s", md)
	}
}
