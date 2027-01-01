package gui

// English strings of the container list's row expansion (containers.go): the
// table lists entries only, a click opens the row's actions and its log under
// it. Own file (per #132), and an entry never replaces one already in
// enCatalog: 日志, 日志 · , 没有日志, 读取中…, 查看最近日志 and the exec note keep
// the wording the rest of the window already uses.
func init() {
	catalog := map[string]string{
		// The chevron column at the end of every row.
		"点击展开操作": "Click to show its actions",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
