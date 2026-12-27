package gui

// English strings of the 服务 sub view of the 系统 pane (system_services.go).
// New text lives here instead of lang.go / lang_en.go, per the domain file
// split the other panels follow. An entry never replaces one that is already
// there: a shared word (筛选, 清空, 确认, 取消, 刷新, 启动, 停止, 重启, 服务, 日志 ·)
// keeps the translation the rest of the window uses, so only the keys this sub
// view introduces are listed.
func init() {
	catalog := map[string]string{
		// Not repeated here because another lang file already defines them with the
		// same English: 描述 (lang_containers_images.go) and 将执行：%s
		// (lang_system_firewall.go). A second entry would be dead and
		// TestSystemServicesLangCoversEveryTrInSource red.

		// Host without systemd.
		"这台主机没有运行 systemd": "This host is not running systemd",
		"没有 systemctl 或者系统不是由 systemd 启动（容器、sysvinit、WSL 都是这样）：服务子页在这台主机上不可用": "There is no systemctl, or the system was not booted with systemd (containers, sysvinit and WSL all look like this): the Services sub view is not available on this host",

		// List, filter and empty states.
		"unit 名或描述": "unit name or description",
		"筛选服务":      "Filter services",
		"没有服务":      "No services",
		"点右上『刷新』重新读取；列表来自 systemctl list-units --type=service": "Press Refresh at the top right to read again; the list comes from systemctl list-units --type=service",
		"没有匹配的服务":              "No matching services",
		" · 点击查看详情和日志":         " · click to see its details and journal",
		"点表格里的 unit 查看详情和最近日志": "Click a unit in the table to see its details and recent journal",

		// Detail, actions and confirmation.
		"详情 · ":         "Details · ",
		"正在读取 unit 详情…": "Reading the unit details…",
		"服务操作":          "Service action",
		"已执行：":          "Ran: ",
		"重载":            "Reload",
		"启用":            "Enable",
		"禁用":            "Disable",
		"同时立即生效（--now）": "Also start / stop it now (--now)",
		"还没有日志输出":       "No log output yet",

		// The row's 操作 column: 更多 opens and closes the unit's panel. 操作
		// and 更多 themselves are the container table's words and keep its
		// English (Actions, More).
		"展开：详情、日志和更多动作": "Open: details, journal and more actions",
		"收起：详情、日志和更多动作": "Close: details, journal and more actions",

		// A critical system service is read-only here: no row buttons, no verbs
		// in the panel, and the reason on screen.
		"关键系统服务": "Critical system service",
		"关键系统服务不在此处操作，请在终端自行处理": "Critical system services are not changed here: handle them in a terminal",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
