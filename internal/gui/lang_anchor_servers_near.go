package gui

// English strings of the server manager's row panels: the group's 解散分组 in
// the panel a group header opens (servers.go), and the forward list's row panel
// (forward.go). An entry never replaces one already in the catalogue.
func init() {
	catalog := map[string]string{
		"解散分组":   "Dissolve group",
		"停止这条转发": "Stop this forward",
		"这条转发来自这台主机的配置，不在这里停止": "This forward comes from the host's saved rules; it is not stopped here",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
