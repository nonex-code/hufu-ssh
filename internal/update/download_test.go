//go:build !js

package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// servedRelease stands a release up on httptest so Download can be exercised
// without GitHub: one archive under its release name and a manifest whose
// content the test chooses.
func servedRelease(t *testing.T, archiveName string, body []byte, sums string) *Release {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + archiveName:
			_, _ = w.Write(body)
		case "/" + sumsAsset:
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return &Release{
		Version:      "9.9.9",
		ArchiveName:  archiveName,
		ArchiveURL:   ts.URL + "/" + archiveName,
		ChecksumsURL: ts.URL + "/" + sumsAsset,
	}
}

const testArchive = "update-9.9.9-linux-amd64.tar.gz"

func sumLine(body []byte, name string) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

func TestDownloadAcceptsAMatchingChecksum(t *testing.T) {
	body := []byte("archive bytes")
	rel := servedRelease(t, testArchive, body, sumLine(body, testArchive))
	path, err := Download(context.Background(), rel, t.TempDir())
	if err != nil {
		t.Fatalf("a matching checksum was rejected: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("archive not kept: %v", err)
	}
}

// The outer manifest is a gate, not a hint: without a line for this archive
// there is nothing to compare, and the download must not be handed on.
func TestDownloadRejectsAManifestWithoutTheArchiveLine(t *testing.T) {
	body := []byte("archive bytes")
	rel := servedRelease(t, testArchive, body, sumLine(body, "some-other-archive.tar.gz"))
	if _, err := Download(context.Background(), rel, t.TempDir()); err == nil {
		t.Fatal("a manifest with no line for the archive was accepted")
	}
}

// A release without SHA256SUMS.txt at all used to skip the check entirely.
func TestDownloadRejectsAReleaseWithoutAManifest(t *testing.T) {
	body := []byte("archive bytes")
	rel := servedRelease(t, testArchive, body, "")
	rel.ChecksumsURL = ""
	if _, err := Download(context.Background(), rel, t.TempDir()); err == nil {
		t.Fatal("a release with no SHA256SUMS.txt was accepted")
	}
}

func TestDownloadRejectsATamperedArchive(t *testing.T) {
	body := []byte("archive bytes")
	tampered := []byte("tampered bytes")
	rel := servedRelease(t, testArchive, body, sumLine(tampered, testArchive))
	_, err := Download(context.Background(), rel, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("a tampered archive was accepted: %v", err)
	}
}

// A rejected download must not leave the archive behind.
func TestDownloadRemovesTheArchiveItRejects(t *testing.T) {
	body := []byte("archive bytes")
	rel := servedRelease(t, testArchive, body, sumLine([]byte("other"), testArchive))
	dir := t.TempDir()
	if _, err := Download(context.Background(), rel, dir); err == nil {
		t.Fatal("a tampered archive was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, testArchive)); err == nil {
		t.Fatalf("the rejected archive was left in %s", dir)
	}
}

// HUFU_UPDATE_SOURCE points the updater at another host serving the same
// payload, so an install that cannot reach GitHub can still update.
func TestCheckHonoursTheUpdateSource(t *testing.T) {
	want := ArchiveName("9.9.9", runtime.GOOS, runtime.GOARCH)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v9.9.9",
			"html_url":     "https://example.invalid/release",
			"published_at": "2027-01-01T00:00:00Z",
			"assets": []map[string]string{
				{"name": want, "browser_download_url": "https://example.invalid/" + want},
				{"name": sumsAsset, "browser_download_url": "https://example.invalid/" + sumsAsset},
			},
		})
	}))
	defer ts.Close()
	t.Setenv(SourceEnv, ts.URL)

	rel, err := Check(context.Background(), "0.1.0")
	if err != nil {
		t.Fatalf("Check against HUFU_UPDATE_SOURCE: %v", err)
	}
	if !rel.Available {
		t.Fatalf("release 9.9.9 is not reported as available: %+v", rel)
	}
	if rel.ChecksumsURL == "" {
		t.Fatal("the manifest asset was not picked up")
	}
}
