package gui

// English strings of the ops pane (issue #14) and of the runbook panel it
// renders. New text lives here instead of lang.go / lang_en.go, per the domain
// file split the other panels already follow (lang_health.go, lang_hosts.go,
// ...). An entry never replaces one that is already there: a shared word like
// 取消 keeps the translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// Pane chrome.
		"运维":      "Operations",
		"运维 · ":   "Operations · ",
		"巡检":      "Checks",
		"事实":      "Facts",
		"安全动作":    "Safe actions",
		"事实采集":    "Fact collection",
		"Runbook": "Runbook",
		"运维面板":    "Ops pane",
		"采集事实":    "Collect facts",
		"采集并巡检":   "Collect and check",
		"用缓存事实评估": "Evaluate cached facts",
		"策略包":     "Policy pack",
		"配置档":     "Profile",
		"策略：":     "Policy: ",
		"基于缓存事实":  "from cached facts",
		"选择策略包或配置档，然后运行巡检；用缓存事实评估不连接主机。": "Pick a policy pack or profile, then run the checks; evaluating cached facts does not reach the host.",
		"先选择一个策略包或配置档":                   "Pick a policy pack or profile first",
		"还没有这台主机的事实缓存：先采集一次":             "No cached facts for this host yet: collect once first",
		"通过 %d / 失败 %d / 警告 %d / 跳过 %d":  "%d pass / %d fail / %d warn / %d skip",
		"结果":  "Result",
		"检查项": "Check",
		"标题":  "Title",
		"证据":  "Evidence",

		// 事实.
		"系统":           "OS",
		"内核":           "Kernel",
		"sshd 版本":      "sshd version",
		"sshd 配置检查":    "sshd config test",
		"重启需求":         "Reboot needed",
		"空密码账号":        "Accounts with an empty password",
		"免密 sudo":      "Passwordless sudo",
		"监听端口":         "Listening sockets",
		"防火墙":          "Firewall",
		"审计与 NTP":      "Audit & NTP",
		"未支持":          "Unsupported",
		"通过":           "ok",
		"失败（rc=%d）":    "failed (rc=%d)",
		"需要":           "yes",
		"不需要":          "no",
		"没有":           "none",
		"%d 个：%s":      "%d: %s",
		" … 共 %d 条":    " … %d in total",
		"NTP 已同步":      "NTP synchronised",
		"NTP 未同步":      "NTP not synchronised",
		"还没有这台主机的事实快照": "No facts snapshot for this host yet",
		"点『采集事实』跑一次只读采集：系统、sshd、重启需求、账号、监听端口与防火墙。": "Press Collect facts to run one read-only collection: OS, sshd, reboot, accounts, listening sockets and firewall.",
		"采集于 %s": "collected %s",
		"来自缓存":   "from cache",

		// 安全动作.
		"没有可用的安全动作": "No safe action is available",
		"先选择一个安全动作": "Pick a safe action first",
		"先选一个安全动作：它先生成 Plan 并跑只读 guard，确认后才会改主机。": "Pick a safe action: it builds a plan and runs the read-only guards first; nothing changes on the host until you confirm.",
		"是":              "Yes",
		"否":              "No",
		"Plan（只读 guard）": "Plan (read-only guards)",
		"准备执行":           "Prepare to run",
		"先生成 Plan":       "Build the plan first",
		"这个动作没有可执行的脚本":   "This action has no script to run",
		"参数已改，请重新 Plan":  "The arguments changed; build the plan again",
		"计划":             "Plan",
		"（没有计划说明）":       "(no plan lines)",
		"备份":             "Backup",
		"回滚":             "Rollback",
		"只读 guard":       "Read-only guards",
		"确认执行：":          "Run now: ",
		"确认":             "Confirm",
		"取消":             "Cancel",
		"执行结果":           "Result",
		"审批":             "Approval",
		"没有输出":           "No output",
		"… 其余 %d 行":      "… %d more lines",

		// Runbook.
		"没有可用的 runbook": "No runbook is available",
		"先选择一个 runbook": "Pick a runbook first",
		"选一个 runbook 预览它的步骤，先跑 dry-run（只跑只读 guard）再决定是否真跑。": "Pick a runbook to preview its steps; run the dry-run (only the read-only guards) before deciding to run it for real.",
		"dry-run":          "dry-run",
		"真实运行":             "Run for real",
		"确认真实运行：":          "Run for real: ",
		"还没有 runbook 运行记录": "No runbook run yet",
		"运行中":              "running",

		// The runbook panel's own text (runbook.go, review S5).
		"合规检查": "Compliance check",
		"dry-run：只跑只读 guard，不改主机": "dry-run: runs only the read-only guards, the host is left unchanged",
		"已自动回滚":         "rolled back automatically",
		"回滚失败，需要人工处理":   "rollback failed; a human must finish it",
		"需要人工回滚（未自动执行）": "needs a manual rollback (not run automatically)",
		"运行 ID": "Run ID",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
