package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestProtocolTransferLargeFileWithChecksum keeps the SHA256 contract on a file
// big enough to span many SFTP packets, in both directions.
func TestProtocolTransferLargeFileWithChecksum(t *testing.T) {
	h := newHarness(t)
	body := bytes.Repeat([]byte("hufu-ssh large file payload "), 80000) // ~2 MB
	src := filepath.Join(h.workDir, "large.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "large.bin"))

	up := h.call(t, proto.Request{
		Op: proto.OpUpload, Host: "local", Local: src, Remote: remote,
		Mkdir: true, Verify: true,
	})
	if !up.OK || up.Error != nil {
		t.Fatalf("upload failed: %+v", up)
	}
	if up.Bytes != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", up.Bytes, len(body))
	}
	if up.Sha256 != shaOf(body) {
		t.Fatalf("sha = %s, want %s", up.Sha256, shaOf(body))
	}

	dst := filepath.Join(h.workDir, "large.back.bin")
	down := h.call(t, proto.Request{
		Op: proto.OpDownload, Host: "local", Remote: remote, Local: dst, Verify: true,
	})
	if !down.OK || down.Error != nil {
		t.Fatalf("download failed: %+v", down)
	}
	if down.Sha256 != shaOf(body) {
		t.Fatalf("download sha = %s", down.Sha256)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("downloaded content differs (%d bytes, %v)", len(got), err)
	}
}

// TestProtocolTransferResumesPartialFiles is the "breakpoint" case: a transfer
// interrupted at 1 KB must continue, and the checksum must describe the whole
// file rather than just the resumed tail. Resume is automatic; it is only taken
// when the destination is a verified prefix of the source.
func TestProtocolTransferResumesPartialFiles(t *testing.T) {
	h := newHarness(t)
	body := bytes.Repeat([]byte("resume-me-"), 4000)
	src := filepath.Join(h.workDir, "resume.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "resume.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), body[:1000], 0o600); err != nil {
		t.Fatal(err)
	}

	up := h.call(t, proto.Request{
		Op: proto.OpUpload, Host: "local", Local: src, Remote: remote,
		Verify: true,
	})
	if !up.OK || up.Error != nil {
		t.Fatalf("resumed upload failed: %+v", up)
	}
	if up.Bytes != int64(len(body)) {
		t.Fatalf("resumed upload reported %d bytes, want %d", up.Bytes, len(body))
	}
	if up.Sha256 != shaOf(body) {
		t.Fatalf("resumed upload sha = %s, want %s", up.Sha256, shaOf(body))
	}
	got, err := os.ReadFile(filepath.FromSlash(remote))
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("remote content after resume differs (%d bytes, %v)", len(got), err)
	}

	// Download resume: the local file already holds the first 1500 bytes.
	dst := filepath.Join(h.workDir, "resume.back.bin")
	if err := os.WriteFile(dst, body[:1500], 0o600); err != nil {
		t.Fatal(err)
	}
	down := h.call(t, proto.Request{
		Op: proto.OpDownload, Host: "local", Remote: remote, Local: dst,
		Verify: true,
	})
	if !down.OK || down.Error != nil {
		t.Fatalf("resumed download failed: %+v", down)
	}
	if down.Bytes != int64(len(body)) || down.Sha256 != shaOf(body) {
		t.Fatalf("resumed download = %d bytes, sha %s", down.Bytes, down.Sha256)
	}
	got, err = os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("local content after resume differs (%d bytes, %v)", len(got), err)
	}
}

