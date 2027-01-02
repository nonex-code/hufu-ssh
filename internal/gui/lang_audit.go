package gui

func init() {
	for zh, en := range map[string]string{
		"actor：human/ai":               "actor: human/ai",
		"来源：ai/cli/gui/mcp/server/tls": "source: ai/cli/gui/mcp/server/tls",
		"主机":                           "Host",
		"全部结果":                         "All results",
		"成功":                           "OK",
		// The filter labels are deliberately distinct keys: "失败" and "拒绝"
		// are shared with approval buttons and queue states, whose wording must
		// not change when this page needs a different word.
		"结果：成功":        "Result: OK",
		"结果：失败":        "Result: failed",
		"结果：拒绝":        "Result: denied",
		"清除筛选":         "Clear filters",
		"导出 JSONL":     "Export JSONL",
		"导出 CSV":       "Export CSV",
		"导出审计日志":       "Export audit log",
		"审计日志":         "Audit log",
		"没有审计日志可导出。":   "There is no audit log to export.",
		"正在导出…":        "Exporting…",
		"导出失败：":        "Export failed: ",
		"已导出：":         "Exported: ",
		"没有符合筛选条件的记录。": "No entries match these filters.",
		// The page shows human GUI/CLI actions too, not only AI traffic.
		"活动日志 · %d": "Activity log · %d",
		"还没有记录。人或 AI 通过 GUI、MCP 或 CLI 操作时会出现在这里。": "No records yet. Human and AI actions through the GUI, MCP or the CLI appear here.",
	} {
		enCatalog[zh] = en
	}
}
