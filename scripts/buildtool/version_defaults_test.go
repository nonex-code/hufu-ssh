package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// readmeCase names one sentence that a human reads as "the release matrix".
type readmeCase struct {
	file string
	// marker identifies the sentence; the line number is only a hint for the
	// reader, so an unrelated edit above it does not break the test.
	marker string
	line   int
}

// The release matrix lives in exactly one place (releasePlatforms in
// platforms.go) and the workflows are compared against it. The READMEs are the
// third copy, and they are the one a user reads: the docs said four platforms
// while the release matrix had grown to six, and no compiler noticed.
func TestReadmePlatformsMatchReleasePlatforms(t *testing.T) {
	cases := []readmeCase{
		{"../../README.md", "- 矩阵构建", 493},
		{"../../README.en.md", "matrix build:", 1038},
	}
	tokens := regexp.MustCompile(`(linux|darwin|windows)/(amd64|arm64)`)

	want := make([]string, 0, len(releasePlatforms))
	for _, p := range releasePlatforms {
		want = append(want, p.GOOS+"/"+p.GOARCH)
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			lines, err := readLines(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			var found []string
			var lineNo int
			for i, line := range lines {
				if strings.Contains(line, tc.marker) {
					found = append(found, line)
					lineNo = i + 1
				}
			}
			if len(found) != 1 {
				t.Fatalf("%s: %d lines contain %q, want exactly 1 (was at line %d)",
					tc.file, len(found), tc.marker, tc.line)
			}
			got := tokens.FindAllString(found[0], -1)
			if len(got) != len(want) {
				t.Fatalf("%s:%d lists %d platforms (%v), releasePlatforms has %d (%v)",
					tc.file, lineNo, len(got), got, len(want), want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%s:%d platform %d is %q, releasePlatforms says %q (order matters: %v)",
						tc.file, lineNo, i, got[i], want[i], want)
				}
			}
		})
	}
}

// Two defaults name the same version: `make build` without VERSION builds what
// Makefile says, and every build without -ldflags (go test, go run, a plain go
// build) reports version.Value. They drift silently otherwise, and the "+dev"
// suffix is load-bearing: the window reads it to skip the automatic update
// check for a build that did not come from the release pipeline.
func TestVersionDefaultsMatch(t *testing.T) {
	makefile, err := readFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^VERSION \?= (\S+)\s*$`).FindStringSubmatch(makefile)
	if m == nil {
		t.Fatal("Makefile has no `VERSION ?=` line")
	}
	makefileVersion := m[1]

	src, err := readFile("../../internal/version/version.go")
	if err != nil {
		t.Fatal(err)
	}
	v := regexp.MustCompile(`(?m)^var Value = "([^"]+)"`).FindStringSubmatch(src)
	if v == nil {
		t.Fatal("internal/version/version.go has no var Value declaration")
	}
	value := v[1]

	if !strings.HasSuffix(value, "+dev") {
		t.Fatalf("version.Value = %q: the +dev suffix marks a build that came from no release and skips the update check", value)
	}
	if got, want := baseVersion(value), strings.TrimPrefix(makefileVersion, "v"); got != want {
		t.Fatalf("version.Value = %q (base %s), Makefile VERSION = %q: the two defaults disagree",
			value, got, makefileVersion)
	}
}

// The CI cross-build matrix is a fourth copy of the same list. It runs on
// every pull request, so a platform added to releasePlatforms without one
// here would only be noticed at the next tag.
func TestCIMatrixMatchesReleasePlatforms(t *testing.T) {
	lines, err := readLines("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	type platform struct{ goos, goarch string }
	var got []platform
	var cur *platform
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "- goos:"):
			if cur != nil {
				got = append(got, *cur)
			}
			cur = &platform{goos: strings.TrimSpace(strings.TrimPrefix(line, "- goos:"))}
		case cur != nil && strings.HasPrefix(line, "goarch:"):
			cur.goarch = strings.TrimSpace(strings.TrimPrefix(line, "goarch:"))
		}
	}
	if cur != nil {
		got = append(got, *cur)
	}
	if len(got) != len(releasePlatforms) {
		t.Fatalf("ci.yml has %d cross-build platforms, releasePlatforms has %d: %+v",
			len(got), len(releasePlatforms), got)
	}
	for i, want := range releasePlatforms {
		if got[i].goos != want.GOOS || got[i].goarch != want.GOARCH {
			t.Fatalf("ci.yml entry %d = %s/%s, want %s/%s",
				i, got[i].goos, got[i].goarch, want.GOOS, want.GOARCH)
		}
	}
}

// baseVersion drops a "+dev"-style suffix: 0.3.1+dev compares as 0.3.1, the
// same split internal/update's compare uses.
func baseVersion(v string) string {
	return strings.SplitN(strings.TrimSpace(v), "+", 2)[0]
}

func readFile(name string) (string, error) {
	b, err := os.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func readLines(name string) ([]string, error) {
	f, err := os.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}
