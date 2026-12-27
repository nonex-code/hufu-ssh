package gui

// English strings of the 系统 pane's own chrome (system.go): the header's
// one-line summary of each sub view and the shared confirmation strip. Keys
// the rest of the window already translates (读取中…, 刷新当前页, 确认, 取消,
// 系统 · , 将执行：%s, 当前生效的：, 未发现) are deliberately absent: init() never
// replaces an existing entry.
func init() {
	catalog := map[string]string{
		// The header summary line of each sub view.
		"crontab %d 条":       "%d crontab entries",
		"timers %d 个":        "%d timers",
		"crontab 读取失败":       "crontab read failed",
		"timers 读取失败":        "timers read failed",
		"共 %d 个服务 · 失败 %d 个": "%d services · %d failed",

		// The confirmation strip while the command is already on its way.
		"执行中…": "Running…",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
