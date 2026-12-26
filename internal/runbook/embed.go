package runbook

import (
	"embed"
	"sort"
	"strings"
)

// Built-in runbooks are content: deleting the *.json files under
// internal/runbook/runbooks and rebuilding still leaves a working binary
// (plan-3 §6 "内容层可删"). `all:` keeps the embed valid when only the
// placeholder is left.
//
//go:embed all:runbooks
var runbookFS embed.FS

func embeddedRunbook(name string) ([]byte, error) {
	return runbookFS.ReadFile("runbooks/" + name + ".json")
}

func embeddedNames() []string {
	entries, err := runbookFS.ReadDir("runbooks")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasSuffix(n, ".json") {
			out = append(out, strings.TrimSuffix(n, ".json"))
		}
	}
	sort.Strings(out)
	return out
}
