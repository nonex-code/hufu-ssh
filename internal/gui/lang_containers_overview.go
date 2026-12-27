package gui

// English strings of the 概览 tab (containers_overview.go). New text lives here
// instead of lang.go, per the domain file split the other panels follow. An
// entry never replaces one that is already there: a shared word like 读取中…
// keeps the translation the rest of the window uses.
func init() {
	catalog := map[string]string{
		// Cards.
		"Docker 概览": "Docker overview",
		"集群概览":      "Cluster overview",
		"重读 Docker": "Read Docker again",
		"重读集群":      "Read the cluster again",
		"这一版 docker / podman 的输出没有解析到字段": "This docker / podman printed no field this view reads",

		// The daemon card: `docker info`.
		"服务端版本":       "Server version",
		"存储驱动":        "Storage driver",
		"容器状态":        "Container states",
		"运行":          "running",
		"暂停":          "paused",
		"停止":          "stopped",
		"总内存":         "Total memory",
		"操作系统":        "Operating system",
		"磁盘占用":        "Disk usage",
		"磁盘占用没有读到：%s": "Disk usage was not read: %s",
		"本地存储卷":       "Local volumes",
		"构建缓存":        "Build cache",

		// The disk usage table's columns.
		"类型":  "Type",
		"总数":  "Total",
		"活动":  "Active",
		"大小":  "Size",
		"可回收": "Reclaimable",

		// The cluster card.
		"集群":                    "Cluster",
		"可达":                    "reachable",
		"cluster-info 没有报出控制平面": "cluster-info named no control plane",
		"节点":                    "Nodes",
		"%d 个节点":                "%d nodes",
		"节点版本":                  "Node versions",
		"%d 个 Pod":              "%d pods",
		"命名空间 %d 个":             "%d namespaces",
		"Pod 状态":                "Pod states",
		"其它状态":                  "Other states",
		"%d 个":                  "%d",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
