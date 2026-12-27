package gui

import (
	"sort"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
)

// 体检历史 (issue #41 phase 3): every finished checkup of a host keeps one
// entry, so the workbench can compare 本次 with 上次, draw the trend of the
// last runs and export the history.
//
// Where it lives: in ~/.hufu-ssh/ops-status.json (v3), inside the host's own
// status object (opsHostStatus.History), beside the 最近一次结论 fields that
// v2 already had. Those fields stay exactly as they were — the header, the
// status dot and 上次运行 of a scene card keep reading them — so a file
// written by v2 still loads and a v3 file is still readable by the parts that
// only want the last conclusion.
//
// Migration: v1 (scenes as bare timestamps) and v2 (verdict + top-level
// counts, no history) have no history array. On load, a host that has a
// conclusion but no history gets a single entry built from it (see
// opsHistoryFromStatus): the old fields are treated as "history of length
// one". A legacy snapshot whose counts are all zero (an older build that did
// not record counts, or a hand-written file) becomes an entry with no
// verdict and no counts; the comparison then reports that it cannot compare
// instead of inventing differences (opsCompareRuns).
//
// What counts as a checkup: only a finished run that collected the host's
// facts is appended (recordConclusion in ops_bench.go appends unless the run
// was evaluated from the on-disk facts cache, p.findingsCache — the
// 「用上次采集离线复算」 path when the window shows cached facts). An offline
// rerun is a re-evaluation of old facts, not a new checkup: it updates the
// 上次结论 the header shows but leaves the history, the trend and the
// 上次 vs 本次 comparison alone, so reopening a window and pressing 离线复算
// never invents a run. The one case this seam cannot tell apart is a rerun
// against facts a 体检 collected a moment earlier in the same session
// (findingsCache is false there, because the snapshot is this session's, not
// the cache's): such a rerun is recorded like the checkup it re-evaluates.

// opsHistoryMax is how many finished checkups one host keeps. Twenty runs is
// weeks of a daily checkup and keeps the file small; the oldest fall off.
const opsHistoryMax = 20

// opsHistoryEntry is one finished checkup in a host's history.
//
// At is when it finished. Verdict is the risk conclusion as a machine word
// (opsSceneVerdictOK / Warn / Fail — "ok" / "warn" / "fail") so the file
// stays language-neutral; the window turns it into words. The four counts are
// the summary of that run, Target the pack or profile id it evaluated, and
// Fails the ids of the checks that failed in it — the comparison needs the
// ids to tell 新失败 from 已修复, the counts alone cannot say which check it
// was.
//
// An entry whose counts were never recorded (migrated from an old snapshot
// that only had a timestamp) has an empty Verdict and zero counts; hasCounts
// reports that.
type opsHistoryEntry struct {
	At      time.Time `json:"at"`
	Verdict string    `json:"verdict,omitempty"`
	Pass    int       `json:"pass"`
	Fail    int       `json:"fail"`
	Warn    int       `json:"warn"`
	Skip    int       `json:"skip"`
	Target  string    `json:"target,omitempty"`
	Profile bool      `json:"profile,omitempty"`
	Fails   []string  `json:"fails,omitempty"`
}

// counts is the entry's summary as checks.Counts.
func (e opsHistoryEntry) counts() checks.Counts {
	return checks.Counts{Pass: e.Pass, Fail: e.Fail, Warn: e.Warn, Skip: e.Skip}
}

// hasCounts reports whether the entry recorded a count summary. A real run
// always has at least one check, so an all-zero total means the counts were
// never recorded (an old snapshot), not a run without checks.
func (e opsHistoryEntry) hasCounts() bool {
	return e.Pass+e.Fail+e.Warn+e.Skip > 0
}

// opsFailedIDs is the sorted ids of the failed findings of one run (the
// history entry's Fails).
func opsFailedIDs(findings []checks.Finding) []string {
	var out []string
	for _, f := range findings {
		if f.Result == checks.Fail && f.ID != "" {
			out = append(out, f.ID)
		}
	}
	sort.Strings(out)
	return out
}

