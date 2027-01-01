package gui

// English strings of the 防火墙 sub view of the 系统 pane (system_firewall.go).
// Same rule as lang_ops.go: an entry never replaces one that is already in
// enCatalog, so a shared word keeps the translation the rest of the window
// uses. 「防火墙」 itself is already in lang_ops.go and is not repeated here.
func init() {
	catalog := map[string]string{
		// Probe and the installed backend list.
		"当前生效的：": "In force: ",
		"防火墙工具":  "Firewall tools",
		"未发现":    "none found",
		"还没有探测这台主机的防火墙": "This host's firewall has not been probed yet",
		"点右上『刷新』跑一次只读探测：看本机装了哪些防火墙工具、哪个在生效。": "Press Refresh at the top right to run one read-only probe: which firewall tools this host has and which one is in force.",
		"没有发现正在生效的防火墙": "No firewall is in force",
		"工具已安装但未运行、无权限读取，或本机没有可识别的防火墙工具；可点上面已安装的后端查看它的规则。":   "The tool is installed but not running, cannot be read for lack of permission, or no known firewall tool was found; pick an installed backend above to view its rules.",
		"本机没有 firewalld / ufw / nftables / iptables 中的任何一个。": "This host has none of firewalld, ufw, nftables or iptables.",
		"在跑":   "in force",
		"无权限":  "no permission",
		"读取失败": "read failed",

		// The rules card.
		"%s 规则":  "%s rules",
		"读取于 %s": "read at %s",
		"未按结构解析，以下为命令原始输出：": "Not parsed into a structure; the command's raw output follows:",
		"区域 %s（%s）":        "Zone %s (%s)",
		"目标：%s":            "Target: %s",
		"状态：%s":            "Status: %s",
		"生效":               "active",
		"未生效":              "inactive",
		"接口":               "Interfaces",
		"富规则":              "Rich rules",
		"默认策略：入 %s / 出 %s": "Default policy: in %s / out %s",
		"没有规则":             "No rules",
		"编号":               "No.",
		"动作":               "Action",
		"来源":               "Source",

		// The write form (firewalld / ufw).
		"修改端口规则":                     "Change a port rule",
		"打开端口":                       "Open port",
		"关闭端口":                       "Close port",
		"端口或范围":                      "Port or range",
		"防火墙端口或范围":                   "Firewall port or range",
		"例如 8080 或 8000-8010":        "e.g. 8080 or 8000-8010",
		"协议":                         "Protocol",
		"生效方式":                       "Apply as",
		"永久（--permanent + --reload）": "Permanent (--permanent + --reload)",
		"临时（立即生效，重启丢失）":              "Runtime (takes effect now, lost on reboot)",
		"生成计划":                       "Generate plan",
		"先生成计划、看准确命令，确认后才会改主机。": "Plan first to see the exact command; nothing changes on the host until you confirm.",
		// 将执行：%s lives here only: the 服务 sub view shows the same strip and
		// reuses this entry instead of defining a second one.
		"将执行：%s":  "Will run: %s",
		"修改防火墙规则": "Change firewall rules",
		"确认条在页面底部：点「确认」才会改主机。":           "The confirmation strip is at the bottom of the page: nothing changes on the host until you confirm.",
		"参数已改，请重新生成计划":                   "The form changed; generate the plan again",
		"端口格式不对：%q":                      "Bad port format: %q",
		"端口超出范围（1-65535，或 a-b 且 a≤b）：%q": "Port out of range (1-65535, or a-b with a≤b): %q",
		"协议只能是 tcp/udp/sctp/dccp：%q":     "The protocol must be tcp/udp/sctp/dccp: %q",
		"无法生成计划：":                        "Cannot build the plan: ",

		// Read-only backends.
		"本版本不提供 %s 的直接写入（规则复杂，误写会断连）；启停防火墙服务请到『服务』页。": "This version does not write %s rules directly (the syntax is complex and a wrong rule cuts the connection); start or stop the firewall service in the Services sub view.",

		// The rules table: one row per rule, opened under itself.
		"原始规则（只读）":    "Raw rules (read-only)",
		"端口或目标":       "Port or target",
		"备注":          "Note",
		"任意":          "any",
		"（见原文）":       "(see the rule text)",
		"规则原文":        "Rule text",
		" · 点击展开规则原文": " · click to show the rule text",
		" · 只读：":      " · read-only: ",
		"删除这条规则":      "Delete this rule",
		"先生成删除这条规则的计划，确认后才会改主机": "Builds the delete plan first; nothing changes on the host until you confirm",
		"删除防火墙规则":                 "Delete a firewall rule",
		"删除计划已失效，请重新生成":           "The delete plan is no longer valid; build it again",
		"无法生成删除计划：":               "Cannot build the delete plan: ",
		"%s 不能在这里删除：本版本不改这个后端的规则": "%s rules cannot be deleted here: this version does not write that backend",
		"这条规则不能安全删除：%q 对不上可重建的字段": "This rule cannot be deleted safely: %q does not map to fields a command can be rebuilt from",
		"这个防火墙后端只读，本版本不改它的规则":     "This firewall backend is read-only: this version does not change its rules",
		"ufw 的转发（FWD）规则不在这里删除":    "A ufw forward (FWD) rule is not deleted here",
		"这条规则对不上可安全重建的字段，只展示原文":   "This rule does not map to fields a command can be rebuilt from; its text is shown only",
		"这条规则只读":                  "This rule is read-only",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
