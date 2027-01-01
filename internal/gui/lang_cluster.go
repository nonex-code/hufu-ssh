package gui

// English strings of the 集群 window (cluster.go). Keys that already have an
// entry elsewhere in the catalogue are reused as they are (主机, 状态, 刷新, 集群,
// 正常, 警告, 错误, 读取中…, 导出 JSON, 导出 CSV, 导出失败：, 已导出到 ), so only the
// strings this window adds live here. The catalogue follows the domain split of
// the other lang_*.go files: an entry never replaces one that is already there.
func init() {
	catalog := map[string]string{
		// The window header.
		"成员来自配置的 clusters；点一个集群看它的监控矩阵": "Members come from the clusters in the config; pick a cluster to see its monitor matrix",
		"上次刷新 ":  "Last read ",
		"导出集群监控": "Export cluster monitor",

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
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
