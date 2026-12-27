package gui

// English text of the AI participation feature (issue #44 phase 2): the AI
// badge on the scene cards and the selector on the AI settings page. Like the
// other lang_* files, an entry never replaces one already in enCatalog.
func init() {
	catalog := map[string]string{
		// Scene AI badges.
		"AI 可执行": "AI can run",
		"需人确认":   "Needs human confirmation",
		"仅人处理":   "Human only",

		// AI settings page: 执行策略 — AI 参与程度.
		"AI 参与程度":   "AI participation",
		"ask 只规划":   "ask: plan only",
		"allow 可执行": "allow: can run",
		"deny 仅人处理": "deny: human only",
		"AI 参与程度：脚本未声明 ai 时生效——ask 只让 AI dry-run、真正执行由人在界面完成；allow 允许 AI 执行（每次改动仍弹人工审批）；deny 让 AI 不碰任何改动。": "AI participation applies when a script declares no ai: ask lets the AI only dry-run and leaves the real run to a human in the window; allow lets the AI run it (every change still asks for approval); deny keeps the AI out of every change.",
	}
	for k, v := range catalog {
		if _, ok := enCatalog[k]; !ok {
			enCatalog[k] = v
		}
	}
}
