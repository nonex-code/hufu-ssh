package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F7.1.1: every supported OS ships both amd64 and arm64.
func TestReleasePlatformsCoverAmd64AndArm64(t *testing.T) {
	seen := map[string]map[string]bool{}
	for _, p := range releasePlatforms {
		if seen[p.GOOS] == nil {
			seen[p.GOOS] = map[string]bool{}
		}
		seen[p.GOOS][p.GOARCH] = true
		if p.Runner == "" {
			t.Fatalf("%s/%s has no runner", p.GOOS, p.GOARCH)
		}
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if !seen[goos][arch] {
				t.Errorf("release matrix is missing %s/%s", goos, arch)
			}
		}
	}
}

// F7.1.3: the release notes that ship with every tag include the upgrade
// notes (paths, recording default, rotation and rollback).
func TestReleaseNotesHaveUpgradeNotes(t *testing.T) {
	path := filepath.Join("..", "..", "packaging", "release-notes.txt")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"amd64", "arm64", "vault", "audit", "recording", ".old"} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("release notes are missing %q:\n%s", want, text)
		}
	}
}
