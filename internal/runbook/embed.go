package runbook

import (
	"embed"
	"sort"
	"strings"
)

// Built-in runbooks are content: deleting internal/runbook/runbooks and
// rebuilding leaves the runbook runner working with filesystem runbooks only
// (plan-3 §6 "内容层可删").
//
//go:embed runbooks/*.json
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
