package gui

// English strings for the external MCP server settings page.
func init() {
	for zh, en := range map[string]string{
		"外部工具服务器":    "External tool servers",
		"外部 MCP 服务器": "External MCP servers",
		"连接外部 stdio / HTTP MCP server：权限、审计与配置里的键用 server.tool，发给模型的工具名按 [a-zA-Z0-9_-] 规整为 server__tool（供应商不接受点号）。": "Connect external stdio / HTTP MCP servers. Permissions, the audit trail and the config keys use server.tool; the name sent to the model is normalized to server__tool, because providers reject a dot in a function name.",
		"导入 JSON": "Import JSON",
		"导出 JSON": "Export JSON",
		"＋ 添加服务器": "+ Add server",
		"超时(s)":   "Timeout (s)",
		"测试连接":    "Test connection",
		"工具权限":    "Tool permissions",
		"allow 直接调用；approval 每次调用先在窗口里弹出确认，拒绝则不执行；deny 直接拒绝。未列出的工具依次按 server.tool、server、* 匹配，默认 allow。": "allow calls directly; approval asks for confirmation in a window before every call and nothing runs when it is refused; deny rejects. Tools not listed fall back to server.tool, then server, then *, defaulting to allow.",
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
