package gui

// English text of 体检历史 / 趋势 (issue #41 phase 3): the labels, sentences
// and report lines of ops_trends.go and ops_history.go. Like lang_ops.go and
// lang_ops_bench.go, an entry never replaces one that is already in enCatalog —
// a shared word like 有风险 or 通过 %d / 失败 %d / 警告 %d / 跳过 %d keeps the
// translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// ── 概览: 体检趋势 card ──────────────────────────────────────────────
		"体检趋势": "Checkup trend",
		"还没有体检历史：体检一次后这里会出现趋势。": "No checkup history yet: run a checkup and the trend appears here.",
		"导出历史报告…":                 "Export history…",
		"体检趋势：点开历史列表":             "Checkup trend: open the history list",
		"体检趋势：收起历史列表":             "Checkup trend: close the history list",
		"趋势点":                     "Trend dot",
		"上次体检：%s":                 "Last checkup: %s",
		"上次体检：失败 %d · 警告 %d · %s": "Last checkup: %d failed · %d warned · %s",

		// ── 巡检: 上次 vs 本次 ──────────────────────────────────────────────
		"上次 vs 本次": "Last run vs this run",
		"第一次体检":    "First checkup",
		"这是这台主机的第一次体检；下一次体检后这里会列出新失败和已修复。": "This is the host's first checkup; after the next one this card lists new failures and fixed checks.",
		"上次体检的记录不完整（没有计数或目标包），这次不做对比。":     "The last checkup record is incomplete (no counts or no target), so there is nothing to compare.",
		"上次体检用的是另一个目标（%s），不对比。":            "The last checkup evaluated another target (%s), so there is no comparison.",
		"新失败":    "New failure",
		"已修复":    "Fixed",
		"新失败 %d": "%d new failures",
		"已修复 %d": "%d fixed",
		"和上次一致：没有新失败，也没有已修复。": "Same as last time: no new failures and nothing fixed.",

		// ── 导出历史报告 ────────────────────────────────────────────────────
		"已导出历史报告：":               "History report exported: ",
		"# 体检历史报告 — %s":          "# Checkup history report — %s",
		"- 导出时间：%s":              "- Exported: %s",
		"- 保留条数：%d 次（最多保留 %d 次）": "- Kept: %d runs (at most %d)",
		"（还没有体检历史）":              "(no checkup history yet)",
		"## 历史记录":                "## History",
		"- 计数：（这次体检没有记录计数）":      "- Counts: (this checkup recorded no counts)",
		"- 目标：%s":                "- Target: %s",
		"- 失败项：%s":               "- Failed checks: %s",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
