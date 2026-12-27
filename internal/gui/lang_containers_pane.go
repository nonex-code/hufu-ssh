package gui

// English strings of the container pane's own frame (containers.go): the list
// card's title and the one line summary beside it. Own file like the other
// container domains (lang_containers_images.go, lang_containers_ops.go, ...),
// and an entry never replaces one that is already in enCatalog: 容器, 筛选,
// 读取中… and the rest keep the wording the whole window already uses.
//
// 执行中…, which the page header shows while a confirmed write runs, is not
// listed here: lang_hosts.go already ships it ("Running…"), and an entry that
// the init() below would skip is a dead one.
func init() {
	catalog := map[string]string{
		// The list card's head, beside the table (容器 / 存储卷 / 配置 cards
		// carry their own title the same way).
		"容器列表":              "Container list",
		"共 %d 个 · 运行中 %d 个": "%d in total · %d running",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
