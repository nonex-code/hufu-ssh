package gui

// English for the Compose tab's create form (containers_compose_create.go).
// It is an init() rather than a block in enCatalog so each feature file owns
// its own words, the way lang_ops.go does. An entry never replaces one that is
// already there: a shared word keeps the translation the rest of the window
// uses.
func init() {
	catalog := map[string]string{
		// The bar and its toggle.
		"新建编排": "New compose project",
		"新建项目": "New project",
		"收起":   "Collapse",
		"写一份 compose 文件到主机目录：写入与启动在同一条命令里，确认条确认后才改主机": "Writes one compose file into a host directory: the write and the up are one command, and nothing changes on the host before the strip is confirmed",

		// The form.
		"项目名":           "Project name",
		"小写字母、数字、- 和 _": "lower case letters, digits, '-' and '_'",
		"主机目录":          "Host directory",
		"主机上已存在的目录，例如 /srv/app": "a directory that already exists on the host, e.g. /srv/app",
		"compose 文件内容":          "Compose file content",
		"%d / %d 字节":            "%d / %d bytes",
		"保存并启动":                 "Save and start",
		"只保存不启动":                "Save only",

		// The plan and its button.
		"写入 %s：%s":            "Write %s: %s",
		"%s（共 %d 行 / %d 字节）":  "%s (%d lines / %d bytes)",
		"（还没有内容）":             "(no content yet)",
		"只保存：不执行 up，写完刷新项目列表": "Save only: no up is run, the project list is refreshed once the file is written",
		"启动：%s":               "Start: %s",
		"写入":                  "Write",
		"先在确认条里确认，确认后才写文件并启动":                       "Confirm in the strip first; the file is written and started only after that",
		"确认条里显示目标路径与 up 命令；内容以 base64 出现在命令里，不展开原文": "The strip shows the target path and the up command; the content travels as base64 in the command and is not laid out here",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
