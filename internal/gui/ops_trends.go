package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
)

// 体检趋势与历史 (issue #41 phase 3) are the two places the recorded history
// (ops_history.go) is read, both on the 脚本 pane's result screen: the
// 体检趋势 card — the mini bar of recent verdicts, the 上次体检 line, the
// expandable history list and 导出历史报告… — and the 上次 vs 本次 card, which
// names the checks that fail now but did not last time (新失败) and the ones
// that failed last time and pass now (已修复). Nothing here evaluates a check
// or talks to a host: it only presents what recordHistory stored.

// scriptTrendCard is the 体检趋势 card: one coloured square per kept checkup
// (red any failure, amber warnings only, green clean, grey an old snapshot
// without counts), newest last, the last checkup's 失败/警告 counts and when it
// ran, and — once the bar is clicked — the history list (time, verdict,
// counts, target pack) and 导出历史报告…. The bar's open state is per host:
// switching to another host and back keeps it as it was.
func (a *App) scriptTrendCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	store := a.opsStore()
	entries := store.history(st.host)
	opsCard(c, t, "", func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("体检趋势")).FontSize(fontSmall).Bold().SingleLine()
			if len(entries) == 0 {
				ui.Text(c, tr("还没有体检历史：体检一次后这里会出现趋势。")).
					FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).Shrink(1).SingleLine()
				return
			}
			open := store.trendOpen(st.host)
			a.scriptTrendBar(c, t, st, entries, open)
			ui.Text(c, opsTrendLastLine(entries[len(entries)-1])).
				FontSize(fontSmall).TextColor(t.TextMuted).Grow(1).Shrink(1).SingleLine()
			opsButton(c, t, "script:trend:export", tr("导出历史报告…"), func() { a.scriptExportHistory(tb) })
		})
		if len(entries) == 0 || !store.trendOpen(st.host) {
			return
		}
		for i := len(entries) - 1; i >= 0; i-- {
			opsTrendRow(c, t, entries[i])
		}
	})
}

// scriptTrendBar is the clickable mini bar: one square per kept checkup,
// oldest left. Its accessible name says what a click does, and each square
// carries its position so a test (or a reader) can tell them apart.
func (a *App) scriptTrendBar(c *ui.Context, t *ui.Theme, st *scriptState, entries []opsHistoryEntry, open bool) {
	aria := tr("体检趋势：点开历史列表")
	if open {
		aria = tr("体检趋势：收起历史列表")
	}
	bar := ui.ButtonBase(c.Key("script:trend:bar")).Label(aria).Tooltip(aria).
		Height(controlH).Padding(8, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border).Gap(3).AlignItems(ui.Center)
	bar.Children(func() {
		for i, e := range entries {
			col := opsToneColor(opsStatusTone(e.hasCounts(), e.counts()), t)
			ui.Row(c).Width(10).Height(10).Radius(3).Background(col).
				Label(fmt.Sprintf("%s:%d", tr("趋势点"), i+1))
		}
	})
	if bar.Hovered() {
		bar.Background(t.SurfaceHover)
	}
	if bar.Clicked() {
		a.opsStore().toggleTrend(st.host)
	}
}

// opsTrendLastLine is the 上次体检 line: 「上次体检：失败 3 · 警告 3 · 10 分钟前」,
// or just the time for an old snapshot whose counts were never recorded.
func opsTrendLastLine(e opsHistoryEntry) string {
	if !e.hasCounts() {
		return fmt.Sprintf(tr("上次体检：%s"), shortAgo(e.At))
	}
	return fmt.Sprintf(tr("上次体检：失败 %d · 警告 %d · %s"), e.Fail, e.Warn, shortAgo(e.At))
}

