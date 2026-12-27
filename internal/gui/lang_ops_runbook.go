package gui

// English strings of the runbook editor and of the full runbook definition in
// the 整改 page. New text lives here instead of lang_en.go / lang_ops.go: an
// entry never replaces one that is already there, so the shared words
// (保存 / 删除 / 取消 / 编辑 / 内置 / 备份 / 回滚 …) keep the translations the
// rest of the window already uses.
func init() {
	catalog := map[string]string{
		// Source markers.
		"自定义":    "Custom",
		"工作区":    "Workspace",
		"内置·只读":  "Built in · read-only",
		"工作区·只读": "Workspace directory · read-only",
		"（自定义）":  " (custom)",
		"新自定义流程": "New custom runbook",

		// Editor.
		"新建自定义流程":        "New custom runbook",
		"复制为自定义":         "Copy as custom",
		"复制为自定义流程":       "Copy as custom runbook",
		"编辑自定义流程":        "Edit custom runbook",
		"关闭编辑器":          "Close editor",
		"校验并保存":          "Validate and save",
		"确认删除":           "Confirm delete",
		"已保存自定义流程 %s：%s": "Saved custom runbook %s: %s",
		"已删除自定义流程 %s":    "Deleted custom runbook %s",
		"保存失败：%s":        "Save failed: %s",
		"删除失败：%s":        "Delete failed: %s",
		"JSON 解析失败：%s":   "Invalid JSON: %s",
		"自定义流程保存在 ~/.hufu-ssh/runbooks，内置流程只读。":                        "Custom runbooks live in ~/.hufu-ssh/runbooks; built-in runbooks are read-only.",
		"写一份 runbook（schema %d）：每一步只能是 safe、check 或 facts 之一；保存前会先校验。": "Write a runbook (schema %d): every step is one of safe, check or facts; it is validated before saving.",
		"保存到 ~/.hufu-ssh/runbooks/<id>.json；内置流程和仓库里的流程不会被改动。":         "Saved to ~/.hufu-ssh/runbooks/<id>.json; built-in runbooks and files in the repository are never changed.",
		"确认删除自定义流程 %s？删除后不能恢复。":                                        "Delete the custom runbook %s? This cannot be undone.",
		"只能编辑或删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程":                     "Only custom runbooks in the user directory (~/.hufu-ssh/runbooks) can be edited or deleted",
		"只能删除用户目录（~/.hufu-ssh/runbooks）里的自定义流程；内置流程是只读的":               "Only custom runbooks in the user directory (~/.hufu-ssh/runbooks) can be deleted; built-in runbooks are read-only",

		// Validation errors (internal/runbook keeps its English messages).
		"流程 id 不能为空": "The runbook id is required",
		"流程 id 不合法（不能包含斜杠、冒号或 ..）：%s":               "Invalid runbook id (no slash, colon or ..): %s",
		"流程没有步骤（steps 不能为空）":                        "The runbook has no steps (steps must not be empty)",
		"schema 版本比当前程序新：%s":                        "The schema is newer than this build: %s",
		"on_failure 只能是 stop 或 rollback：%s":         "on_failure must be stop or rollback: %s",
		"暂不支持 exec 步骤（只允许 safe / check / facts）：%s": "exec steps are not supported (only safe / check / facts): %s",
		"暂不支持 skip_if：%s":                           "skip_if is not supported: %s",
		"每一步只能填 safe、check、facts 其中一个：%s":           "Every step needs exactly one of safe, check or facts: %s",
		"未知的安全动作（safe）工具：%s":                        "Unknown safe tool: %s",
		"args 里不能写 host（主机由运行时的选择决定）：%s":            "args must not name a host (the host is the run's selection): %s",
		"args 必须是 JSON 对象：%s":                       "args must be a JSON object: %s",
		"未知的检查包（check）：%s":                          "Unknown check pack: %s",
		"facts 的段名不能为空：%s":                          "facts sections must not be empty: %s",
		"找不到用户目录（~/.hufu-ssh/runbooks）":             "Cannot locate the user directory (~/.hufu-ssh/runbooks)",
		"这不是用户目录里的自定义流程，不能删除：%s":                    "Not a custom runbook in the user directory, cannot delete: %s",

		// Full definition.
		"查看完整定义":                "View full definition",
		"收起完整定义":                "Hide full definition",
		"参数（args）":              "Arguments (args)",
		"没有参数":                  "No arguments",
		"试运行会执行的脚本":             "Script the dry run executes",
		"真实运行会执行的脚本":            "Script the real run executes",
		"参数还不完整，生成不了计划：%s":      "The arguments are incomplete, no plan can be built: %s",
		"检查包打不开：%s":             "The check pack cannot be opened: %s",
		"检查包":                   "Check pack",
		"采集段":                   "Facts sections",
		"采集命令":                  "Collect command",
		"一次往返采集全部段":             "one round trip collects every section",
		"失败处理（on_failure）":      "On failure (on_failure)",
		"原始 JSON":               "Raw JSON",
		"stop（默认：失败即停）":         "stop (default: stop on failure)",
		"stop（失败即停）":            "stop (stop on failure)",
		"rollback（失败时回滚已执行的步骤）": "rollback (undo the steps that already ran)",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
