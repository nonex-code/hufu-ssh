package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// writeTree writes one file under dir and returns its path.
func writeTree(t *testing.T, dir, rel, body string) string {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

// backupFixture builds a small data directory to archive.
func backupFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, "server.json", `{"schema":1,"server_id":"srv-9"}`)
	writeTree(t, dir, "server-state.json", `{"devices":{}}`)
	writeTree(t, dir, "vault", "CIPHERTEXT")
	writeTree(t, dir, "audit.log", `{"ts":"2027-01-01T00:00:00Z","op":"exec","ok":true,"duration_ms":1}`+"\n")
	writeTree(t, dir, "ai-sessions/s-1.jsonl", `{"role":"user"}`+"\n")
	writeTree(t, dir, "facts/web1.json", `{"host":"web1"}`)
	writeTree(t, dir, "runbooks/my-flow.json", `{"id":"my-flow"}`)
	writeTree(t, dir, "monitor/web1/raw-2027-01-01.7.jsonl.gz", "raw")
	return dir
}

type backupCLIOut struct {
	OK        bool   `json:"ok"`
	Action    string `json:"action"`
	Archive   string `json:"archive"`
	DataDir   string `json:"data_dir"`
	Note      string `json:"note"`
	Files     int    `json:"files"`
	AISess    int    `json:"ai_sessions"`
	Monitor   int    `json:"monitor_files"`
	ServerKey string `json:"server_key"`
	Warning   string `json:"warning"`
	Error     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Manifest *struct {
		Schema   int      `json:"schema"`
		Excluded []string `json:"excluded"`
		Omitted  []string `json:"omitted"`
		Files    []struct {
			Path string `json:"path"`
		} `json:"files"`
	} `json:"manifest"`
}

func runBackupCLI(t *testing.T, args ...string) (int, backupCLIOut, string) {
	t.Helper()
	code, out := captureStdout(t, func() int { return run(append([]string{"server"}, args...)) })
	var got backupCLIOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	return code, got, out
}

