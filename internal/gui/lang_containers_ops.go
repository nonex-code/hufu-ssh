package gui

// English strings of the per container operations of the 容器 tab
// (containers_ops.go): 创建容器, 导入容器, 编辑, 升级, 制作镜像 and 备份. They live
// in their own file like the other domains (lang_ops.go, lang_health.go, ...),
// and an entry never replaces one that is already in enCatalog: a word shared
// with the rest of the window ("关闭" from lang_en.go, "备份" from lang_ops.go)
// is not listed here at all — an entry whose key is taken never applies.
func init() {
	catalog := map[string]string{
		// The operations bar and the two forms it opens.
		"创建容器": "Create container",
		"run -d：填镜像和选项，确认后执行": "run -d: fill in the image and its options, then confirm",
		"导入容器": "Import container",
		"import：把主机上的 tar 恢复成镜像": "import: turn a tar on the host into an image",
		"操作 · ":           "Actions · ",
		"收起这个容器的操作":       "Hide this container's actions",
		"创建容器（run -d）":    "Create a container (run -d)",
		"镜像名":             "Image name",
		"例如 nginx:1.25":   "for example nginx:1.25",
		"名字":              "Name",
		"留空 = 运行时随机命名":    "empty = the runtime picks a name",
		"端口 -p":           "Ports -p",
		"每行一条，例如 8080:80": "one per line, e.g. 8080:80",
		"环境变量 -e":         "Environment -e",
		"每行一条，例如 A=1":     "one per line, e.g. A=1",
		"挂载 -v":           "Mounts -v",
		"每行一条，例如 /srv/www:/usr/share/nginx/html:ro": "one per line, e.g. /srv/www:/usr/share/nginx/html:ro",
		"重启策略": "Restart policy",
		"默认":   "default",
		"启动命令": "Start command",
		"容器内命令，例如 nginx -g 'daemon off;'": "command inside the container, e.g. nginx -g 'daemon off;'",
		"创建并启动":         "Create and start",
		"创建并后台启动：先出确认条": "Create and start in the background: the confirmation strip comes first",
		"收起这个表单":        "Hide this form",
		"端口 / 环境变量 / 挂载每行一条；任何一项不合法都不会生成命令，原因显示在页面顶部": "Ports / environment / mounts: one per line; an invalid entry builds no command and the reason shows at the top of the page",
		"导入容器（import）":              "Import a container (import)",
		"主机上的 tar 路径":               "tar path on the host",
		"例如 /srv/backup/rootfs.tar": "for example /srv/backup/rootfs.tar",
		"新镜像名":                      "New image name",
		"留空 = 用 tar 里的镜像名":          "empty = the image name inside the tar",
		"导入":                        "Import",
		"import：先出确认条":              "import: the confirmation strip comes first",
		"本地文件请先在文件页上传到主机，这里填主机上的路径（import 读的是主机文件）": "Upload a local file with the files pane first, then name its path on the host here (import reads a host file)",

		// One container's card. 备份 keeps the translation the ops pane already
		// ships (lang_ops.go, "Backup"): one word, one wording.
		"编辑":   "Edit",
		"升级":   "Upgrade",
		"制作镜像": "Commit image",
		"更多":   "More",
		"编辑 / 升级 / 制作镜像 / 备份": "Edit / Upgrade / Commit image / Back up",

		// 编辑.
		"docker 不能改端口、环境变量和挂载：要改这些只能重建（用『升级』或『创建容器』）": "docker cannot change ports, environment or mounts of an existing container: rebuild it instead (Upgrade or Create container)",
		"podman 的 update 需要 4.5 以上，更早的版本会直接报错":        "podman needs 4.5 or newer for update; an older one fails with its own error",
		"不改":      "keep",
		"CPU 上限":  "CPU limit",
		"例如 1.5":  "for example 1.5",
		"内存上限":    "Memory limit",
		"例如 512m": "for example 512m",
		"应用更新":    "Apply update",
		"docker update：只改重启策略 / CPU / 内存": "docker update: restart policy / CPU / memory only",
		"新名字":     "New name",
		"另外起一个名字": "another name",
		"改名":      "Rename",
		"docker rename：把容器改成新名字": "docker rename: give the container a new name",

		// 升级.
		"拉新镜像并重建：先用 inspect 读回端口、环境变量、挂载、重启策略与命令，再 pull + stop + rm + run；无法安全还原的配置会明确拒绝": "Pull the image again and rebuild: inspect first reads the ports, environment, mounts, restart policy and command back, then pull + stop + rm + run; a setting that cannot be restored exactly is refused",
		"读取配置并准备重建":             "Read the config and prepare the rebuild",
		"只读 inspect；确认条里显示全部命令": "read-only inspect; the strip shows every command",

		// 制作镜像.
		"docker commit：把容器当前的文件系统做成一个新镜像": "docker commit: the container's filesystem becomes a new image",
		"例如 registry.local/web:snap1":     "for example registry.local/web:snap1",
		"提交镜像":                            "Commit",
		"commit：先出确认条":                    "commit: the confirmation strip comes first",

		// 备份.
		"docker export：把整份文件系统导出成主机上的一个 tar（容器停着也能导）": "docker export: the whole filesystem becomes one tar on the host (a stopped container exports too)",
		"主机上的目标路径":                           "target path on the host",
		"必须是主机上的绝对路径，例如 /srv/backup/web.tar": "must be an absolute path on the host, e.g. /srv/backup/web.tar",
		"导出备份":         "Export backup",
		"export：先出确认条": "export: the confirmation strip comes first",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
