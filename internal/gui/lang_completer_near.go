package gui

// English strings of the 命令补全 page's in-place second confirmations: the
// abbreviation row and the 清空历史 row ask once more where they stand
// (completer_panel.go). An entry never replaces one already in the catalogue.
func init() {
	catalog := map[string]string{
		"确认删除？": "Delete this?",
		"确认清空？": "Clear this history?",
		"确认清空":  "Clear it",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