func TestFilesDirectoryTransferFilter(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.txt":      "aaaa",
		"b.log":      "bb",
		"secret.txt": "no",
		"sub/c.txt":  "ccccc",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(src, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "filtered"))
	n, moved, err := f.UploadDir(ctx, src, remote, daemon.Transfer{
		Retries: 1,
		Filter:  daemon.FileFilter{Include: []string{"txt"}, Exclude: []string{"secret.txt"}},
	})
	if err != nil {
		t.Fatalf("filtered upload: %v", err)
	}
	if n != 2 || moved != 9 { // a.txt + sub/c.txt
		t.Fatalf("uploaded %d files, %d bytes", n, moved)
	}
	for _, rel := range []string{"a.txt", "sub/c.txt"} {
		if _, err := os.Stat(filepath.Join(filepath.FromSlash(remote), filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s missing: %v", rel, err)
		}
	}
	for _, rel := range []string{"b.log", "secret.txt"} {
		if _, err := os.Stat(filepath.Join(filepath.FromSlash(remote), filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("%s should have been filtered out", rel)
		}
	}

	dst := filepath.Join(t.TempDir(), "back")
	n, moved, err = f.DownloadDir(ctx, remote, dst, daemon.Transfer{
		Filter: daemon.FileFilter{Include: []string{"log"}},
	})
	if err != nil {
		t.Fatalf("filtered download: %v", err)
	}
	// The filtered tree has no .log files, so nothing is copied.
	if n != 0 || moved != 0 {
		t.Fatalf("downloaded %d files, %d bytes", n, moved)
	}
}

func TestTransferWritesAuditEntries(t *testing.T) {
	h := newHarness(t)
	src := filepath.Join(h.workDir, "audit.txt")
	if err := os.WriteFile(src, []byte("audit me"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "audit.txt"))
	up := h.call(t, proto.Request{Op: proto.OpUpload, Host: "local", Local: src, Remote: remote})
	if !up.OK {
		t.Fatalf("upload failed: %+v", up)
	}
	dst := filepath.Join(h.workDir, "audit.back.txt")
	down := h.call(t, proto.Request{Op: proto.OpDownload, Host: "local", Remote: remote, Local: dst})
	if !down.OK {
		t.Fatalf("download failed: %+v", down)
	}

	b, err := os.ReadFile(h.cfg.Defaults.AuditLog)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	log := string(b)
	for _, want := range []string{`"op":"upload"`, `"op":"download"`, `"host":"local"`} {
		if !strings.Contains(log, want) {
			t.Fatalf("audit log missing %s:\n%s", want, log)
		}
	}
}

// A destination that is not a prefix of the source must never be continued. The
// old size-only check spliced a stale/foreign partial file into the upload,
// reported success and left the remote file corrupt. Resume is daemon behaviour
// now, so this holds for a plain request with no verify flag.
func TestProtocolUploadDoesNotSpliceAMismatchedPrefix(t *testing.T) {
	h := newHarness(t)
	body := bytes.Repeat([]byte("good"), 1000) // 4 KB
	src := filepath.Join(h.workDir, "splice.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "splice.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), bytes.Repeat([]byte("X"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}

	up := h.call(t, proto.Request{Op: proto.OpUpload, Host: "local", Local: src, Remote: remote})
	if !up.OK || up.Error != nil {
		t.Fatalf("upload failed: %+v", up)
	}
	if up.Bytes != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", up.Bytes, len(body))
	}
	if up.Sha256 != shaOf(body) {
		t.Fatalf("upload sha = %s, want %s", up.Sha256, shaOf(body))
	}
	got, err := os.ReadFile(filepath.FromSlash(remote))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("remote file was spliced: %d bytes, prefix %q", len(got), got[:8])
	}
}

// The download half: a local file that is not a prefix of the remote file must
// be rewritten, not appended to.
func TestProtocolDownloadDoesNotSpliceAMismatchedPrefix(t *testing.T) {
	h := newHarness(t)
	body := bytes.Repeat([]byte("good"), 1000)
	src := filepath.Join(h.workDir, "splice-down.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "splice-down.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), body, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(h.workDir, "splice-down.back.bin")
	if err := os.WriteFile(dst, bytes.Repeat([]byte("X"), 1500), 0o600); err != nil {
		t.Fatal(err)
	}

	down := h.call(t, proto.Request{Op: proto.OpDownload, Host: "local", Remote: remote, Local: dst})
	if !down.OK || down.Error != nil {
		t.Fatalf("download failed: %+v", down)
	}
	if down.Sha256 != shaOf(body) {
		t.Fatalf("download sha = %s, want %s", down.Sha256, shaOf(body))
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("local file was spliced: %d bytes, prefix %q", len(got), got[:8])
	}
}

// The window's bulk transfer hardcodes Transfer{Resume: true}; that path has to
// verify the prefix too.
func TestFilesUploadDoesNotSpliceAMismatchedPrefix(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	body := bytes.Repeat([]byte("good"), 1000)
	src := filepath.Join(h.workDir, "files-splice.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "files-splice.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), bytes.Repeat([]byte("X"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := f.Upload(ctx, src, remote, daemon.Transfer{Resume: true, Retries: 1})
	if err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if n != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", n, len(body))
	}
	got, err := os.ReadFile(filepath.FromSlash(remote))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("remote file was spliced: %d bytes, prefix %q", len(got), got[:8])
	}
}

func TestFilesDownloadDoesNotSpliceAMismatchedPrefix(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	body := bytes.Repeat([]byte("good"), 1000)
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "files-splice-down.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), body, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "files-splice-down.back.bin")
	if err := os.WriteFile(dst, bytes.Repeat([]byte("X"), 1500), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := f.Download(ctx, remote, dst, daemon.Transfer{Resume: true, Retries: 1}); err != nil {
		t.Fatalf("download failed: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("local file was spliced: %d bytes, prefix %q", len(got), got[:8])
	}
}

// A verified prefix still resumes: the retry after a dropped channel must not
// re-send the whole file, or resume would be pointless.
func TestFilesResumeUsesAVerifiedPrefix(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	body := bytes.Repeat([]byte("resume-"), 1000)
	src := filepath.Join(h.workDir, "files-resume.bin")
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(t.TempDir(), "files-resume.bin"))
	if err := os.WriteFile(filepath.FromSlash(remote), body[:700], 0o600); err != nil {
		t.Fatal(err)
	}

	var first int64 = -1
	n, err := f.Upload(ctx, src, remote, daemon.Transfer{
		Resume:  true,
		Retries: 1,
		Progress: func(done, _ int64) {
			if first < 0 {
				first = done
			}
		},
	})
	if err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if first != 700 {
		t.Fatalf("the verified prefix was not resumed: first progress = %d, want 700", first)
	}
	if n != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", n, len(body))
	}
}
