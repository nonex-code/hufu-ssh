package gui

// English text of the session's 脚本 pane (script.go, script_view.go,
// script_fix.go): the script picker, the 直接做 panel, the flow stages and the
// result zone. Like the other lang files, an entry never replaces one that is
// already in enCatalog — the shared words keep the translations the rest of
// the window already uses.
func init() {
	catalog := map[string]string{
		// ── the pane and its header ───────────────────────────────────────
		"脚本":   "Scripts",
		"选择脚本": "Choose a script",
		"直接做":  "Direct action",
		"选一个脚本，或按「直接做」挑一个":                         "Pick a script, or press Direct action",
		"上面选一个脚本执行；「直接做」可以直接挑任意检查包 / 配置档，或一个安全动作。": "Pick a script to run above; Direct action takes any policy pack / profile or one safe action.",
		"直接挑一个检查包 / 配置档，或一个安全动作执行。":                "Pick any policy pack / profile, or one safe action, and run it.",
		"检查包 / 配置档": "Policy pack / profile",
		"运行脚本":      "Run script",
		"选好脚本后点「运行脚本」：只读采集事实并评估；「用上次采集离线复算」不连接主机。":         "Once a script is picked, press Run script: it collects the facts read-only and evaluates them; re-evaluating the last snapshot does not reach the host.",
		"先选择一个脚本（策略包或配置档）":                                 "Pick a script (policy pack or profile) first",
		"按「直接做」挑一个 ssh_safe_* 安全动作：它先生成计划并跑只读预检，确认后才会改主机。": "Press Direct action to pick an ssh_safe_* action: it builds a plan and runs the read-only pre-check first; nothing changes on the host until you confirm.",
		"脚本：":  "Script: ",
		"搜索脚本": "Search scripts",
		"搜索脚本（标题、id、说明或标签）": "Search scripts (title, id, description or tag)",
		"这个筛选下没有脚本":         "No script matches this filter",

		// ── the flows ─────────────────────────────────────────────────────
		"一键整改": "Fix it",
		"试运行":  "Dry run",
		"报告":   "Report",

		// ── the result zone ───────────────────────────────────────────────
		"查看事实": "Show facts",
		"收起事实": "Hide facts",
		"点「只读采集事实」或「运行脚本」跑一次只读采集：系统、sshd、重启需求、账号、监听端口与防火墙。": "Press Collect facts (read-only) or Run script to collect once: OS, sshd, reboot, accounts, listening sockets and firewall.",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
