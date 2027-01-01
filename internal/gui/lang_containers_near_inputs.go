package gui

// English strings of the per-row inputs that moved into the open row's panel:
// the 导出路径 / 新标签 of the 镜像 tab (containers_images.go) and the 副本数 of
// the K8s tab (containers_k8s.go). An entry never replaces one already in the
// catalogue.
func init() {
	catalog := map[string]string{
		// 镜像 row: 导出 and 标签 type their target under the row itself.
		"在行下填写导出路径后点『确定』；文件留在主机，可用文件面板下载": "Type the path under this row and press OK; the file stays on the host and can be downloaded from the file panel",
		"在行下填写新标签后点『确定』":                  "Type the new tag under this row and press OK",
		"用这里的输入执行这一条动作":                   "Run this action with what is typed here",
		"收起输入框，不执行":                       "Fold the input back without running anything",
		// K8s row: 扩缩容 types the replica count under the row itself.
		"按这里的副本数扩缩容这一行": "Scale this row to the replica count typed here",
		"按这里的副本数执行扩缩容":  "Scale to the replica count typed here",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
