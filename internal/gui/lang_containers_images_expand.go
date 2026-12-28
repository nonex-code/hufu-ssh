package gui

// English strings of the open-row panels in the 镜像 tab and the 网络 / 存储卷 /
// 配置 tabs: the strings the row expansion added (containers_images.go,
// containers_netvolcfg.go). The catalogue follows the domain split of the other
// lang_containers_*.go files: an entry never replaces one that is already
// there.
func init() {
	catalog := map[string]string{
		// The volume row's hover text: the row itself is the click target now.
		" · 点击展开操作和详情": " · click for its actions and details",
		// The volume panel's 详情 button: the inspect summary shows inside the
		// open row's panel.
		"查看这个存储卷的 inspect 摘要": "Show this volume's inspect summary",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
