package gui

// English text of the 镜像 tab (containers_images.go). It follows the domain
// file split of the other panels (lang_ops.go, lang_health.go): a new string of
// this tab lives here, and an entry never replaces one that is already in the
// catalogue, so a shared word keeps the translation the rest of the window
// uses.
func init() {
	catalog := map[string]string{
		// The toolbar switch. 导入 is not listed: lang_containers_ops.go already
		// says "Import" for it, and an entry the init() below skips is a dead
		// one.
		"拉取": "Pull",
		"搜索": "Search",
		"构建": "Build",

		// The per image row actions. 删除 is not listed: lang_en.go already says
		// "Delete".
		"推送":   "Push",
		"更新":   "Update",
		"导出":   "Save",
		"拉取镜像": "Pull image",
		"开始拉取": "Pull now",
		"开始搜索": "Search now",
		"开始导入": "Import now",
		"开始构建": "Build now",

		// Pull form.
		"镜像引用": "Image reference",
		"例如 nginx:1.25 或 registry:5000/team/app:v2": "e.g. nginx:1.25 or registry:5000/team/app:v2",
		"先在下方的确认条显示完整命令":                            "The exact command is shown in the confirmation strip first",

		// Search form and results.
		"关键词":                       "Term",
		"例如 nginx 或 library/alpine": "e.g. nginx or library/alpine",
		"在镜像仓库里搜索（只读，不改主机）": "Search the registry (read-only, the host is left unchanged)",
		"清空结果":        "Clear results",
		"清空结果，回到本地镜像": "Clear the results and go back to the local images",
		"搜索中…":        "Searching…",
		"搜索结果":        "Search results",
		"%d 条":        "%d found",
		"没有搜到镜像":      "No image matched",
		"换个关键词再试":     "try another term",
		"搜索失败常见原因：主机连不上镜像仓库、运行时太旧不支持 --format、公司代理未配置": "A failed search is usually one of: the host cannot reach the registry, the runtime is too old for --format, or the proxy is not configured",
		"描述":     "Description",
		"星标":     "Stars",
		"官方":     "Official",
		"拉取这个镜像": "Pull this image",

		// Import form.
		"主机文件": "File on the host",
		"主机上已有的 tar，例如 /root/nginx.tar": "a tar already on the host, e.g. /root/nginx.tar",
		"load -i <主机文件>":                "load -i <file on the host>",
		"本地文件":                          "Local file",
		"本机的 tar 路径，先上传到主机":             "a tar on this machine; it is uploaded first",
		"主机目标":                          "Host target",
		"留空 = /tmp/<文件名>":               "empty = /tmp/<file name>",
		"上传并导入":                         "Upload and import",
		"先把本地文件上传到主机，再执行 load -i":       "Uploads the local file to the host, then runs load -i",
		"先上传：":                          "Upload first: ",
		"，然后执行：":                        ", then run: ",
		"上传中…":                          "Uploading…",
		"已上传 %d 字节到 %s":                 "Uploaded %d bytes to %s",
		"先填本地文件路径":                      "Fill in the local file path first",
		"没有找到本地文件：":                     "No such local file: ",
		"这是一个目录，需要选择 tar 文件：":           "This is a directory; pick a tar file: ",

		// Build form.
		"例如 app:dev":            "e.g. app:dev",
		"留空 = 上下文里的 Dockerfile": "empty = the Dockerfile in the context",
		"主机上的目录，例如 /srv/app":    "a directory on the host, e.g. /srv/app",
		"build -t <标签> <上下文>":   "build -t <tag> <context>",

		// Prune form.
		"构建缓存":         "Build cache",
		"清理构建缓存":       "Prune build cache",
		"含全部未使用镜像（-a）": "including every unused image (-a)",
		"清理镜像":         "Prune images",

		// The list card.
		"本地镜像":             "Local images",
		"删除时加 -f（强制）":      "add -f to delete (force)",
		"确认条会显示实际的 rmi 命令": "The confirmation strip shows the actual rmi command",
		"导出路径":             "Save to",
		"保存在主机上的『导出路径』；文件留在主机，可用文件面板下载": "Written to the Save-to path on the host; the file stays there and can be downloaded from the file pane",
		"主机上的文件，例如 /root/nginx.tar":     "a file on the host, e.g. /root/nginx.tar",
		"新标签":                              "New tag",
		"例如 registry:5000/team/nginx:1.25": "e.g. registry:5000/team/nginx:1.25",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
