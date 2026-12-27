package gui

// English text of the embedded policy packs' own titles. A pack's title and a
// check's title come from the pack's JSON (Chinese), and the 运维 workbench
// shows them through tr(), so English needs an entry for each of them here.
// Only keys not already in enCatalog.
func init() {
	catalog := map[string]string{
		"端口与防火墙放行巡检": "Port and firewall allowance checks",
		"SSH 端口已由防火墙放行（sshd 已配置的端口在 nft/iptables/firewalld 规则中被接受）": "SSH port is allowed by the firewall (the ports sshd is configured for are accepted by the nft/iptables/firewalld rules)",
		"正在监听的端口均已由防火墙放行（没有监听了却未放行的端口）":                             "Listening ports are allowed by the firewall (no port is listening without being allowed)",
		"漏洞基线：已装包版本对照漏洞清单":                                          "Vulnerability baseline: installed packages against the CVE list",
		"按内置与导入的漏洞清单比对已安装包版本，只有能明确比较的“已装 < 修复版本”才判为命中，不可比或不可得时跳过":   "Compares installed package versions with the built-in and imported CVE list; only a version that clearly compares older than the fixed version counts as a hit, and an undecidable or unavailable host is skipped",
		"已安装的软件包未命中漏洞清单（已装版本严格低于清单中的修复版本即判为未修复）":                    "Installed packages do not match the CVE list (an installed version strictly older than the listed fixed version counts as unfixed)",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
