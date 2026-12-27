package gui

// English strings of the 网络 / 存储卷 / 配置 tabs (containers_netvolcfg.go). Own
// file per domain, the way lang_ops.go and the other panels do it. An entry
// never replaces one that is already there: 名称 / 操作 / 删除 / 创建 / 读取中… /
// 网络 / 存储卷 / 配置 / 挂载点 already have their translation, and a shared word
// keeps the one the rest of the window uses.
func init() {
	catalog := map[string]string{
		// A runtime that cannot offer the resource at all.
		"这台主机上没有 docker / podman：无法管理网络":      "No docker / podman on this host: networks cannot be managed",
		"这台主机上没有 docker / podman：无法管理存储卷":     "No docker / podman on this host: volumes cannot be managed",
		"这台主机上没有 docker / podman：无法管理配置":      "No docker / podman on this host: configs cannot be managed",
		"在目标主机上安装 docker / podman 后点右上『重新探测』": "Install docker / podman on the target host, then press Re-detect (top right)",

		// Read states. The list titles are their own words: the tab label
		// already says 网络 / 存储卷 / 配置, so a card title repeating it would
		// put two identical labels on screen.
		"网络列表":  "Networks",
		"存储卷列表": "Volumes",
		"配置列表":  "Configs",
		"没有网络":  "No networks",
		"没有存储卷": "No volumes",
		"没有配置":  "No configs",
		"点右上『刷新』重新读取；列表来自 docker network ls / podman network ls": "Press Refresh (top right) to read again; the list comes from docker network ls / podman network ls",
		"点右上『刷新』重新读取；列表来自 docker volume ls / podman volume ls":   "Press Refresh (top right) to read again; the list comes from docker volume ls / podman volume ls",
		"点右上『刷新』重新读取；列表来自 docker config ls（需要 swarm manager）":    "Press Refresh (top right) to read again; the list comes from docker config ls (swarm manager required)",

		// 网络.
		"新建网络": "New network",
		"驱动":   "Driver",
		"子网":   "Subnet",
		"驱动留空按运行时默认（docker 是 bridge）；子网留空由运行时挑网段": "Leave the driver empty for the runtime default (bridge on docker); leave the subnet empty and the runtime picks one",

		// 存储卷.
		"新建存储卷":              "New volume",
		"清理未使用":              "Prune unused",
		"作用域":                "Scope",
		"创建于":                "Created",
		"卷详情 · ":             "Volume details · ",
		" · 点击查看 inspect 摘要": " · click for the inspect summary",
		"删除所有没有被容器使用的存储卷，确认条会先给出命令":   "Delete every volume no container uses; the confirmation strip shows the command first",
		"清理删除所有没有被容器使用的存储卷；数据卷不会自动备份": "Prune deletes every volume no container uses; volumes are not backed up automatically",
		"删除这个存储卷（正在被使用的会被运行时拒绝）":      "Delete this volume (the runtime refuses one that is in use)",

		// 配置 (docker swarm).
		"新建配置":   "New config",
		"主机上的文件": "File on the host",
		"内容是主机上这个文件的内容：本程序只传路径，不读文件；只在 swarm manager 上可用":       "The content is that file's content on the host: this app only passes the path, it never reads the file; swarm manager only",
		"podman 没有 config 命令：配置是 docker swarm 的资源，需要 docker 后端": "podman has no config command: configs belong to docker swarm, which needs the docker backend",
		"这台主机没有启用 swarm manager：docker config 只在 swarm 里有意义":    "This host is not a swarm manager: docker config is only meaningful inside a swarm",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
