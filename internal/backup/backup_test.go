package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// writeFile creates one file under dir (creating parents) and returns its path.
func writeFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixtureDataDir builds a data directory holding every kind of file a backup
// knows about, plus the two it must leave behind (server-state.json, a stray
// lock file is NOT created here because that would mean a server is up).
func fixtureDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "server.json", `{"schema":1,"server_id":"srv-1","devices":[]}`)
	writeFile(t, dir, "server-state.json", `{"devices":{}}`)
	writeFile(t, dir, "vault", "CIPHERTEXT-NOT-A-PASSPHRASE")
	writeFile(t, dir, "audit.log", `{"ts":"2027-01-01T00:00:00Z","op":"exec","ok":true,"duration_ms":1}`+"\n")
	writeFile(t, dir, "audit.log.20260101T000000.000000000", `{"ts":"2026-01-01T00:00:00Z","op":"hosts","ok":true,"duration_ms":1}`+"\n")
	writeFile(t, dir, "policies/ssh-baseline.json", `{"id":"ssh-baseline"}`)
	writeFile(t, dir, "runbooks/openssh-upgrade.json", `{"id":"openssh-upgrade"}`)
	writeFile(t, dir, "ops-status.json", `{"version":3,"hosts":{}}`)
	writeFile(t, dir, "jobs.json", `{"jobs":[]}`)
	writeFile(t, dir, "schedules.json", `[{"id":"sc-1","host":"web1","every":"5m","state":"pending"}]`)
	writeFile(t, dir, "scheduler/jobs.json", `{"jobs":[]}`)
	writeFile(t, dir, "scheduler/runs/daily-2027-01-01.jsonl", `{"ok":true}`+"\n")
	writeFile(t, dir, "ai-sessions/s-1.jsonl", `{"role":"user"}`+"\n")
	writeFile(t, dir, "ai-sessions/s-2.jsonl", `{"role":"assistant"}`+"\n")
	writeFile(t, dir, "facts/web1.json", `{"host":"web1"}`)
	writeFile(t, dir, "monitor/web1/meta.json", `{"alias":"web1"}`)
	writeFile(t, dir, "monitor/web1/runs.jsonl", `{"start":1}`+"\n")
	writeFile(t, dir, "monitor/web1/raw-2027-01-01.123.jsonl.gz", "recent")
	writeFile(t, dir, "monitor/web1/raw-2026-11-01.123.jsonl.gz", "ancient")
	return dir
}

func manifestPaths(m Manifest) []string {
	out := make([]string, 0, len(m.Files))
	for _, f := range m.Files {
		out = append(out, f.Path)
	}
	sort.Strings(out)
	return out
}

func hasPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

// readArchiveEntries reads an archive back into a name -> body map (including
// MANIFEST.json) and reports the entry order.
func readArchiveEntries(t *testing.T, archive string) (map[string][]byte, []string) {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	var order []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		data, rerr := io.ReadAll(tr)
		if rerr != nil {
			t.Fatal(rerr)
		}
		out[hdr.Name] = data
		order = append(order, hdr.Name)
	}
	return out, order
}

