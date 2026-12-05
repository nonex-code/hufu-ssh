package gui

// English strings for the external MCP server settings page.
func init() {
	for zh, en := range map[string]string{
		"外部工具服务器":    "External tool servers",
		"外部 MCP 服务器": "External MCP servers",
		"连接外部 stdio / HTTP MCP server，把它们的工具以 server.tool 暴露给 AI。": "Connect external stdio / HTTP MCP servers and expose their tools to the AI as server.tool.",
		"导入 JSON": "Import JSON",
		"导出 JSON": "Export JSON",
		"＋ 添加服务器": "+ Add server",
		"超时(s)":   "Timeout (s)",
		"测试连接":    "Test connection",
		"工具权限":    "Tool permissions",
		"allow 直接调用，approval 需要在配置中改为 allow 后才可调用，deny 拒绝。": "allow calls directly; approval must be changed to allow before calling; deny rejects.",
		"读取失败：":       "Read failed: ",
		"解析失败：":       "Parse failed: ",
		"已导入 %d 个服务器": "Imported %d servers",
		"导出失败：":       "Export failed: ",
		"已导出：":        "Exported: ",
		"导入 MCP 配置":   "Import MCP config",
		"导出 MCP 配置":   "Export MCP config",
		"%s：连接失败或没有工具（看终端日志）": "%s: connection failed or has no tools (see terminal log)",
		"%s：%d 个工具": "%s: %d tools",
	} {
		enCatalog[zh] = en
	}
}
