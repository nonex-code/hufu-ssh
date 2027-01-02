package gui

// The English text of the page tabs (pages.go), of the windows a tab is torn
// out into (detached.go), and of the AI Copilot page's own controls (the dock
// switch and the empty state, aipanel.go). The page titles themselves are the
// ones the menu row already uses, so they are already in the catalogue.
func init() {
	for zh, en := range map[string]string{
		"关闭窗口":  "Close window",
		"关闭页面 ": "Close page ",
		"单击切换到该页面；拖出窗口可拆成独立窗口": "Click for this page; drag the tab out into a window of its own",
		"作为标签页打开":  "Open as a tab",
		"停靠为侧栏":    "Dock as sidebar",
		"取消侧栏":     "Undock sidebar",
		"打开 AI 设置": "Open AI settings",
		// The tab split (split.go).
		"切换这一格的标签": "Switch the tab of this pane",
		"分屏格":      "Pane",
		"新建标签页":    "New tab page",
		"关闭 ":      "Close ",
		// The crash record (crash.go).
		"界面绘制出错（已记入崩溃日志）":                              "This view failed to draw (recorded in the crash log)",
		"程序仍在运行；重新打开窗口或重启后若仍出现，请把上面的 crash.log 发给开发者。": "The app is still running; if it keeps happening, send the crash.log above to the developers.",
		"上次异常退出（": "The last run ended with a crash (",
		"），详情见 ":  "), details in ",
	} {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