// history is the host's recorded checkups, oldest first. The caller must not
// modify the returned slice.
func (p *opsState) history(host string) []opsHistoryEntry {
	if host == "" {
		return nil
	}
	p.ensureStatuses()
	return p.statuses[host].History
}

// recordHistory appends one finished checkup to the host's history and trims
// it to the last opsHistoryMax entries. It persists nothing by itself: the
// caller (recordConclusion) saves the status file once.
func (p *opsState) recordHistory(host, target string, profile bool, counts checks.Counts, findings []checks.Finding, at time.Time) {
	if host == "" || at.IsZero() {
		return
	}
	p.ensureStatuses()
	st := p.statuses[host]
	e := opsHistoryEntry{
		At:      at,
		Verdict: opsCheckVerdict(counts),
		Pass:    counts.Pass,
		Fail:    counts.Fail,
		Warn:    counts.Warn,
		Skip:    counts.Skip,
		Target:  target,
		Profile: profile,
		Fails:   opsFailedIDs(findings),
	}
	st.History = opsAppendHistory(st.History, e)
	p.statuses[host] = st
}

// opsAppendHistory appends one entry and keeps the newest opsHistoryMax.
func opsAppendHistory(entries []opsHistoryEntry, e opsHistoryEntry) []opsHistoryEntry {
	out := append(entries, e)
	if len(out) > opsHistoryMax {
		out = out[len(out)-opsHistoryMax:]
	}
	return out
}

// ── migration from the v1/v2 shapes ───────────────────────────────────────

// migrateHistory turns the status file just read into the v3 shape: every
// host that has a last conclusion but no history gets one entry built from
// it (the old fields are "a history of length one"), and every entry gets its
// verdict filled in from its counts when only the counts were stored. v1
// files (a bare timestamp per scene, no hosts) simply stay empty; v2 files
// keep their top-level fields untouched.
func (f *opsStatusFile) migrateHistory() {
	for host, st := range f.Hosts {
		if len(st.History) == 0 {
			if st.At.IsZero() {
				continue
			}
			st.History = []opsHistoryEntry{opsHistoryFromStatus(st)}
		} else {
			st.History = opsNormalizeHistory(st.History)
		}
		f.Hosts[host] = st
	}
	if f.Version < opsStatusVersion {
		f.Version = opsStatusVersion
	}
}

// opsHistoryFromStatus seeds the first history entry of a host from the v2
// conclusion fields: its time, target, counts and the failed findings that
// Worst kept. A snapshot without counts keeps an empty verdict and zero
// counts, so nothing downstream treats it as a real measurement.
func opsHistoryFromStatus(st opsHostStatus) opsHistoryEntry {
	e := opsHistoryEntry{
		At:      st.At,
		Pass:    st.Counts.Pass,
		Fail:    st.Counts.Fail,
		Warn:    st.Counts.Warn,
		Skip:    st.Counts.Skip,
		Target:  st.Target,
		Profile: st.Profile,
	}
	if e.hasCounts() {
		e.Verdict = opsCheckVerdict(st.Counts)
	}
	for _, f := range st.Worst {
		if f.Result == checks.Fail && f.ID != "" {
			e.Fails = append(e.Fails, f.ID)
		}
	}
	sort.Strings(e.Fails)
	return e
}

// opsNormalizeHistory fills in a missing verdict from the entry's own counts
// (a hand-written or older entry that only stored the numbers).
func opsNormalizeHistory(in []opsHistoryEntry) []opsHistoryEntry {
	out := make([]opsHistoryEntry, len(in))
	for i, e := range in {
		if e.Verdict == "" && e.hasCounts() {
			e.Verdict = opsCheckVerdict(e.counts())
		}
		out[i] = e
	}
	return out
}

// ── 本次 vs 上次 ──────────────────────────────────────────────────────────

