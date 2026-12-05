package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F7.1.1 / P2: the GitHub release matrix used to be a second, hand-maintained
// copy of releasePlatforms, so a platform added to one list silently did not
// ship from the other. Parse the workflow and compare.
func TestReleaseWorkflowMatchesPlatforms(t *testing.T) {
	path := filepath.Join("..", "..", ".github", "workflows", "release.yml")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	type platform struct{ goos, goarch, runner string }
	var got []platform
	var cur *platform
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "- runner:"):
			if cur != nil {
				got = append(got, *cur)
			}
			cur = &platform{runner: strings.TrimSpace(strings.TrimPrefix(line, "- runner:"))}
		case cur != nil && strings.HasPrefix(line, "goos:"):
			cur.goos = strings.TrimSpace(strings.TrimPrefix(line, "goos:"))
		case cur != nil && strings.HasPrefix(line, "goarch:"):
			cur.goarch = strings.TrimSpace(strings.TrimPrefix(line, "goarch:"))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if cur != nil {
		got = append(got, *cur)
	}

	if len(got) != len(releasePlatforms) {
		t.Fatalf("release.yml has %d platforms, releasePlatforms has %d: %+v", len(got), len(releasePlatforms), got)
	}
	for i, want := range releasePlatforms {
		if got[i].goos != want.GOOS || got[i].goarch != want.GOARCH || got[i].runner != want.Runner {
			t.Fatalf("release.yml entry %d = %+v, want %s/%s on %s",
				i, got[i], want.GOOS, want.GOARCH, want.Runner)
		}
	}
}
