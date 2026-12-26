package checks

import (
	"embed"
	"sort"
	"strings"
)

// Built-in packs are content, not code: deleting the *.json files under
// internal/checks/packs and rebuilding still leaves a working binary (only the
// still-embedded placeholder stays), which is what plan-3 §6 "内容层可删"
// checks. `all:` is needed because Go's embed refuses a directory with no
// matchable files, and the placeholder is a dotfile.
//
//go:embed all:packs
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

// embeddedProfileNames is embeddedNames for the *.profile.json files, which
// embeddedNames deliberately skips.
func embeddedProfileNames() []string {
	entries, err := packFS.ReadDir("packs")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".profile.json") {
			continue
		}
		out = append(out, strings.TrimSuffix(n, ".profile.json"))
	}
	sort.Strings(out)
	return out
}