// opsHistoryVerdictWord is the risk conclusion of one history entry in words:
// 有风险 / 需注意 / 正常, or a dash for an old snapshot without counts.
func opsHistoryVerdictWord(e opsHistoryEntry) string {
	switch e.Verdict {
	case opsSceneVerdictFail:
		return tr("有风险")
	case opsSceneVerdictWarn:
		return tr("需注意")
	case opsSceneVerdictOK:
		return tr("正常")
	}
	return "—"
}

// opsHistoryCountsText is one history row's count summary.
func opsHistoryCountsText(e opsHistoryEntry) string {
	if !e.hasCounts() {
		return "—"
	}
	return fmt.Sprintf(tr("通过 %d / 失败 %d / 警告 %d / 跳过 %d"), e.Pass, e.Fail, e.Warn, e.Skip)
}

// opsHistoryTargetText is the pack or profile a history entry evaluated.
func opsHistoryTargetText(e opsHistoryEntry) string {
	if e.Target == "" {
		return "—"
	}
	if e.Profile {
		return tr("配置档") + " · " + e.Target
	}
	return e.Target
}

// opsTrendRow is one line of the expanded history list: when, the verdict,
// the four counts and the target pack.
func opsTrendRow(c *ui.Context, t *ui.Theme, e opsHistoryEntry) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, e.At.Local().Format("01-02 15:04")).Width(84).
			FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, opsHistoryVerdictWord(e)).Width(48).FontSize(fontSmall).SingleLine()
		ui.Text(c, opsHistoryCountsText(e)).Grow(1).Shrink(1).
			FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, opsHistoryTargetText(e)).Width(120).
			Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
}

// ── 上次 vs 本次 ──────────────────────────────────────────────────────────

// scriptCheckCompare is the assessment result's 上次 vs 本次 card, right under
// the counts: which checks fail now that did not fail last time (新失败) and
// which failed last time and pass now (已修复). The first checkup of a host
// says 第一次体检; an old snapshot without counts says it cannot compare; an
// earlier run of another pack or profile is not compared.
func (a *App) scriptCheckCompare(c *ui.Context, t *ui.Theme, st *scriptState) {
	diff := opsCompareRuns(a.opsStore().history(st.host), st.findingsAt, st.target, st.targetProfile, st.findings)
	opsCard(c, t, tr("上次 vs 本次"), func() {
		switch {
		case diff.First:
			ui.Text(c, tr("第一次体检")).FontSize(fontSmall).Bold()
			ui.Text(c, tr("这是这台主机的第一次体检；下一次体检后这里会列出新失败和已修复。")).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		case diff.Unknown:
			ui.Text(c, tr("上次体检的记录不完整（没有计数或目标包），这次不做对比。")).
				FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
		case diff.Different:
			other := opsHistoryTargetText(opsHistoryEntry{Target: diff.Other, Profile: diff.OtherProf})
			ui.Text(c, fmt.Sprintf(tr("上次体检用的是另一个目标（%s），不对比。"), other)).
				FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
		default:
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				opsPill(c, t, fmt.Sprintf(tr("新失败 %d"), len(diff.NewFails)), t.Danger)
				opsPill(c, t, fmt.Sprintf(tr("已修复 %d"), len(diff.Fixed)), t.Success)
			})
			if len(diff.NewFails) == 0 && len(diff.Fixed) == 0 {
				ui.Text(c, tr("和上次一致：没有新失败，也没有已修复。")).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				return
			}
			for _, id := range diff.NewFails {
				opsCompareRow(c, t, t.Danger, tr("新失败"), st.findings, id)
			}
			for _, id := range diff.Fixed {
				opsCompareRow(c, t, t.Success, tr("已修复"), st.findings, id)
			}
		}
	})
}

// opsCompareRow is one changed check: its kind (新失败 / 已修复), its title
// and the check id in small mono.
func opsCompareRow(c *ui.Context, t *ui.Theme, col ui.Color, kind string, findings []checks.Finding, id string) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		opsPill(c, t, kind, col)
		ui.Text(c, opsFindingTitleByID(findings, id)).Grow(1).Shrink(1).FontSize(fontSmall).SingleLine()
		ui.Text(c, id).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Shrink(1)
	})
}

