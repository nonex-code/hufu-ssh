package gui

// The English text of the server/client window: the server picker
// (serverpicker.go), the connection status band and the state table
// (connstate.go, statusband.go), and the settings page's scope switch
// (settings_scope.go). The Chinese source strings live beside the code that
// draws them, as everywhere else in this package.
func init() {
	for zh, en := range map[string]string{
		// connstate.go — states, guidance, the page matrix.
		"未选服务端":    "No server",
		"已连接":      "Connected",
		"离线":       "Offline",
		"未认证":      "Not authenticated",
		"重连中":      "Reconnecting",
		"版本不匹配":    "Version mismatch",
		"vault 已锁": "Vault locked",
		"连接状态带":    "Connection status band",
		"还没有服务端":   "No server yet",
		"还没有服务端：单机使用可直接用本机内嵌，或添加一台远端服务端。": "No server yet: on this machine use the embedded server, or add a remote one.",
		"连不上这台服务端；页面显示的是上次的数据（只读）。":       "This server cannot be reached; the page shows the last data, read-only.",
		"这台设备还没有通过服务端认证：先配对，或检查设备是否被吊销。":  "This device has not been authenticated by the server: pair it first, or check whether it was revoked.",
		"正在重连服务端…": "Reconnecting to the server…",
		"客户端与服务端的协议版本不兼容；版本信息见服务端。":       "The client and server protocol versions do not match; the server has the version details.",
		"服务端的 vault 已锁：只能读状态，写操作要等服务端解锁。": "The server's vault is locked: state stays readable, writes wait for it to be unlocked.",
		"还没有服务端：先添加服务端，或直接用本机内嵌。":         "No server yet: add a server, or just use the embedded one.",
		"版本不匹配：不能作答审批。":                   "Version mismatch: approvals cannot be answered.",
		"服务端 vault 已锁：不能作答审批。":            "The server's vault is locked: approvals cannot be answered.",

		// serverpicker.go
		"切换服务端：": "Switch server: ",
		"本机内嵌":   "Embedded (this machine)",
		"添加服务端…": "Add a server…",

		// statusband.go
		"已连接 ":   "Connected ",
		"使用本机内嵌": "Use the embedded server",
		"用本机的内嵌服务端（零配置）": "Use the embedded server on this machine (zero configuration)",
		"在服务端页展开配对表单":    "Unfold the pairing form on the servers page",

		// settings_scope.go
		"本客户端": "This client",
		"本服务端": "This server",
		"随服务端走，同服务端的其他客户端也看到":       "Lives on the server; other clients of the same server see it",
		"只在这台机器上生效（gui.json）":       "Applies to this machine only (gui.json)",
		"在服务端选择器里用本机内嵌，或添加一台远端服务端。": "Use the embedded server in the server picker, or add a remote server.",
		"本机 IPC 端点":  "Local IPC endpoint",
		"本机连接：全部权能":  "Local connection: all capabilities",
		"未知（等服务端握手）": "Unknown (waiting for the server handshake)",
		"服务端":        "Server",
		"地址":         "Address",
		"连接状态":       "Connection state",
		"本设备权能":      "This device's capabilities",
		"这些设置存在服务端。": "These settings live on the server.",
		"下面这些设置保存在服务端 vault；保存走服务端的配置编辑（admin 权能，过审批门并记审计）。留空的密钥字段保持原值不动。": "These settings are stored in the server's vault; saving goes through the server's config edit (admin capability, approval gate and audit trail). A secret field left empty keeps its stored value.",
		"本设备未授予 admin 权能：服务端设置只读":                  "This device has not been granted the admin capability: server settings are read-only",
		"服务端未连接：服务端设置只读（连上后、本设备有 admin 权能时可在这里修改）": "The server is not connected: server settings are read-only (once connected, a device with the admin capability can edit them here)",
	} {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
