package gui

// English strings of the ops pane (issue #14) and of the runbook panel it
// renders. New text lives here instead of lang.go / lang_en.go, per the domain
// file split the other panels already follow (lang_health.go, lang_hosts.go,
// ...). An entry never replaces one that is already there: a shared word like
// 取消 keeps the translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// Pane chrome.
		"巡检":     "Checks",
		"安全动作":   "Safe actions",
		"事实采集":   "Fact collection",
		"采集事实":   "Collect facts",
		"策略包":    "Policy pack",
		"配置档":    "Profile",
		"基于缓存事实": "from cached facts",
		"还没有这台主机的事实缓存：先采集一次":            "No cached facts for this host yet: collect once first",
		"通过 %d / 失败 %d / 警告 %d / 跳过 %d": "%d pass / %d fail / %d warn / %d skip",
		"结果":  "Result",
		"检查项": "Check",
		"证据":  "Evidence",

		// 事实.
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
		"采集于 %s":       "collected %s",
		"来自缓存":         "from cache",

		// 安全动作.
		"没有可用的安全动作":    "No safe action is available",
		"先选择一个安全动作":    "Pick a safe action first",
		"是":            "Yes",
		"否":            "No",
		"准备执行":         "Prepare to run",
		"这个动作没有可执行的脚本": "This action has no script to run",
		"计划":           "Plan",
		"（没有计划说明）":     "(no plan lines)",
		"备份":           "Backup",
		"回滚":           "Rollback",
		"确认":           "Confirm",
		"取消":           "Cancel",
		"执行结果":         "Result",
		"审批":           "Approval",
		"没有输出":         "No output",
		"… 其余 %d 行":    "… %d more lines",

		// Runbook.
		"dry-run":          "dry-run",
		"真实运行":             "Run for real",
		"确认真实运行：":          "Run for real: ",
		"还没有 runbook 运行记录": "No runbook run yet",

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
