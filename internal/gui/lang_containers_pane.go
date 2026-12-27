package gui

// English strings of the container pane's own frame (containers.go): the list
// card's title and summary, the state of a write that is in flight, and the
// words the row and column changes added. Own file like the other container
// domains (lang_containers_images.go, lang_containers_ops.go, ...), and an entry
// never replaces one that is already in enCatalog: 容器, 筛选, 读取中… and the
// rest keep the wording the whole window already uses.
func init() {
	catalog := map[string]string{
		// The list card's head, beside the table (容器 / 存储卷 / 配置 cards
		// carry their own title the same way).
		"容器列表":              "Container list",
		"共 %d 个 · 运行中 %d 个": "%d in total · %d running",

		// A confirmed write is on its way to the host: the page header says so
		// instead of 读取中…, which is what a read of the list is.
		"执行中…": "Applying…",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
