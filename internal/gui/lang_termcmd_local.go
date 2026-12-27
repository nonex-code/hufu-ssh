package gui

// English strings for the local shell tab's client-side commands.
func init() {
	for zh, en := range map[string]string{
		"无法启动本地终端":                "Cannot start the local shell",
		"本地终端未就绪":                 "The local shell is not ready yet",
		"无法确定本机主目录":               "Cannot determine this machine's home directory",
		"本地终端当前目录为空":              "The local shell's working directory is empty",
		"取本地当前目录超时":               "Timed out reading the local shell's working directory",
		"本地 %s 终端无法读取当前目录，请用绝对路径": "A local %s shell cannot report its working directory; use an absolute path",
	} {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