// opsRunDiff is the outcome of comparing one run with the run before it.
type opsRunDiff struct {
	First     bool     // no earlier checkup to compare with
	Unknown   bool     // the earlier checkup recorded no counts or no target: nothing to compare
	Different bool     // the earlier checkup evaluated another pack or profile
	Other     string   // the target the earlier checkup evaluated (when Different)
	OtherProf bool     // whether Other was a profile
	NewFails  []string // ids failing now that did not fail last time
	Fixed     []string // ids that failed last time and pass now
}

// comparable reports whether there is a real comparison to draw.
func (d opsRunDiff) comparable() bool { return !d.First && !d.Unknown && !d.Different }

// opsCompareRuns compares the current run's findings with the checkup before
// it. entries is the host's history, oldest first; curAt is when the current
// run finished (op.findingsAt, zero when nothing ran in this session); target
// and profile are what the current run evaluated. When the last history entry
// is the current run itself, the one before it is 上次; when the current run
// was not recorded (an offline rerun against cached facts), the last recorded
// checkup is 上次. A history with no earlier entry is 第一次体检, an earlier
// entry without counts (or without a target) is not compared at all, and an
// earlier run of another pack or profile is not compared either: check ids of
// two packs are not the same set of checks, so every failure would read as new
// and every old failure as fixed.
func opsCompareRuns(entries []opsHistoryEntry, curAt time.Time, target string, profile bool, findings []checks.Finding) opsRunDiff {
	prev := -1
	if n := len(entries); n > 0 {
		prev = n - 1
		if !curAt.IsZero() && entries[prev].At.Equal(curAt) {
			prev--
		}
	}
	if prev < 0 {
		return opsRunDiff{First: true}
	}
	last := entries[prev]
	if !last.hasCounts() || last.Verdict == "" || last.Target == "" {
		return opsRunDiff{Unknown: true}
	}
	if last.Target != target || last.Profile != profile {
		return opsRunDiff{Different: true, Other: last.Target, OtherProf: last.Profile}
	}
	now := map[string]checks.Result{}
	for _, f := range findings {
		if f.ID != "" {
			now[f.ID] = f.Result
		}
	}
	thenFails := map[string]bool{}
	for _, id := range last.Fails {
		thenFails[id] = true
	}
	var d opsRunDiff
	for id, res := range now {
		if res == checks.Fail && !thenFails[id] {
			d.NewFails = append(d.NewFails, id)
		}
	}
	// 已修复 means the check passes now. A failure that turned into SKIP (the
	// facts could not be read this time) or WARN is not fixed, and a check the
	// current pack no longer contains says nothing either — counting those as
	// fixed would report a repair that never happened.
	for id := range thenFails {
		if res, ok := now[id]; ok && res == checks.Pass {
			d.Fixed = append(d.Fixed, id)
		}
	}
	sort.Strings(d.NewFails)
	sort.Strings(d.Fixed)
	return d
}

// opsFindingTitleByID is the readable title of a finding id among findings,
// falling back to the id itself when the current pack no longer has it (the
// previous run may have been another pack).
func opsFindingTitleByID(findings []checks.Finding, id string) string {
	for _, f := range findings {
		if f.ID == id {
			return opsFindingTitle(f)
		}
	}
	return id
}

// ── the trend panel's open state ──────────────────────────────────────────

// trendOpen reports whether the host's history list is expanded. The flag
// lives on the host's status object with json:"-" — it is view state, never
// written to ops-status.json — so it survives switching to another host and
// back without adding a field to opsState (issue #41 phase 3 keeps this
// file's neighbours untouched).
func (p *opsState) trendOpen(host string) bool {
	if host == "" {
		return false
	}
	p.ensureStatuses()
	return p.statuses[host].TrendOpen
}

// toggleTrend flips the host's history list between open and closed.
func (p *opsState) toggleTrend(host string) {
	if host == "" {
		return
	}
	p.ensureStatuses()
	st := p.statuses[host]
	st.TrendOpen = !st.TrendOpen
	p.statuses[host] = st
}
