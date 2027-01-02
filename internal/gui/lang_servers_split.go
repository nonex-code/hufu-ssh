package gui

// English strings of the server manager's two-column window (servers.go): the
// right column's hint, the two labels the host pane adds beside the ones the
// rest of the window already has (地址, 用户, 认证, 分组, 标签, 备注, 收藏, 转发),
// and the temporary-connection badge. New text lives here instead of
// lang_en.go: an entry never replaces one that is already there.
func init() {
	catalog := map[string]string{
		// The right column with nothing selected.
		"左边选一台服务器，这里显示它的详情和操作": "Pick a server on the left: its details and actions show here",
		// The host pane.
		"最近连接":    "Last connection",
		"临时":      "Temporary",
		"%d 条：%s": "%d: %s",
		// The wide list's host row: its accessible name says what it is.
		"服务器 ": "Server ",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
