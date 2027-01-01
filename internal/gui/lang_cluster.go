package gui

// English strings of the 集群 window (cluster.go). Keys that already have an
// entry elsewhere in the catalogue are reused as they are (主机, 状态, 刷新, 集群,
// 正常, 警告, 错误, 读取中…, 导出 JSON, 导出 CSV, 导出失败：, 已导出到 ), so only the
// strings this window adds live here. The catalogue follows the domain split of
// the other lang_*.go files: an entry never replaces one that is already there.
func init() {
	catalog := map[string]string{
		// The window header.
		"成员来自配置的 clusters；点一个集群看它的监控矩阵":     "Members come from the clusters in the config; pick a cluster to see its monitor matrix",
		"成员来自配置的 clusters；展开一个集群看它的监控矩阵与运行": "Members come from the clusters in the config; open a cluster to see its monitor matrix and run panel",
		"上次刷新 ":  "Last read ",
		"导出集群监控": "Export cluster monitor",

		// The cluster sections of the 服务器 page.
		"展开或收起集群 ": "Expand or collapse the cluster ",
		"未读取":      "Not read",
		"正常 %d":    "%d healthy",
		"警告 %d":    "%d warning",
		"告警 %d":    "%d alerting",
		"错误 %d":    "%d failed",

		// The cluster list and the matrix.
		"%d 个成员":  "%d members",
		"角色：%s":   "Roles: %s",
		"监控矩阵 · ": "Monitor matrix · ",
		"内存%":     "Memory %",
		"磁盘%":     "Disk %",
		"告警":      "Alerts",
		"告警数":     "Alerts",
		"状态 · ":   "Status · ",
		"最严重级别":   "Worst severity",
		"读取时间":    "Read at",
		"没有告警":    "No alerts",

		// Empty states and export results.
		"还没有集群": "No clusters yet",
		"在配置里定义 clusters 后这里会列出":                           "Define clusters in the config and they will be listed here",
		"这个集群还没有成员：在配置里的 members、tags、group 或 keyword 加主机": "This cluster has no members yet: add hosts through members, tags, group or keyword in the config",
		"还没有可导出的行":                                         "Nothing to export yet",

		// The 运行 panel (cluster M2).
		"运行":               "Run",
		"要运行的命令":           "Command to run",
		"命令行":              "Command line",
		"脚本库脚本":            "Library runbook",
		"dry-run（只跑只读守卫）":  "dry-run (read-only guards only)",
		"脚本库里还没有可用的脚本":     "The script library has no runbooks yet",
		"继续":               "Continue",
		"立刻停":              "Stop at once",
		"运行中 %d/%d…":       "Running %d/%d…",
		"重试失败的":            "Retry failed",
		"摘要":               "Summary",
		"错误码":              "Error code",
		"（无输出）":            "(no output)",
		"运行输出 · ":          "Run output · ",
		"%d 台：%d 成功，%d 失败": "%d hosts: %d ok, %d failed",
		"导出结果 JSON":        "Export results JSON",
		"导出结果 CSV":         "Export results CSV",
		"导出运行结果":           "Export run results",
		"还没有可导出的运行结果":      "No run results to export yet",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
