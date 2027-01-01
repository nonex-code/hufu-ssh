package gui

// English strings the row expansion added to the 服务 sub view of the 系统 pane
// (system_services.go): the hover text of a unit's row and the tooltips of the
// two on-demand buttons in the panel under it. The catalogue follows the domain
// split of the other lang_system_*.go files: an entry never replaces one that is
// already there, so 日志 (Logs), 查看详情 (Details) and · 点击展开操作和详情 keep
// the translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// The 查看详情 button of an open row's panel: the `systemctl show`
		// summary opens right under the row instead of at the bottom of the
		// page.
		"查看这个 unit 的详情": "Show this unit's details",
		// The 日志 button of the same panel: the journal opens under the row.
		"查看这个 unit 的最近日志": "Show this unit's recent journal",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
