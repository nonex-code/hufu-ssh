package gui

// English strings of the server manager window (servers.go, servers_ui.go).
// They live in their own file, like the other panels' lang_*.go: an entry never
// replaces one that is already in enCatalog, so a shared word (取消, 清空筛选,
// 已连接, 连接 …) keeps the translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// Header and filter row.
		"筛选中":   "Filtered",
		"搜索服务器": "Search servers",
		"搜索别名 / 地址 / 分组；回车连接唯一匹配": "Search alias / address / group; Enter connects the only match",
		"清空关键词、标签与分组过滤":           "Clear the keyword, tag and group filters",
		"添加一台服务器":                 "Add a server",
		"添加第一台服务器":                "Add the first server",
		"关闭提示":                    "Dismiss message",

		// Row badges and notes.
		"收藏":    "Favorite",
		"已折叠":   "Collapsed",
		"上次连接 ": "Last connected ",
		"运维 ":   "Operations ",
		"运维…":   "Operations…",

		// Selection row.
		"对已选的服务器批量执行命令": "Run a command on the selected servers",
		"对已选的服务器批量传输文件": "Transfer files to the selected servers",

		// Empty states.
		"还没有服务器。": "No servers yet.",
		"点右上角的「添加服务器」添加一台，或先「新建分组」再往里填。": "Use “Add server” in the top right, or create a group first and fill it.",
		"换个关键词，或清空筛选查看全部。":               "Try another keyword, or clear the filters to see everything.",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
