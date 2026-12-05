package gui

// English strings for the AI context, memory and export surfaces.
func init() {
	for zh, en := range map[string]string{
		"即将注入的上下文":     "Context to inject",
		"当前没有可注入的上下文。": "No context to inject right now.",
		"长期记忆：":        "Long-term memory: ",
		"导出 AI 会话":     "Export AI session",
		"导出 Markdown":  "Export Markdown",
		"导出 JSON":      "Export JSON",
		"记忆文件":         "Memory file",
		"重新加载":         "Reload",
		"保存记忆":         "Save memory",
		"写入长期记忆，例如常用主机、约定和排障偏好。": "Long-term memory, e.g. common hosts, conventions and troubleshooting preferences.",
		"AI 操作始终写入审计日志。":         "AI actions are always written to the audit log.",
		"工具并发上限":                 "Tool concurrency limit",
		"最近输出行数":                 "Recent output lines",
		"读取失败：":                  "Read failed: ",
		"文件尚不存在，保存后创建。":          "The file does not exist yet; save to create it.",
		"已加载 %d 字节":              "Loaded %d bytes",
		"已保存 %d 字节":              "Saved %d bytes",
		"创建目录失败：":                "Create directory failed: ",
		"保存失败：":                  "Save failed: ",
		"记忆路径为空":                 "The memory path is empty",
	} {
		enCatalog[zh] = en
	}
}
