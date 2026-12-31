package gui

// English strings of the tab rows on the shortcuts page (shortcuts.go:
// shortcutGroups) that say what the tab keys reach: Ctrl+Tab walks the whole
// strip, page tabs included, while Ctrl+Alt+N counts session tabs only. A new
// file rather than lang_en.go, per the domain split the other panels follow
// (lang_ops.go, lang_anchor_*.go); an entry never replaces one already there.
func init() {
	catalog := map[string]string{
		"下一个标签（含页面）":   "Next tab (pages included)",
		"上一个标签（含页面）":   "Previous tab (pages included)",
		"切换到第 N 个会话标签": "Switch to session tab N",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
