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
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
