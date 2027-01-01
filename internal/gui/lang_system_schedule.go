package gui

// English text of the 定时任务 sub view (system_schedule.go). Keys the rest of
// the window already translates (刷新, 删除, 确认, 取消, 启动, 停止, 审批, 执行结果,
// 操作, 没有输出, 读取中…, 命令) are deliberately absent: their entry lives where
// it always did, since init() never replaces an existing key.
func init() {
	catalog := map[string]string{
		// crontab card.
		"用户 crontab":      "User crontab",
		"共 %d 行，%d 条定时任务": "%d lines, %d scheduled entries",
		"没有定时任务条目":        "No scheduled entries",
		"在下面的表单里新增一条；修改一条 = 先删除再新增":                                       "Add one with the form below; to change an entry, delete it and add the new one",
		"这台主机还没有 crontab（crontab -l 报 no crontab），这不是错误：下面是空的，可以直接新增第一条。": "This host has no crontab yet (crontab -l answers no crontab). That is not an error: the list is empty and you can add the first entry.",
		"分":        "Min",
		"时":        "Hour",
		"日":        "Day",
		"月":        "Month",
		"周":        "Weekday",
		"删除第 %d 条": "Delete entry %d",
		"删除这一条（整份写回时去掉这一行）":    "Delete this entry (the whole crontab is written back without this line)",
		"crontab -l 失败：":       "crontab -l failed: ",
		"先读取当前 crontab 再修改":    "Read the current crontab before changing it",
		"这台主机没有 systemd timer": "This host has no systemd timer",

		// Add form and its validation messages.
		"新增条目": "Add entry",
		"修改一条 = 先删除再新增；写入时整份 crontab 一起替换（注释和 SHELL/PATH 等设置原样保留）。": "To change an entry, delete it and add the new one. A write replaces the whole crontab; comments and SHELL/PATH settings are kept verbatim.",
		"要执行的命令，不能含换行": "Command to run; no line breaks",
		"定时任务的命令":      "Command of the scheduled entry",
		"生成写入计划":       "Build write plan",
		"先校验并展示将写入的 crontab 和精确命令，确认后才发":                       "Validate, show the crontab that will be written and the exact command; nothing is sent before you confirm",
		"五个时间字段和命令都必填，时间字段可用 * 表示任意；在命令框里按 Enter 等于点「生成写入计划」。": "All five time fields and the command are required; * stands for any value. Pressing Enter in the command field is the same as Build write plan.",
		"字段":            "Field",
		"不能为空":          "must not be empty",
		"%q 含非法字符":      "%q contains an invalid character",
		"%q 超出范围 %d–%d": "%q is outside %d–%d",
		"%q 的区间起点大于终点":  "%q starts after it ends",
		"%q 的步长必须是正整数":  "%q needs a positive step",
		"不能含换行":         "must not contain a line break",
		"不能含 NUL 字符":    "must not contain a NUL byte",
		"%s：%s":         "%s: %s",

		// Write plan and result.
		"将写入的 crontab": "Crontab to write",
		"… 还有 %d 行":    "… %d more lines",
		"确认前不会改动主机：命令在页面底部，点「确认」才会写入。": "The host is untouched until you confirm: the command is on the strip at the bottom of the page and runs only on Confirm.",
		"写入整份 crontab": "Write the whole crontab",
		"写入结果":         "Write result",
		"写入失败：":        "write failed: ",

		// systemd timers.
		"systemd timers":            "systemd timers",
		"%d 个 timer":                "%d timers",
		"systemctl list-timers 失败：": "systemctl list-timers failed: ",
		"systemctl 失败：":             "systemctl failed: ",
		"这台主机可能没有 systemd，或 list-timers 不可用；crontab 条目仍可管理。": "This host may not run systemd, or list-timers is unavailable; the crontab entries can still be managed.",
		"对应的 service": "Activated service",
		"立即触发":        "Run now",
		"现在启动这个 timer 触发的 service": "Start the service this timer activates right now",
		"启动这个 timer":               "Start this timer",
		"停止这个 timer":               "Stop this timer",
		"启用这个 timer":               "Enable this timer",
		"禁用这个 timer":               "Disable this timer",
		"确认条在页面底部：点「确认」才会执行。": "The confirmation strip is at the bottom of the page: the command runs only on Confirm.",
		"unit 名不合法：": "invalid unit name: ",

		// The one 定时任务 list: the columns and the panels under a row.
		"计划 / 下次触发": "Schedule / next run",
		"命令或 unit":  "Command or unit",
		"可写":        "writable",
		" · 点击展开操作": " · click to open its actions",
		"用上面的表单新增一条；修改一条 = 先删除再新增。":                                         "Add one with the form above; to change an entry, delete it and add the new one.",
		"这一条在用户 crontab 里：删除会把整份 crontab 写回（去掉这一行），注释和 SHELL/PATH 等设置原样保留。": "This entry is in the user crontab: deleting it writes the whole crontab back without this line; comments and SHELL/PATH settings are kept verbatim.",
		// Not repeated here because another lang file already defines them with the
		// same English: 将执行：%s (lang_system_firewall.go), 启用 and 禁用
		// (lang_system_services.go), 执行中… (lang_system_pane.go). A second
		// entry would be dead.
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
