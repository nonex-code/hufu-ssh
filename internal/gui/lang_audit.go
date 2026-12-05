package gui

func init() {
	for zh, en := range map[string]string{
		"actor：human/ai":    "actor: human/ai",
		"来源：ai/cli/gui/mcp": "source: ai/cli/gui/mcp",
		"主机":                "Host",
		"全部结果":              "All results",
		"成功":                "OK",
		"失败":                "Failed",
		"拒绝":                "Denied",
		"清除筛选":              "Clear filters",
		"导出 JSONL":          "Export JSONL",
		"导出 CSV":            "Export CSV",
		"导出审计日志":            "Export audit log",
		"审计日志":              "Audit log",
		"没有审计日志可导出。":        "There is no audit log to export.",
		"正在导出…":             "Exporting…",
		"导出失败：":             "Export failed: ",
		"已导出：":              "Exported: ",
		"没有符合筛选条件的记录。":      "No entries match these filters.",
	} {
		enCatalog[zh] = en
	}
}
