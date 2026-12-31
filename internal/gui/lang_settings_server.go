package gui

// English text of the editable 本服务端 half of the settings page
// (settings_server.go): the six cards, their fields and the note each save
// writes inside its own card. Like the other lang_* files, an entry never
// replaces one already in the catalogue, so the strings the AI page already
// translates keep that wording.
func init() {
	catalog := map[string]string{
		// The cards and their save buttons.
		"保存 AI 设置":  "Save AI settings",
		"保存 MCP 设置": "Save MCP settings",
		"通知":        "Notifications",
		"保存通知设置":    "Save notification settings",
		"保存监控设置":    "Save monitor settings",
		"健康采样":      "Health sampling",
		"保存健康采样":    "Save health sampling",
		"默认值":       "Defaults",
		"保存默认值":     "Save defaults",

		// AI card.
		"记忆":           "Memory",
		"审批口径":         "Approval stance",
		"auto 自动执行":    "auto: run without asking",
		"elevate 提权审批": "elevate: ask when privileged",
		"always 全部审批":  "always: ask every time",
		"留空 = 不改动；可填 sk-…、env:NAME 或 file:PATH":          "Empty = unchanged; sk-…, env:NAME or file:PATH",
		"模型列表在「AI Copilot」页管理；这里只改服务端 vault 里的 ai.* 设置。": "The model list is managed on the AI Copilot page; this card edits the ai.* settings in the server's vault.",

		// MCP card.
		"结果字节上限":  "Result size cap",
		"结果字节上限：": "Result size cap: ",
		"并发上限：":   "Concurrency limit: ",
		"服务器增删在「MCP」页；这里保存会把整块 mcp.* 写回，留空的密钥行由服务端保留原值。": "Add and remove servers on the MCP page; saving here writes the whole mcp.* block back, and empty secret rows keep their stored value on the server.",

		// Notify card.
		"启用 webhook":  "Enable webhook",
		"Webhook URL": "Webhook URL",
		"留空 = 不改动；可填 https://…、env:NAME 或 file:PATH": "Empty = unchanged; https://…, env:NAME or file:PATH",
		"最低级别":          "Minimum severity",
		"warning 警告及以上": "warning: warning and above",
		"critical 只发严重": "critical: critical only",
		"告警满足最低级别时把 JSON POST 到这个 URL；留空 = 不改动。": "A fresh alert at or above the minimum severity POSTs JSON to this URL; empty = unchanged.",

		// Monitor card.
		"采样模式":                "Sampling mode",
		"while_session 有会话才采": "while_session: only while a session is live",
		"always 常驻采样":         "always: resident sampler",
		"落盘保存":                "Save to disk",
		"心跳间隔（秒）":             "Heartbeat interval (s)",
		"心跳间隔：":               "Heartbeat interval: ",
		"深度采样（秒）":             "Deep sampling (s)",
		"深度采样：":               "Deep sampling: ",
		"保存目录":                "Save directory",
		"保留天数":                "Keep days",
		"保留天数：":               "Retention days: ",
		"0 = 跟随健康采样":          "0 = follow health sampling",
		"0 = 关闭":              "0 = off",
		"心跳间隔 0 = 跟随健康采样的间隔；深度采样 0 = 关闭；保留天数 0 = 不自动删。": "Heartbeat interval 0 = follow the health sampling interval; deep sampling 0 = off; keep days 0 = never delete automatically.",

		// Health sampling card.
		"采样间隔（秒）":          "Sampling interval (s)",
		"采样间隔：":            "Sampling interval: ",
		"单次超时（秒）":          "Sample timeout (s)",
		"单次超时：":            "Sample timeout: ",
		"失败重试":             "Retries",
		"失败重试：":            "Retries: ",
		"环形缓冲":             "Ring buffer",
		"环形缓冲：":            "Ring buffer: ",
		"告警阈值 warn / crit": "Alert thresholds warn / crit",
		"告警阈值 warn：":       "Alert threshold warn: ",
		"告警阈值 crit：":       "Alert threshold crit: ",
		"冷却（秒）":            "Cooldown (s)",
		"冷却：":              "Cooldown: ",
		"关键服务":             "Critical services",
		"桌面通知":             "Desktop notifications",
		"间隔 1..3600 秒、超时 ≤ 60 秒、重试 0..5、缓冲 0..1000；warn 必须小于 crit。": "Interval 1..3600 s, timeout ≤ 60 s, retries 0..5, ring buffer 0..1000; warn must stay below crit.",

		// Defaults card.
		"命令超时（秒）":  "Command timeout (s)",
		"命令超时：":    "Command timeout: ",
		"最大输出（字节）": "Output cap (bytes)",
		"最大输出：":    "Output cap: ",
		"审批模式":     "Approval mode",
		"命令超时与最大输出是 defaults 里的默认值；审批模式 auto / elevate / always。": "The command timeout and output cap are the defaults in defaults.*; approval mode is auto, elevate or always.",

		// Save notes and the field parsers' errors.
		"没有改动":       "No changes",
		"服务端未连接":     "The server is not connected",
		"已保存 AI 设置":  "AI settings saved",
		"已保存 MCP 设置": "MCP settings saved",
		"已保存通知设置":    "Notification settings saved",
		"已保存监控设置":    "Monitor settings saved",
		"已保存健康采样":    "Health sampling saved",
		"已保存默认值":     "Defaults saved",
		"不是有效的秒数：":   "not a valid number of seconds: ",
		"不是有效的整数：":   "not a valid whole number: ",
		"不是有效的数字：":   "not a valid number: ",
		"数值超出范围：":    "Value out of range: ",
		"工具并发上限：":    "Tool concurrency limit: ",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
