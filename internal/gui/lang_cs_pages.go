package gui

// The English text of the server/client pages (serverpage.go, inbox.go,
// monitor_page.go), the server picker's menu (serverpicker.go) and of the
// capability gates (caps.go).
func init() {
	for zh, en := range map[string]string{
		// pages.go titles
		"资产":    "Assets",
		"审计":    "Audit",
		"审批收件箱": "Approval inbox",
		"监控":    "Monitoring",

		// caps.go
		"缺少权能": "Missing capability",
		"本设备未授予 audit 权能：审计与对话记录读不了。":   "This device is not granted the audit capability: the audit log and the transcripts cannot be read.",
		"本设备未授予 approve 权能：不能作答审批。":     "This device is not granted the approve capability: approvals cannot be answered.",
		"本设备未授予 exec 权能：不能改动服务端的脚本与策略。": "This device is not granted the exec capability: the server's scripts and policies cannot be changed.",
		"权能未知（等服务端握手）":                  "Capabilities unknown (waiting for the server handshake)",
		"本设备权能：":                        "Capabilities: ",

		// serverpage.go
		"这台窗口连接的 hufu-ssh 服务端；切换会换掉页面与标签的数据": "The hufu-ssh server this window is connected to; switching changes the data of the pages and tabs",
		"在这里展开配对表单": "Unfold the pairing form right here",
		"这台窗口还没有服务端：点上面的「使用本机内嵌」，或「添加服务端…」配对一台。": "This window has no server yet: pick 使用本机内嵌 above, or pair one with 添加服务端…",
		"当前":      "Current",
		"服务端 ID":  "Server ID",
		"设备":      "Device",
		"配对时间":    "Paired at",
		"待审批":     "Waiting approvals",
		"未记录":     "Not recorded",
		"%d 待审批":  "%d waiting",
		"类型":      "Kind",
		"设为当前服务端": "Make this the current server",
		"页面与标签随当前服务端切换": "Pages and tabs switch with the current server",
		"TLS 远端": "Remote (TLS)",
		"确认解除配对": "Confirm unpairing",
		"解除配对":   "Unpair",
		"保留这条配对": "Keep this pairing",
		"从 servers.json 删掉这条配对；这台设备不再连它": "Drop this pairing from servers.json; this device stops connecting to it",
		"把这台服务端从列表里删掉（会再问一次）":            "Remove this server from the list (it asks once more)",
		"已解除配对：":              "Unpaired: ",
		"配对链接（hufu-pair://…）": "Pairing URL (hufu-pair://…)",
		"设备名（可空）":             "Device name (optional)",
		"配对":                  "Pair",
		"用配对链接配上这台服务端：写好 device.key 与 servers.json 后切过去": "Pair this server from the URL: writes device.key and servers.json, then switches to it",
		"收起配对表单":       "Fold the pairing form away",
		"先粘贴服务端给的配对链接": "Paste the pairing URL the server gave you first",
		"正在配对…":        "Pairing…",
		"已配对并切换到 ":     "Paired and switched to ",

		// serverpicker.go
		"管理服务端…":                   "Manage servers…",
		"连接：%s · 主机 %d 台 · 待审批 %d": "Connection: %s · %d hosts · %d approvals waiting",

		// inbox.go
		"审批收件箱 · %d":        "Approval inbox · %d",
		"服务端的审批都在这里：谁先答谁生效": "The server's approvals all land here: the first answer wins",
		"没有等待回答的审批。":        "No approval is waiting for an answer.",
		"%ds 后超时":           "times out in %ds",
		"为什么需要审批":           "Why it needs approval",
		"批准":                "Allow",
		"允许这一次操作":           "Allow this one action",
		"拒绝":                "Deny",
		"拒绝这一次操作":           "Deny this one action",
		"只做预检":              "Dry run only",
		"先跑一次只读预检":          "Run a read-only pre-check first",
		"只做预检要服务端支持 dry-run（尚未接入）；现在只能用「批准」或「拒绝」作答。": "A dry run needs server-side support (not wired yet); for now answer with Allow or Deny.",
		"命令行":  "Command line",
		"窗口":   "Window",
		"未知来源": "Unknown source",

		// monitor_page.go
		"单机详情在会话的「详情」面板": "Per-host detail lives in the session's Details pane",
		"跨主机采样要服务端的常驻采集（尚未接入）：下表是这台服务端的主机，数值留空。": "Cross-host samples need the server's resident collector (not wired yet): the hosts of this server are listed below, with the numbers left empty.",
		"这台服务端还没有主机。": "This server has no hosts yet.",
		"主机":          "Host",
		"状态":          "State",
		"未采集":         "Not sampled",
		"页面":          "Pages",
		"服务端主密码":      "Server master passphrase",
		"确认解锁":        "Unlock",
		"把主密码送到服务端解锁 vault": "Send the passphrase to the server to unlock its vault",
		"不发解锁请求":            "Send no unlock request",
		"口令为空":              "the passphrase is empty",
		"与服务端的事件流已断开":       "The event stream to the server has ended",
		"这页的数据仍来自本机 daemon（远程服务端的数据接口尚未接入）": "This page still reads the local daemon (the remote data API is not wired yet)",
		"本设备未授予 audit 权能：审计记录读不了。":          "This device is not granted the audit capability: the audit trail cannot be read.",
		"发起审批的服务端已不在窗口里":                    "The server that asked is no longer in the window",
		"已被 ":          "Answered by ",
		"在服务端解锁":       "Unlock on the server",
		"在服务端解开 vault": "Unlock the vault on the server",
		"解锁没有送到服务端：":   "The unlock did not reach the server: ",
		"锁库没有送到服务端：":   "The vault lock did not reach the server: ",
		"锁定服务端 vault":  "Lock the server's vault",
		"丢掉服务端的 vault 密钥；进程与监听不退": "Drop the server's vault key; the process and its listener stay up",
		"重连":         "Reconnect",
		"重新连接这台服务端":  "Dial this server again",
		"作答没有送到服务端：": "The answer did not reach the server: ",
		"服务端列表读取失败":  "Could not read the server list",
	} {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
