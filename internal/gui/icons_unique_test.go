package gui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoIconIsDefinedTwice: every iconSet["…"] assignment in the package names
// its own glyph. Two files defining the same key silently leave one of them
// dead (the later file in name order wins), which is how iconSet["download"]
// once carried two different glyphs — in icons_audit.go and icons_health.go.
func TestNoIconIsDefinedTwice(t *testing.T) {
	re := regexp.MustCompile(`iconSet\["([^"]+)"\]\s*=`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	where := map[string][]string{}
	total := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			where[m[1]] = append(where[m[1]], f)
			total++
		}
	}
	if total == 0 {
		t.Fatal("no iconSet[] assignment found; the scan is broken")
	}
	for name, fs := range where {
		if len(fs) > 1 {
			t.Errorf("iconSet[%q] is defined %d times (%v); keep one", name, len(fs), fs)
		}
	}
}