// craftArchive writes a tar.gz out of the given map, in sorted name order.
func craftArchive(t *testing.T, archive string, entries map[string][]byte) {
	t.Helper()
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		data := entries[n]
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(data)),
			Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateManifestAndContents(t *testing.T) {
	dir := fixtureDataDir(t)
	out := filepath.Join(t.TempDir(), "backup.tgz")
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	m, err := Create(Options{DataDir: dir, Out: out, MonitorDays: 30, Version: "0.4.0", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if m.Schema != SchemaVersion || m.ServerID != "srv-1" || m.ServerVersion != "0.4.0" ||
		m.CreatedAt != "2027-01-02T03:04:05Z" || m.MonitorDays != 30 {
		t.Fatalf("manifest = %+v", m)
	}
	if len(m.Excluded) != 1 || m.Excluded[0] != "server-state.json" {
		t.Fatalf("excluded = %v, want [server-state.json]", m.Excluded)
	}
	// The long-term TLS key never travels in an unencrypted archive; the
	// manifest names it so a restore can tell the operator what is missing.
	if strings.Join(m.NotCarried, ",") != "server.key" {
		t.Fatalf("not_carried = %v, want [server.key]", m.NotCarried)
	}
	for _, p := range manifestPaths(m) {
		if p == "server.key" {
			t.Fatalf("server.key is in the archive")
		}
	}
	if m.AISessions != 2 {
		t.Fatalf("ai_sessions = %d, want 2", m.AISessions)
	}
	paths := manifestPaths(m)
	for _, want := range []string{
		"server.json", "vault", "audit.log", "audit.log.20260101T000000.000000000",
		"policies/ssh-baseline.json", "runbooks/openssh-upgrade.json", "ops-status.json", "scheduler/jobs.json",
		"jobs.json", "schedules.json",
		"scheduler/runs/daily-2027-01-01.jsonl", "ai-sessions/s-1.jsonl", "ai-sessions/s-2.jsonl",
		"facts/web1.json", "monitor/web1/meta.json", "monitor/web1/runs.jsonl",
		"monitor/web1/raw-2027-01-01.123.jsonl.gz",
	} {
		if !hasPath(paths, want) {
			t.Errorf("manifest lacks %s (has %v)", want, paths)
		}
	}
	for _, unwanted := range []string{"server-state.json", "monitor/web1/raw-2026-11-01.123.jsonl.gz"} {
		if hasPath(paths, unwanted) {
			t.Errorf("manifest carries %s", unwanted)
		}
	}

	raw, order := readArchiveEntries(t, out)
	if len(order) == 0 || order[0] != ManifestName {
		t.Fatalf("first archive entry = %v, want MANIFEST.json", order)
	}
	if _, ok := raw["server-state.json"]; ok {
		t.Fatalf("archive carries server-state.json")
	}
	// every manifest entry matches the archive byte for byte and carries a sha
	var stored Manifest
	if err := json.Unmarshal(raw[ManifestName], &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Files) != len(m.Files) {
		t.Fatalf("manifest in archive has %d files, want %d", len(stored.Files), len(m.Files))
	}
	for _, fe := range stored.Files {
		data, ok := raw[fe.Path]
		if !ok {
			t.Fatalf("archive is missing %s", fe.Path)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != fe.Sha256 || int64(len(data)) != fe.Bytes {
			t.Errorf("%s: sha/size mismatch in manifest", fe.Path)
		}
	}
}

func TestCreateOptionsLeaveDirectoriesOut(t *testing.T) {
	dir := fixtureDataDir(t)
	out := filepath.Join(t.TempDir(), "backup.tgz")
	m, err := Create(Options{DataDir: dir, Out: out, NoAISessions: true, NoFacts: true, MonitorDays: 0,
		Now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	paths := manifestPaths(m)
	if hasPath(paths, "ai-sessions/s-1.jsonl") || hasPath(paths, "facts/web1.json") {
		t.Errorf("omitted directories still listed: %v", paths)
	}
	if !hasPath(paths, "monitor/web1/raw-2026-11-01.123.jsonl.gz") {
		t.Errorf("--monitor-days 0 must keep every day: %v", paths)
	}
	if strings.Join(m.Omitted, ",") != "ai-sessions,facts" {
		t.Errorf("omitted = %v, want ai-sessions and facts", m.Omitted)
	}
	if m.AISessions != 0 {
		t.Errorf("ai_sessions = %d, want 0 when left out", m.AISessions)
	}
}

func TestRoundTripRestore(t *testing.T) {
	src := fixtureDataDir(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	m, err := Create(Options{DataDir: src, Out: archive, MonitorDays: 30, Version: "0.4.0", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	res, err := Restore(RestoreOptions{Archive: archive, DataDir: dst})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != len(m.Files) {
		t.Fatalf("restored %d files, manifest lists %d", res.Files, len(m.Files))
	}
	if res.AISessions != 2 {
		t.Fatalf("ai_sessions = %d, want 2", res.AISessions)
	}
	if res.MonitorFiles != 3 {
		t.Fatalf("monitor files = %d, want 3 (meta.json, runs.jsonl, one raw day)", res.MonitorFiles)
	}
	// every archived file is back, byte for byte
	for _, fe := range m.Files {
		srcData, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(fe.Path)))
		if err != nil {
			t.Fatal(err)
		}
		dstPath := filepath.Join(dst, filepath.FromSlash(fe.Path))
		dstData, err := os.ReadFile(dstPath)
		if err != nil {
			t.Fatalf("restored tree lacks %s: %v", fe.Path, err)
		}
		if string(srcData) != string(dstData) {
			t.Errorf("%s differs after restore", fe.Path)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(dstPath)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode = %o, want 0600", fe.Path, fi.Mode().Perm())
			}
			dfi, derr := os.Stat(filepath.Dir(dstPath))
			if derr == nil && dfi.IsDir() && filepath.Dir(dstPath) != dst {
				if dfi.Mode().Perm() != 0o700 {
					t.Errorf("directory of %s mode = %o, want 0700", fe.Path, dfi.Mode().Perm())
				}
			}
		}
	}
	// the excluded file is never restored, and the omitted day stays omitted
	if _, err := os.Stat(filepath.Join(dst, "server-state.json")); err == nil {
		t.Errorf("server-state.json was restored")
	}
	if _, err := os.Stat(filepath.Join(dst, "monitor", "web1", "raw-2026-11-01.123.jsonl.gz")); err == nil {
		t.Errorf("an out-of-window monitor day was restored")
	}
}

func TestRestoreRefusesTamperedArchive(t *testing.T) {
	src := fixtureDataDir(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	if _, err := Create(Options{DataDir: src, Out: archive, MonitorDays: 30,
		Now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	raw, _ := readArchiveEntries(t, archive)
	// flip one byte of the vault without touching the manifest
	vault := append([]byte(nil), raw["vault"]...)
	vault[0] ^= 0x20
	raw["vault"] = vault
	tampered := filepath.Join(t.TempDir(), "tampered.tgz")
	craftArchive(t, tampered, raw)
	dst := filepath.Join(t.TempDir(), "restored")
	_, err := Restore(RestoreOptions{Archive: tampered, DataDir: dst})
	if err == nil || !strings.Contains(err.Error(), "vault") {
		t.Fatalf("tampered archive restored: err = %v", err)
	}
	if entries, rerr := os.ReadDir(dst); rerr == nil && len(entries) > 0 {
		t.Fatalf("a refused restore wrote %d entries", len(entries))
	}

	// an extra file the manifest does not list is refused too
	raw2, _ := readArchiveEntries(t, archive)
	raw2["extra.txt"] = []byte("surprise")
	extra := filepath.Join(t.TempDir(), "extra.tgz")
	craftArchive(t, extra, raw2)
	if _, err := Restore(RestoreOptions{Archive: extra, DataDir: filepath.Join(t.TempDir(), "r2")}); err == nil ||
		!strings.Contains(err.Error(), "extra.txt") {
		t.Fatalf("unlisted file was accepted: err = %v", err)
	}

	// a manifest listing server-state.json is refused
	raw3, _ := readArchiveEntries(t, archive)
	var m Manifest
	if err := json.Unmarshal(raw3[ManifestName], &m); err != nil {
		t.Fatal(err)
	}
	state := []byte(`{"devices":{}}`)
	sum := sha256.Sum256(state)
	m.Files = append(m.Files, FileEntry{Path: "server-state.json",
		Sha256: hex.EncodeToString(sum[:]), Bytes: int64(len(state))})
	mj, _ := json.Marshal(m)
	raw3[ManifestName] = mj
	raw3["server-state.json"] = state
	stateArchive := filepath.Join(t.TempDir(), "state.tgz")
	craftArchive(t, stateArchive, raw3)
	if _, err := Restore(RestoreOptions{Archive: stateArchive, DataDir: filepath.Join(t.TempDir(), "r3")}); err == nil ||
		!strings.Contains(err.Error(), "server-state.json") {
		t.Fatalf("archive with server-state.json was accepted: err = %v", err)
	}

	// a newer schema is refused
	raw4, _ := readArchiveEntries(t, archive)
	var m4 Manifest
	if err := json.Unmarshal(raw4[ManifestName], &m4); err != nil {
		t.Fatal(err)
	}
	m4.Schema = SchemaVersion + 1
	mj4, _ := json.Marshal(m4)
	raw4[ManifestName] = mj4
	newer := filepath.Join(t.TempDir(), "newer.tgz")
	craftArchive(t, newer, raw4)
	if _, err := Restore(RestoreOptions{Archive: newer, DataDir: filepath.Join(t.TempDir(), "r4")}); err == nil ||
		!strings.Contains(err.Error(), "schema") {
		t.Fatalf("newer schema was accepted: err = %v", err)
	}

	// a path that escapes the data directory is refused
	raw5, _ := readArchiveEntries(t, archive)
	raw5["../escape.txt"] = []byte("nope")
	escape := filepath.Join(t.TempDir(), "escape.tgz")
	craftArchive(t, escape, raw5)
	if _, err := Restore(RestoreOptions{Archive: escape, DataDir: filepath.Join(t.TempDir(), "r5")}); err == nil {
		t.Fatalf("path traversal was accepted")
	}
}

func TestRestoreRefusesNonEmptyTargetAndInUse(t *testing.T) {
	src := fixtureDataDir(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	if _, err := Create(Options{DataDir: src, Out: archive, MonitorDays: 30,
		Now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	writeFile(t, dst, "existing.txt", "keep me")
	if _, err := Restore(RestoreOptions{Archive: archive, DataDir: dst}); !errors.Is(err, ErrTargetNotEmpty) {
		t.Fatalf("non-empty target: err = %v, want ErrTargetNotEmpty", err)
	}
	if _, err := Restore(RestoreOptions{Archive: archive, DataDir: dst, Force: true}); err != nil {
		t.Fatalf("--force was refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "vault")); err != nil {
		t.Fatalf("--force did not restore the vault: %v", err)
	}

	// a directory holding the single-instance lock is refused, even with --force
	busy := t.TempDir()
	writeFile(t, busy, LockName, "")
	if _, err := Restore(RestoreOptions{Archive: archive, DataDir: busy, Force: true}); !errors.Is(err, ErrInUse) {
		t.Fatalf("in-use target: err = %v, want ErrInUse", err)
	}
	if !InUse(busy) {
		t.Errorf("InUse(%q) = false, want true", busy)
	}
	if InUse(t.TempDir()) {
		t.Errorf("InUse(empty dir) = true, want false")
	}
}

// A data directory with no runbooks/ (or no policies/, no monitor/) still backs
// up: every optional directory is skipped when it is not there.
func TestCreateWithoutOptionalDirectories(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "vault", "CIPHERTEXT")
	out := filepath.Join(t.TempDir(), "backup.tgz")
	m, err := Create(Options{DataDir: dir, Out: out, MonitorDays: 30,
		Now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if got := manifestPaths(m); len(got) != 1 || got[0] != "vault" {
		t.Fatalf("manifest = %v, want only vault", got)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(RestoreOptions{Archive: out, DataDir: dst}); err != nil {
		t.Fatalf("restore of a minimal backup: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(dst, "vault")); err != nil || string(body) != "CIPHERTEXT" {
		t.Fatalf("vault not restored: %q %v", body, err)
	}
}