func TestServerBackupRestoreCLI(t *testing.T) {
	src := backupFixture(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")

	code, got, _ := runBackupCLI(t, "backup", "--data-dir", src, "--out", archive)
	if code != 0 || !got.OK || got.Action != "server backup" {
		t.Fatalf("backup: exit=%d ok=%v action=%q err=%+v", code, got.OK, got.Action, got.Error)
	}
	if got.Manifest == nil || got.Manifest.Schema != 1 {
		t.Fatalf("manifest missing or schema wrong: %+v", got.Manifest)
	}
	if len(got.Manifest.Excluded) != 1 || got.Manifest.Excluded[0] != "server-state.json" {
		t.Fatalf("excluded = %v", got.Manifest.Excluded)
	}

	dst := filepath.Join(t.TempDir(), "restored")
	code, res, _ := runBackupCLI(t, "restore", archive, "--data-dir", dst)
	if code != 0 || !res.OK || res.Action != "server restore" {
		t.Fatalf("restore: exit=%d ok=%v err=%+v", code, res.OK, res.Error)
	}
	if res.AISess != 1 || res.Monitor != 1 || res.Files == 0 {
		t.Fatalf("restore counts: ai=%d monitor=%d files=%d", res.AISess, res.Monitor, res.Files)
	}
	if !strings.Contains(res.Note, "ai-sessions (1") || !strings.Contains(res.Note, "monitor/") {
		t.Fatalf("note does not say what was restored: %q", res.Note)
	}
	if !strings.Contains(res.ServerKey, "server.key") || !strings.Contains(res.ServerKey, "pair again") {
		t.Fatalf("restore output does not say what the backup leaves out: %q", res.ServerKey)
	}
	body, err := os.ReadFile(filepath.Join(dst, "vault"))
	if err != nil || string(body) != "CIPHERTEXT" {
		t.Fatalf("vault not restored: %q %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "server-state.json")); err == nil {
		if body, err := os.ReadFile(filepath.Join(dst, "runbooks", "my-flow.json")); err != nil || string(body) != `{"id":"my-flow"}` {
			t.Fatalf("runbooks not restored: %q %v", body, err)
		}
		t.Fatalf("server-state.json was restored")
	}
}

func TestServerBackupCLIOptions(t *testing.T) {
	src := backupFixture(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	code, got, _ := runBackupCLI(t, "backup", "--data-dir", src, "--out", archive,
		"--no-ai-sessions", "--no-facts", "--monitor-days", "0")
	if code != 0 || !got.OK {
		t.Fatalf("backup: exit=%d err=%+v", code, got.Error)
	}
	if got.AISess != 0 {
		t.Fatalf("ai_sessions = %d, want 0", got.AISess)
	}
	if got.Manifest == nil || strings.Join(got.Manifest.Omitted, ",") != "ai-sessions,facts" {
		t.Fatalf("omitted = %+v", got.Manifest)
	}
	for _, f := range got.Manifest.Files {
		if strings.HasPrefix(f.Path, "ai-sessions/") || strings.HasPrefix(f.Path, "facts/") {
			t.Errorf("omitted file archived: %s", f.Path)
		}
	}

	// usage errors
	usage := [][]string{
		{"server", "backup", "--data-dir", src}, // no --out
		{"server", "backup", "--data-dir", src, "--out", archive, "--nope", "1"},
		{"server", "backup", "--data-dir", src, "--out", archive, "--monitor-days", "-1"},
		{"server", "backup", "--data-dir", src, "--out", archive, "extra"},
		{"server", "restore"},          // no archive
		{"server", "restore", archive}, // no --data-dir
	}
	for _, args := range usage {
		code, out := captureStdout(t, func() int { return run(args) })
		if code != 1 {
			t.Errorf("%v: exit = %d, want 1 (%s)", args, code, out)
		}
		var got backupCLIOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Errorf("%v: not one JSON object: %v (%q)", args, err, out)
			continue
		}
		if got.OK || got.Error == nil || got.Error.Code != "usage" {
			t.Errorf("%v: got ok=%v err=%+v, want usage", args, got.OK, got.Error)
		}
	}
}

func TestServerRestoreCLIRefusals(t *testing.T) {
	src := backupFixture(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	if code, got, _ := runBackupCLI(t, "backup", "--data-dir", src, "--out", archive); code != 0 || !got.OK {
		t.Fatalf("backup failed: %d %+v", code, got.Error)
	}

	// a non-empty target needs --force
	busy := t.TempDir()
	writeTree(t, busy, "keep.txt", "keep")
	code, got, _ := runBackupCLI(t, "restore", archive, "--data-dir", busy)
	if code != 1 || got.OK || got.Error == nil || got.Error.Code != "config" {
		t.Fatalf("non-empty target: exit=%d ok=%v err=%+v", code, got.OK, got.Error)
	}
	if code, got, _ := runBackupCLI(t, "restore", archive, "--data-dir", busy, "--force"); code != 0 || !got.OK {
		t.Fatalf("--force was refused: exit=%d err=%+v", code, got.Error)
	}

	// a directory holding the server's single-instance lock is refused (exit 5)
	locked := t.TempDir()
	writeTree(t, locked, "agent.lock", "")
	code, got, _ = runBackupCLI(t, "restore", archive, "--data-dir", locked, "--force")
	if code != 5 || got.OK || got.Error == nil || got.Error.Code != "blocked" {
		t.Fatalf("in-use target: exit=%d ok=%v err=%+v, want blocked/5", code, got.OK, got.Error)
	}

	// an archive that is not one of ours is refused, not half extracted
	bogus := filepath.Join(t.TempDir(), "bogus.tgz")
	if err := os.WriteFile(bogus, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	code, got, _ = runBackupCLI(t, "restore", bogus, "--data-dir", dst)
	if code != 1 || got.OK || got.Error == nil || got.Error.Code != "config" {
		t.Fatalf("bogus archive: exit=%d ok=%v err=%+v", code, got.OK, got.Error)
	}
	if entries, err := os.ReadDir(dst); err == nil && len(entries) > 0 {
		t.Fatalf("bogus archive wrote %d entries", len(entries))
	}
}

// TestServerRestoreCLIEndpointGuard: a server answering on the endpoint while
// the restore target already looks like a data directory is refused; a fresh
// target is never refused, and --force goes through with a warning.
func TestServerRestoreCLIEndpointGuard(t *testing.T) {
	src := backupFixture(t)
	archive := filepath.Join(t.TempDir(), "backup.tgz")
	if code, got, _ := runBackupCLI(t, "backup", "--data-dir", src, "--out", archive); code != 0 || !got.OK {
		t.Fatalf("backup failed: %d %+v", code, got.Error)
	}
	old := endpointAlive
	endpointAlive = func(ipc.Endpoint) bool { return true }
	t.Cleanup(func() { endpointAlive = old })

	liveDir := t.TempDir()
	writeTree(t, liveDir, "vault", "OLD-CIPHERTEXT")
	code, got, _ := runBackupCLI(t, "restore", archive, "--data-dir", liveDir)
	if code != 5 || got.OK || got.Error == nil || got.Error.Code != "blocked" {
		t.Fatalf("live endpoint + data dir: exit=%d ok=%v err=%+v, want blocked/5", code, got.OK, got.Error)
	}
	if body, _ := os.ReadFile(filepath.Join(liveDir, "vault")); string(body) != "OLD-CIPHERTEXT" {
		t.Fatalf("blocked restore changed the vault: %q", body)
	}

	code, got, _ = runBackupCLI(t, "restore", archive, "--data-dir", liveDir, "--force")
	if code != 0 || !got.OK || got.Warning == "" {
		t.Fatalf("--force with live endpoint: exit=%d ok=%v warning=%q err=%+v", code, got.OK, got.Warning, got.Error)
	}
	if body, _ := os.ReadFile(filepath.Join(liveDir, "vault")); string(body) != "CIPHERTEXT" {
		t.Fatalf("forced restore did not write the vault: %q", body)
	}

	// a fresh target is not refused: nothing there can belong to a running server
	fresh := filepath.Join(t.TempDir(), "brand-new")
	code, got, _ = runBackupCLI(t, "restore", archive, "--data-dir", fresh)
	if code != 0 || !got.OK || got.Warning != "" {
		t.Fatalf("fresh target with live endpoint: exit=%d ok=%v warning=%q err=%+v", code, got.OK, got.Warning, got.Error)
	}

	// with the endpoint quiet the same data-looking target restores quietly
	endpointAlive = func(ipc.Endpoint) bool { return false }
	quiet := t.TempDir()
	writeTree(t, quiet, "vault", "OLD")
	code, got, _ = runBackupCLI(t, "restore", archive, "--data-dir", quiet, "--force")
	if code != 0 || !got.OK || got.Warning != "" {
		t.Fatalf("quiet endpoint: exit=%d ok=%v warning=%q err=%+v", code, got.OK, got.Warning, got.Error)
	}
}