// ── 导出历史报告 ───────────────────────────────────────────────────────────

// scriptHistoryMarkdown is the exported history report: the host, when it was
// exported, how many checkups are kept, and every one of them newest first —
// its time, verdict, counts, target pack and failed check ids. The checkup
// report (scriptReportMarkdown) is a report of its own; both are written to
// the same ~/.hufu-ssh/exports directory.
func (a *App) scriptHistoryMarkdown(st *scriptState) string {
	host := st.host
	entries := a.opsStore().history(host)
	var b strings.Builder
	b.WriteString(fmt.Sprintf(tr("# 体检历史报告 — %s"), host) + "\n\n")
	if addr := a.opsHostAddr(host); addr != "" {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s（%s）"), host, addr) + "\n")
	} else {
		b.WriteString(fmt.Sprintf(tr("- 主机：%s"), host) + "\n")
	}
	b.WriteString(fmt.Sprintf(tr("- 导出时间：%s"), time.Now().Format("2006-01-02 15:04:05")) + "\n")
	b.WriteString(fmt.Sprintf(tr("- 保留条数：%d 次（最多保留 %d 次）"), len(entries), opsHistoryMax) + "\n")
	if len(entries) == 0 {
		b.WriteString("\n" + tr("（还没有体检历史）") + "\n")
		return b.String()
	}
	b.WriteString("\n" + tr("## 历史记录") + "\n\n")
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		b.WriteString(fmt.Sprintf("### %s · %s\n",
			e.At.Local().Format("2006-01-02 15:04:05"), opsHistoryVerdictWord(e)))
		if e.hasCounts() {
			b.WriteString(fmt.Sprintf(tr("- 计数：通过 %d / 失败 %d / 警告 %d / 跳过 %d"),
				e.Pass, e.Fail, e.Warn, e.Skip) + "\n")
		} else {
			b.WriteString(tr("- 计数：（这次体检没有记录计数）") + "\n")
		}
		if e.Target != "" {
			b.WriteString(fmt.Sprintf(tr("- 目标：%s"), opsHistoryTargetText(e)) + "\n")
		}
		if len(e.Fails) > 0 {
			b.WriteString(fmt.Sprintf(tr("- 失败项：%s"), strings.Join(e.Fails, ", ")) + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// scriptExportHistory writes the host's checkup history as Markdown under
// ~/.hufu-ssh/exports and shows where it went (the pane prints st.exportMsg
// under the header).
func (a *App) scriptExportHistory(tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil || st.host == "" {
		return
	}
	path, err := opsWriteExport("ops-history-"+st.host+"-"+time.Now().Format("20060102-150405")+".md", a.scriptHistoryMarkdown(st))
	if err != nil {
		st.exportMsg = tr("导出失败：") + err.Error()
	} else {
		st.exportMsg = tr("已导出历史报告：") + path
	}
	a.invalidate()
}

// scriptRecheckView is the 体检一次 comparison card: the new counts and the
// findings that changed since the run before it. It is rendered by both the
// assessment flow and the safe flow, so a re-check started from either shows
// the same card.
func (a *App) scriptRecheckView(c *ui.Context, t *ui.Theme, st *scriptState) {
	if st.recheck == nil {
		return
	}
	opsCard(c, t, "", func() {
		ui.Text(c, fmt.Sprintf(tr("复检结果：%s · %s"), opsCountsText(st.recheck.Counts), shortAgo(st.recheck.At))).
			FontSize(fontSmall).TextColor(t.TextMuted)
		if len(st.recheck.Changed) == 0 {
			ui.Text(c, tr("检查项结果没有变化。")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		for _, ch := range st.recheck.Changed {
			ui.Text(c, "✓ "+ch).FontSize(fontMicro).TextColor(t.Success).SingleLine()
		}
	})
}
