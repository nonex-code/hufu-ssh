package gui

// English strings of the appearance preferences that moved to the server
// (prefs_server.go, settings.go). The catalogue follows the domain split of the
// other panels (lang_completer.go, lang_ops.go): an entry never replaces one
// already there.
func init() {
	catalog := map[string]string{
		// The read-only notes: settings_set is an admin operation.
		"服务端未连接：偏好只读（连上后、本设备有 admin 权能时可改）": "Not connected to the server: preferences are read-only (connect, and with the admin capability on this device they can be changed here).",
		"本设备未授予 admin 权能：偏好只读":              "This device has no admin capability: preferences are read-only.",
		// The note under the language page.
		"偏好保存在服务端（settings_get / settings_set）：换一台设备连同一台服务端，主题与语言跟着走。": "Preferences are stored on the server (settings_get / settings_set): another device on the same server follows the same theme and language.",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
