package gui

// English strings of the container pane's runtime support: the backend picker
// in the page header and what it says about the runtimes the probe found
// (podman and nerdctl are first class next to docker). New text lives here
// instead of lang_en.go, per the domain file split the other panels follow
// (lang_health.go, lang_hosts.go, ...). An entry never replaces one that is
// already there: a shared word keeps the translation the rest of the window
// uses.
func init() {
	catalog := map[string]string{
		// The picker's own label. The segment labels are the runtime names
		// themselves (docker / podman / nerdctl), which read the same in both
		// languages and are not translated.
		"运行时": "Runtime",
	}
	for zh, en := range catalog {
		if _, ok := enCatalog[zh]; !ok {
			enCatalog[zh] = en
		}
	}
}
