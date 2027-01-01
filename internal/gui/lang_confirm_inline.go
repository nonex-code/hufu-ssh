package gui

// English strings of the inline confirmation strips (#513): the wording of the
// destructive actions that used to pop a window — deleting a connection, a
// conversation, a file pane's selection. An entry never replaces one already
// in the catalogue.
func init() {
	catalog := map[string]string{
		"认证、提权口令和隧道配置会一起消失，不能撤销；正在运行的会话不会被断开。": "Its authentication, elevation secret and tunnels go with it and it cannot be undone; running sessions stay connected.",
		"删除会话「%s」":          "Delete the conversation \"%s\"",
		"删除选中的 %d 个会话":      "Delete the %d selected conversations",
		"目录会连同内容一起删除，不能撤销。": "A folder goes with everything inside it, and this cannot be undone.",
		"确认解散":              "Dissolve it",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
