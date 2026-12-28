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
		// AI cockpit → terminal (issue #10) and the terminal's `ai` command
		// (issue #11).
		"AI 请求在终端中执行":   "AI asks to run a command in the terminal",
		"允许":            "Allow",
		"终端输入":          "Terminal input",
		"fill 只填入":      "fill (type only)",
		"execute 确认后执行": "execute (after confirming)",
		"off 关闭":        "off",
		"已填入":           "Filled",
		"已执行":           "Executed",
		"未结束":           "Still running",
		"AI 正在忙，请等它答完或先在面板里点停止":             "AI is busy: wait for its answer, or press Stop in the panel first",
		"AI 未启用：在设置里配置 API Key 并开启 Copilot": "AI is off: set the API key and turn Copilot on in Settings",
		"用法：ai <自然语言，例如：ai 看看磁盘>":           "Usage: ai <plain-language request, e.g. ai check the disk>",
		"（已中断）":         "(interrupted)",
		"终端里的 AI 回答进行中": "The terminal's AI answer is still running",
	} {
		enCatalog[zh] = en
	}
}
