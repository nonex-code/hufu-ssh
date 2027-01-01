package gui

// English strings of the 脚本库 window's two-column layout: the hint the
// right column shows while no script is selected. New text lives here instead
// of lang_ops.go: an entry never replaces one that is already there, so the
// words the library already uses (查看完整定义, 复制为自定义, 编辑, 删除 …) keep
// their translations.
func init() {
	catalog := map[string]string{
		// The right column's empty state.
		"还没有选中脚本": "No script selected",
		"点列表里的一个脚本，这里显示它的完整定义、操作和编辑器。": "Click a script in the list: its full definition, actions and editors show here.",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
