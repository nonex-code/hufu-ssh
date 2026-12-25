package xfer

import (
	"fmt"
	"strings"
)

// renameNumber is the conflict rename of issue #2 §5: a.txt → a.1.txt,
// name → name.1, .gitignore → .gitignore.1, archive.tar.gz → archive.tar.1.gz.
// The number goes before the last extension; a leading dot alone (a hidden
// file with no other dot) is part of the name, not an extension.
func renameNumber(name string, n int) string {
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return fmt.Sprintf("%s.%d", name, n)
	}
	return fmt.Sprintf("%s.%d%s", name[:dot], n, name[dot:])
}

// uniqueName is the first name that does not exist yet: name's own .1, .2 …
func uniqueName(name string, exists func(string) bool) string {
	for n := 1; ; n++ {
		c := renameNumber(name, n)
		if !exists(c) {
			return c
		}
	}
}

// dedupe drops repeated sources, keeping the first of each, and returns how
// many were dropped for the warning line.
func dedupe(in []string) ([]string, int) {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	dropped := 0
	for _, s := range in {
		if seen[s] {
			dropped++
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, dropped
}
