package gui

// English strings of the command completer that are not in lang_en.go. The
// catalogue of lang_completer follows the domain split of the other panels
// (lang_ops.go, lang_health.go): an entry never replaces one that is already
// there.
func init() {
	catalog := map[string]string{
		// The shell's own history as a source of suggestions (completer_panel.go).
		"候选还会参考远端 shell 自己的历史（~/.bash_history、~/.zsh_history、$HISTFILE）：只用于提示，不写入服务端记录。": "Candidates also come from the remote shell's own history (~/.bash_history, ~/.zsh_history, $HISTFILE): used as hints only, never written to the server's records.",
		// The completer's read-only note (completer_server.go): its writes are admin ops.
		"服务端未连接：补全历史只读（连上后、本设备有 admin 权能时可改）": "Not connected to the server: the completion history is read-only (connect, and with the admin capability on this device it can be changed here).",
		"本设备未授予 admin 权能：补全历史只读":              "This device has no admin capability: the completion history is read-only.",
		// The candidate panel over the terminal (completer_overlay.go).
		"补全": "Completion",
		"Ctrl+1…8 或点击接受 · Tab 归 shell": "Ctrl+1…8 or click to accept · Tab stays with the shell",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
