package gui

// The English text of the page tabs (pages.go) and of the windows a tab is
// torn out into (detached.go). The page titles themselves are the ones the
// menu row already uses, so they are already in the catalogue.
func init() {
	for zh, en := range map[string]string{
		"关闭窗口":  "Close window",
		"关闭页面 ": "Close page ",
		"单击切换到该页面；拖出窗口可拆成独立窗口": "Click for this page; drag the tab out into a window of its own",
	} {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
