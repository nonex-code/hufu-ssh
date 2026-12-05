package config

import "strings"

// Asset metadata (tags and notes) is owned here so the connection form and the
// host list can grow it without touching the core catalogue. A2 fills in the
// filtering and editing helpers; the normalisation below is the shared part.
func normalizeTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	return out
}
