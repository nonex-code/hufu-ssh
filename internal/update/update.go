// Package update checks GitHub releases for a newer hufu-ssh and installs the
// matching archive in place. It is used by the desktop window's settings.
//
// The release assets are the ones the Makefile produces: one archive per
// platform named hufu-ssh-<version>-<goos>-<goarch>.zip|tar.gz, plus a
// SHA256SUMS.txt over all of them.
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo is the GitHub repository releases are read from.
const Repo = "nonex-code/hufu-ssh"

const sumsAsset = "SHA256SUMS.txt"

// ErrNoReleases means the repository has no published release yet.
var ErrNoReleases = errors.New("no releases published yet")

// ErrRolledBack means the freshly installed executable failed its start probe
// and the previous one was restored. The next launch runs the old build.
var ErrRolledBack = errors.New("update failed to start; previous version restored")

// ErrUnsupported means this build has no updater: a browser build (GOOS=js)
// has no executable to replace, so Check, Download, Install, Rollback and
// StartupCheck refuse with it instead of looking for a binary or reaching the
// network. It is defined on every platform so callers can match it without a
// build tag.
var ErrUnsupported = errors.New("hufu-ssh: updates are not available in a browser")

// Release is the latest release, as far as this platform is concerned.
type Release struct {
	Version      string    `json:"version"`
	PageURL      string    `json:"page_url"`
	PublishedAt  time.Time `json:"published_at"`
	ArchiveName  string    `json:"archive_name"`
	ArchiveURL   string    `json:"archive_url"`
	ChecksumsURL string    `json:"-"`
	// Available is true when Version is newer than the running build.
	Available bool `json:"available"`
}

