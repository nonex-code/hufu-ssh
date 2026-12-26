package checks

import (
	"embed"
	"sort"
	"strings"
)

// Built-in packs are content, not code: deleting internal/checks/packs and
// rebuilding leaves the binary working with the filesystem levels only (plan-3
// §6 "内容层可删"). The embed directive is what makes "no rebuild to add a
// pack" work for the built-in ones.
//
//go:embed packs/*.json
var packFS embed.FS

func embeddedPack(name string) ([]byte, error) {
	return packFS.ReadFile("packs/" + name + ".json")
}

func embeddedNames() []string {
	entries, err := packFS.ReadDir("packs")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".profile.json") {
			continue
		}
		out = append(out, strings.TrimSuffix(n, ".json"))
	}
	sort.Strings(out)
	return out
}
