package gui

// English text of the 脚本库 window and the custom-pack editor: the labels,
// sentences and error messages of the library that used to be the 场景 page
// (ops_view.go and ops.go). Like lang_ops_bench.go, an entry never replaces
// one that is already in enCatalog — the shared words (全部 / 编辑 / 删除 /
// 取消 / 收起 / 标签 / 检查项 / 原始 JSON / 校验并保存 …) keep the
// translations the rest of the window already uses.
func init() {
	catalog := map[string]string{
		// Categories, description fallbacks, cards.
		"合规":  "Compliance",
		"漏洞":  "Vulnerability",
		"加固":  "Hardening",
		"脚本库": "Script library",
		"只维护脚本：执行在会话的「脚本」页":       "Maintenance only: run scripts from the Scripts pane of a session",
		"点开看这个脚本的完整定义":            "Open the full definition of this script",
		"检查 sshd 端口与监听端口是否被防火墙放行": "Checks that sshd's port and the listening ports are allowed by the firewall",
		"上次运行：%s":        "Last run: %s",
		"上次运行：%s · %s":   "Last run: %s · %s",
		"完成（试运行）":        "Done (dry run)",
		"未通过（试运行）":       "Not passed (dry run)",
		"策略包，共 %d 条检查":   "Policy pack with %d checks",
		"配置档，合跑 %d 个策略包": "Profile running %d packs together",
		"处置流程，共 %d 步":    "Runbook with %d steps",
		"%d 条检查":         "%d checks",
		"%d 个策略包":        "%d packs",
		"换一个分类，或清空搜索再试。": "Pick another category or clear the search.",

		// Detail panel.
		"适用系统：%s":            "Applies to OS: %s",
		"依赖：%s":              "Requires: %s",
		"级别":                 "Severity",
		"包含的策略包":             "Included packs",
		"打不开这个策略包：%s":        "Cannot open this policy pack: %s",
		"打不开这个配置档：%s":        "Cannot open this profile: %s",
		"导出 JSON":            "Export JSON",
		"导入 JSON":            "Import JSON",
		"已导出脚本 JSON：":        "Script JSON exported: ",
		"已导入脚本 %s：%s":        "Imported script %s: %s",
		"先展开一个脚本":            "Expand a script first",
		"先展开一个策略包":           "Expand a policy pack first",
		"先展开一个处置流程（Runbook）": "Expand a runbook first",
		"先把要导入的 JSON 粘贴进来":   "Paste the JSON to import first",
		"粘贴一份脚本（runbook 或策略包）的 JSON；校验通过后保存到 ~/.hufu-ssh 的用户目录。": "Paste one script's JSON (a runbook or a policy pack); once validated it is saved into the user directory under ~/.hufu-ssh.",
		"校验并导入": "Validate and import",

		// Custom packs.
		"新建自定义策略包":               "New custom policy pack",
		"新自定义策略包":                "New custom policy pack",
		"复制为自定义策略包":              "Copy as custom pack",
		"编辑自定义策略包":               "Edit custom policy pack",
		"发行版是 ubuntu":            "The distribution is ubuntu",
		"已保存自定义策略包 %s：%s":        "Saved custom policy pack %s: %s",
		"已删除自定义策略包 %s":           "Deleted custom policy pack %s",
		"确认删除自定义策略包 %s？删除后不能恢复。": "Delete the custom policy pack %s? This cannot be undone.",
		"写一份策略包（schema %d）：每条检查是 path、all 或 any 加 op / value；保存前会先校验。": "Write a policy pack (schema %d): every check is path, all or any plus op / value; it is validated before saving.",
		"保存到 ~/.hufu-ssh/policies/<id>.json；内置策略包和仓库里的文件不会被改动。":        "Saved to ~/.hufu-ssh/policies/<id>.json; built-in packs and files in the repository are never changed.",
		"只能编辑或删除用户目录（~/.hufu-ssh/policies）里的自定义策略包":                    "Only custom policy packs in the user directory (~/.hufu-ssh/policies) can be edited or deleted",
		"只能删除用户目录（~/.hufu-ssh/policies）里的自定义策略包；内置策略包是只读的":             "Only custom policy packs in the user directory (~/.hufu-ssh/policies) can be deleted; built-in packs are read-only",

		// Pack validation and file errors (internal/checks keeps its English
		// messages; the library maps the known ones to Chinese, and here back).
		"策略包 id 不能为空": "The pack id is required",
		"策略包 id 不合法（不能包含斜杠、冒号或 ..）：%s":   "Invalid pack id (no slash, colon or ..): %s",
		"策略包没有检查项（checks 不能为空）":          "The pack has no checks (checks must not be empty)",
		"未知的分类（category）：%s":             "Unknown category: %s",
		"元数据不能包含 NUL 或换行：%s":             "Metadata must not contain NUL or a line break: %s",
		"元数据超长：%s":                       "Metadata is too long: %s",
		"标签或适用项太多：%s":                    "Too many tags or applies_to entries: %s",
		"标签或适用项不能为空：%s":                  "A tag or applies_to entry is empty: %s",
		"检查项 id 重复：%s":                   "Duplicate check id: %s",
		"有检查项缺少 id：%s":                   "A check has no id: %s",
		"每条检查只能填 path、all、any 其中一个：%s":   "Every check needs exactly one of path, all or any: %s",
		"未知的比较符（op）：%s":                  "Unknown operator (op): %s",
		"matches / not_matches 需要字符串：%s": "matches / not_matches needs a string pattern: %s",
		"找不到用户目录（~/.hufu-ssh/policies）":  "Cannot locate the user directory (~/.hufu-ssh/policies)",
		"这不是用户目录里的自定义策略包，不能删除：%s":        "Not a custom policy pack in the user directory, cannot delete: %s",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