type releasePayload struct {
	TagName     string    `json:"tag_name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// SourceEnv names another host serving the same release payload (an internal
// mirror, a GitHub Enterprise instance). Empty means GitHub.
const SourceEnv = "HUFU_UPDATE_SOURCE"

// releasesURL is where the latest release is read from. HUFU_UPDATE_SOURCE
// replaces https://api.github.com/repos/<Repo>, so an install that cannot
// reach GitHub points the updater somewhere it can reach; the payload is
// the same JSON, and the asset URLs in it are used as they come.
func releasesURL() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(SourceEnv)), "/")
	if base == "" {
		base = "https://api.github.com/repos/" + Repo
	}
	return base + "/releases/latest"
}

// Check asks the release source for the latest release and picks this
// platform's archive. It returns ErrUnsupported on a platform without an
// updater (a browser) before any request is made.
func Check(ctx context.Context, current string) (*Release, error) {
	if err := updateSupported(); err != nil {
		return nil, err
	}
	url := releasesURL()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "hufu-ssh/"+current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNoReleases
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("github: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var payload releasePayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode release: %w", err)
	}

	tag := strings.TrimSpace(payload.TagName)
	version := strings.TrimPrefix(tag, "v")
	if version == "" {
		return nil, fmt.Errorf("release has no tag")
	}
	want := ArchiveName(version, runtime.GOOS, runtime.GOARCH)
	rel := &Release{
		Version:     version,
		PageURL:     payload.HTMLURL,
		PublishedAt: payload.PublishedAt,
		Available:   compare(version, current) > 0,
	}
	for _, a := range payload.Assets {
		switch a.Name {
		case want:
			rel.ArchiveName, rel.ArchiveURL = a.Name, a.URL
		case sumsAsset:
			rel.ChecksumsURL = a.URL
		}
	}
	if rel.ArchiveURL == "" {
		// Releases published before the repository was renamed (or a release that
		// forgot this platform) carry no hufu-ssh asset. If such a release is not
		// newer than the running build, there is nothing to install: report it as
		// up to date instead of turning the transition into an update error.
		if !rel.Available {
			return rel, nil
		}
		return nil, fmt.Errorf("release %s has no archive for %s/%s", tag, runtime.GOOS, runtime.GOARCH)
	}
	return rel, nil
}

// ArchiveName is the release asset name for a version and platform.
func ArchiveName(version, goos, goarch string) string {
	name := fmt.Sprintf("hufu-ssh-%s-%s-%s", version, goos, goarch)
	if goos == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}

// current is the running version; "0.1.0+dev" compares as 0.1.0.
func compare(a, b string) int {
	parse := func(s string) ([]int, string) {
		s = strings.TrimPrefix(strings.TrimSpace(s), "v")
		s = strings.SplitN(s, "+", 2)[0]
		pre := ""
		if i := strings.IndexByte(s, '-'); i >= 0 {
			pre, s = s[i+1:], s[:i]
		}
		var nums []int
		for _, part := range strings.Split(s, ".") {
			n, _ := strconv.Atoi(part)
			nums = append(nums, n)
		}
		return nums, pre
	}
	an, apre := parse(a)
	bn, bpre := parse(b)
	for i := 0; i < len(an) || i < len(bn); i++ {
		var x, y int
		if i < len(an) {
			x = an[i]
		}
		if i < len(bn) {
			y = bn[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	// A release without a pre-release suffix is newer than one with it.
	switch {
	case apre == "" && bpre != "":
		return 1
	case apre != "" && bpre == "":
		return -1
	case apre < bpre:
		return -1
	case apre > bpre:
		return 1
	}
	return 0
}

// Download fetches the archive and verifies it against the release's
// SHA256SUMS.txt when the release carries one. It returns ErrUnsupported on a
// platform without an updater before touching the disk or the network.
func Download(ctx context.Context, rel *Release, dir string) (string, error) {
	if err := updateSupported(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, rel.ArchiveName)
	sum, err := download(ctx, rel.ArchiveURL, dst)
	if err != nil {
		return "", err
	}
	// Fail closed. A release with no manifest, or a manifest that does not
	// name this archive, cannot be verified, and an unverified binary is never
	// installed: an empty answer used to mean "nothing to compare" and let the
	// download through.
	if rel.ChecksumsURL == "" {
		_ = os.Remove(dst)
		return "", fmt.Errorf("release %s has no %s: %s cannot be verified", rel.Version, sumsAsset, rel.ArchiveName)
	}
	want, err := remoteSum(ctx, rel.ChecksumsURL, rel.ArchiveName)
	if err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	if want == "" {
		_ = os.Remove(dst)
		return "", fmt.Errorf("%s has no line for %s: the download cannot be verified", sumsAsset, rel.ArchiveName)
	}
	if !strings.EqualFold(want, sum) {
		_ = os.Remove(dst)
		return "", fmt.Errorf("checksum mismatch for %s", rel.ArchiveName)
	}
	return dst, nil
}

func download(ctx context.Context, url, dst string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "hufu-ssh-updater")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", url, resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func remoteSum(ctx context.Context, url, name string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "hufu-ssh-updater")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download checksums: %s", resp.Status)
	}
	return findSum(resp.Body, name), nil
}

// findSum reads "hash  name" lines and returns the hash for name.
func findSum(r io.Reader, name string) string {
	sc := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && fields[1] == name {
			return fields[0]
		}
	}
	return ""
}

// Install replaces the running executable with the one in archive. The caller
// must restart the app afterwards. The previous binary is kept beside it as
// .old until the next successful start, so a failed install can be rolled back.
// It returns ErrUnsupported on a platform without an updater (a browser).
func Install(archive string) error {
	if err := updateSupported(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return installTo(archive, exe)
}

// installTo is Install with the target named, so tests do not replace the
// running test binary.
func installTo(archive, exe string) error {
	return installToWith(archive, exe, os.Rename)
}

// installToWith injects the rename operation so the rollback path can be
// tested without racing the running executable.
func installToWith(archive, exe string, rename func(string, string) error) error {
	entry := entryName(exe)
	data, sums, err := readArchive(archive, entry)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("%s is not in %s", entry, filepath.Base(archive))
	}
	if want := findSum(strings.NewReader(sums), entry); want != "" {
		got := sha256.Sum256(data)
		if !strings.EqualFold(want, hex.EncodeToString(got[:])) {
			return fmt.Errorf("checksum mismatch for %s", entry)
		}
	} else {
		return fmt.Errorf("%s has no checksum for %s", filepath.Base(archive), entry)
	}

	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".hufu-ssh-update-*")
	if err != nil {
		return fmt.Errorf("write next to %s: %w", exe, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	// Move the old binary aside first. If the new one cannot take its place,
	// put the old one back before returning: an update must never leave the
	// user without a runnable hufu-ssh.
	old := exe + ".old"
	_ = os.Remove(old)
	if err := rename(exe, old); err != nil {
		return fmt.Errorf("back up running executable: %w", err)
	}
	if err := rename(tmpName, exe); err != nil {
		if rerr := rename(old, exe); rerr != nil {
			return fmt.Errorf("install new executable: %v; rollback failed: %v", err, rerr)
		}
		return fmt.Errorf("install new executable: %w (rolled back)", err)
	}
	return nil
}

// Rollback restores the previous executable kept as .old. It is the last
// resort for a window that cannot start after an update; a normal install
// already rolls back when the rename fails. It returns ErrUnsupported on a
// platform without an updater (a browser).
func Rollback() error {
	if err := updateSupported(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return rollbackTo(exe, os.Rename)
}

func rollbackTo(exe string, rename func(string, string) error) error {
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		return fmt.Errorf("no previous executable at %s: %w", old, err)
	}
	failed := exe + ".failed"
	_ = os.Remove(failed)
	if err := rename(exe, failed); err != nil {
		return fmt.Errorf("move failed executable aside: %w", err)
	}
	if err := rename(old, exe); err != nil {
		_ = rename(failed, exe) // keep the new one rather than nothing
		return fmt.Errorf("restore previous executable: %w", err)
	}
	_ = os.Remove(failed)
	return nil
}

// startupProbeEnv marks the child process spawned by probeExecutable. The probe
// runs the new build itself; without this guard that child would run
// StartupCheck again while exe.old is still on disk, spawning another probe and
// recursively rolling back a perfectly healthy update.
const startupProbeEnv = "HUFU_STARTUP_PROBE"

// StartupCheck runs once at process start. When an update left a backup
// (exe.old) and the current executable does not pass a quick self probe, the
// backup is restored so a broken release cannot brick the installation.
// probe is injectable for tests; nil uses "<exe> version".
// It returns ErrUnsupported on a platform without an updater (a browser):
// there is no executable that an update could have replaced.
func StartupCheck(probe func(string) error) error {
	if err := updateSupported(); err != nil {
		return err
	}
	if os.Getenv(startupProbeEnv) != "" {
		return nil // this process is the probe child; the parent owns rollback
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return startupCheckAt(exe, probe, os.Rename)
}

func startupCheckAt(exe string, probe func(string) error, rename func(string, string) error) error {
	if _, err := os.Stat(exe + ".old"); err != nil {
		return nil // no update is pending
	}
	if probe == nil {
		probe = probeExecutable
	}
	if err := probe(exe); err == nil {
		return nil // the new build started; CleanupOld drops the backup
	}
	if err := rollbackTo(exe, rename); err != nil {
		return fmt.Errorf("startup probe failed and rollback failed: %w", err)
	}
	return ErrRolledBack
}

// probeExecutable asks the binary to print its version. A build that cannot
// even do that (missing library, crash on init, corrupt download) is not fit
// to replace the working one.
func probeExecutable(exe string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	// Keep the probe child from re-entering StartupCheck and recursing.
	cmd.Env = append(os.Environ(), startupProbeEnv+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s version: %w (%s)", filepath.Base(exe), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CleanupOld removes the previous executable after a successful update. The
// next start calls this, which also means a crash-on-start can still be
// recovered with Rollback while the old file exists. On a platform without an
// updater (a browser) it is a no-op: there is nothing to clean up.
func CleanupOld() {
	if updateSupported() != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	_ = os.Remove(exe + ".old")
	_ = os.Remove(exe + ".failed")
}

func entryName(exe string) string {
	if runtime.GOOS == "windows" {
		return "hufu-ssh.exe"
	}
	if runtime.GOOS == "darwin" && strings.Contains(filepath.ToSlash(exe), ".app/Contents/MacOS/") {
		return "hufu-ssh.app/Contents/MacOS/hufu-ssh"
	}
	return "hufu-ssh"
}

// readArchive returns the named executable and the archive's inner
// SHA256SUMS.txt.
func readArchive(path, entry string) ([]byte, string, error) {
	switch {
	case strings.HasSuffix(path, ".zip"):
		return readZip(path, entry)
	case strings.HasSuffix(path, ".tar.gz"):
		return readTarGz(path, entry)
	default:
		return nil, "", fmt.Errorf("unsupported archive %s", filepath.Base(path))
	}
}

func readZip(path, entry string) ([]byte, string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, "", err
	}
	defer zr.Close()
	var data []byte
	var sums string
	for _, f := range zr.File {
		switch f.Name {
		case entry:
			rc, err := f.Open()
			if err != nil {
				return nil, "", err
			}
			data, err = io.ReadAll(io.LimitReader(rc, 1<<30))
			rc.Close()
			if err != nil {
				return nil, "", err
			}
		case sumsAsset:
			rc, err := f.Open()
			if err != nil {
				return nil, "", err
			}
			b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			if err != nil {
				return nil, "", err
			}
			sums = string(b)
		}
	}
	return data, sums, nil
}

func readTarGz(path, entry string) ([]byte, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var data []byte
	var sums string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		switch hdr.Name {
		case entry:
			data, err = io.ReadAll(io.LimitReader(tr, 1<<30))
			if err != nil {
				return nil, "", err
			}
		case sumsAsset:
			b, err := io.ReadAll(io.LimitReader(tr, 1<<20))
			if err != nil {
				return nil, "", err
			}
			sums = string(b)
		}
	}
	return data, sums, nil
}
