package gui

// English strings for the host asset and bulk-action surfaces.
func init() {
	en := map[string]string{
		"标签": "Tags",
		"备注": "Notes",
		"短备注，例如：对外网关，值班同事 A": "Short note, e.g. public gateway or on-call engineer",
		"标签过滤 env=prod":      "Tag filter env=prod",
		"分组过滤":               "Group filter",
		"全选标签":               "Select tagged",
		"全选分组":               "Select group",
		"全选分组 ":              "Select group ",
		"全选筛选结果":             "Select filtered",
		"清空选择":               "Clear selection",
		"选择 ":                "Select ",
		"已选 %d":              "%d selected",
		"批量执行":               "Bulk exec",
		"批量传输":               "Bulk transfer",
		"目标主机 · %d":          "Targets · %d",
		"执行中…":               "Running…",
		"执行前确认目标清单":          "Confirm the target list before running",
		"还没有选择主机：先勾选服务器，或按标签/分组全选。": "No hosts selected: tick servers, or select by tag/group first.",
		"本地路径":            "Local path",
		"远端目录":            "Remote directory",
		"并发上限":            "Concurrency",
		"失败策略":            "Failure policy",
		"失败即停（fail-fast）": "Stop after the first failure (fail-fast)",
		"开始执行":            "Start",
		"开始上传":            "Start upload",
		"结果矩阵":            "Result matrix",
		"主机":              "Host",
		"退出码":             "Exit",
		"耗时":              "Time",
		"输出摘要":            "Output",
		"成功":              "OK",
		"失败":              "Failed",
		"跳过":              "Skipped",
		"已取消":             "Cancelled",
		"命令不能为空。":         "The command is required.",
		"批量传输需要本地路径和远端目录。": "Bulk transfer needs a local path and a remote directory.",
	}
	for k, v := range en {
		enCatalog[k] = v
	}
}
