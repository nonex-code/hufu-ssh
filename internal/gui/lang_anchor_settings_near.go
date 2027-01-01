package gui

// English strings of the settings pages' in-card feedback and second
// confirmations: the 测试连接 answer of one MCP server and the delete
// confirmations of a server and of an AI model (settings_mcp.go,
// settings_ai.go). An entry never replaces one already in the catalogue.
func init() {
	catalog := map[string]string{
		"%s：连接失败或没有工具（看终端日志）": "%s: no connection, or it offered no tools (see the terminal log)",
		"%s：%d 个工具":        "%s: %d tools",
		"确认删除 MCP 服务器 %s？": "Delete the MCP server %s?",
		"确认删除模型 %s？":       "Delete the model %s?",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
