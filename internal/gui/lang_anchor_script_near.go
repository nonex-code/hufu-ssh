package gui

// English strings of the 脚本 pane's nearby presentation: the remediation panel
// that opens under its own finding row (script_view.go). An entry never
// replaces one already in the catalogue.
func init() {
	catalog := map[string]string{
		"这个发现项没有可执行的整改动作": "This finding has no remediation that can run",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
