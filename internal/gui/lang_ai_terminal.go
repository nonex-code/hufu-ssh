package gui

// English strings of the AI cockpit's terminal tools (ai_terminal.go): the
// badge word a terminal_exec card shows while the command it sent has not been
// seen to finish. It lives in its own file so the terminal tool strings stay
// apart from the rest of the AI catalogue (lang_ai.go), the way the row-panel
// strings do (lang_containers_images_expand.go).
func init() {
	catalog := map[string]string{
		// terminal_exec answered finished:false (timed out, or the human took
		// the keyboard back): the command may still be running.
		"未结束": "Still running",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
