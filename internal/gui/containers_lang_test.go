package gui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The container domain's English catalogs write an entry only when enCatalog has
// none, so an entry whose key another lang file already defines never applies:
// it reads like a translation in the source and is dead at run time, and the
// window shows the other file's wording instead. That happened once in this
// wave (执行中… also lives in lang_hosts.go), so it is pinned here: every key of
// lang_containers_*.go must be one no other lang file defines.
func TestContainerLangHasNoShadowedEntry(t *testing.T) {
	files, err := filepath.Glob("lang_containers_*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v (%v)", err, files)
	}
	others, err := filepath.Glob("lang*.go")
	if err != nil {
		t.Fatalf("glob lang*.go: %v", err)
	}
	// "key": "value" at the start of a line is one catalog entry in these files
	// (none of them uses a backquoted key).
	entry := regexp.MustCompile(`(?m)^\s*"([^"]+)":\s*"`)
	scanned := 0
	for _, f := range files {
		src, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		for _, m := range entry.FindAllStringSubmatch(string(src), -1) {
			key := m[1]
			scanned++
			for _, other := range others {
				if other == f {
					continue
				}
				osrc, oerr := os.ReadFile(other)
				if oerr != nil {
					t.Fatalf("read %s: %v", other, oerr)
				}
				if strings.Contains(string(osrc), `"`+key+`":`) {
					t.Errorf("%s: %q is already defined in %s, so this entry never applies", f, key, other)
				}
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no catalog entry found; the scan is broken")
	}
}
