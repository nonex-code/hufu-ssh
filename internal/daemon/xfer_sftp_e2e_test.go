package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// xferDeps is a window-less Deps for the transfer commands: the shell's own
// SFTP channel (a fresh one per call — the handler closes what it is given),
// a fixed cwd, and no dialogs.
type xferDeps struct {
	sh  *daemon.Shell
	cwd string
}

func (d *xferDeps) Remote() (xfer.Remote, error) {
	sc, err := d.sh.SFTP()
	if err != nil {
		return nil, err
	}
	return xfer.NewSFTPRemote(sc), nil
}

func (d *xferDeps) RemoteCwd() (string, error)              { return d.cwd, nil }
func (d *xferDeps) AskConflict(string) (xfer.Choice, error) { return xfer.ChoiceOverwrite, nil }
func (d *xferDeps) Confirm(string) (bool, error)            { return true, nil }
func (d *xferDeps) PickSave(string) (string, error)         { return "", xfer.ErrCanceled }
func (d *xferDeps) PickDir() (string, error)                { return "", xfer.ErrCanceled }
func (d *xferDeps) PickRemote(string, []xfer.FileInfo) ([]string, error) {
	return nil, xfer.ErrCanceled
}
func (d *xferDeps) PickLocalFiles() ([]string, error) { return nil, xfer.ErrCanceled }

type xferTerm struct{ out strings.Builder }

func (t *xferTerm) Cols() int     { return 80 }
func (t *xferTerm) Feed(b []byte) { t.out.Write(b) }
func (t *xferTerm) Send(b []byte) {}
func (t *xferTerm) Text() string  { return "" }
func (t *xferTerm) Ask(context.Context, string) (byte, error) {
	return 'y', nil
}

// TestXferOverTheShellsOwnSFTP runs xdn and xup through the real SFTP channel
// of a live shell (issue #2 §8.1): the fake sshd on the other end serves this
// process's filesystem, so the files that come out are checked on disk.
func TestXferOverTheShellsOwnSFTP(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	sh, err := h.srv.OpenShell(ctx, "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	root := t.TempDir()
	deps := &xferDeps{sh: sh, cwd: filepath.ToSlash(root)}
	term := &xferTerm{}

	// xdn: a relative source resolves against the remote cwd, into a local
	// directory that does not exist yet.
	if err := os.WriteFile(filepath.Join(root, "src.txt"), []byte("hello sftp"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, "dl")
	if code := (xfer.Xdn{}).Run(ctx, &termcmd.Invocation{
		Args: []string{"src.txt", filepath.ToSlash(local) + "/"}, Term: term, Env: deps,
	}); code != 0 {
		t.Fatalf("xdn code = %d\n%s", code, term.out.String())
	}
	if got, err := os.ReadFile(filepath.Join(local, "src.txt")); err != nil || string(got) != "hello sftp" {
		t.Fatalf("downloaded %q, %v", got, err)
	}

	// xup: the file back up under a new remote directory, which is created.
	if err := os.WriteFile(filepath.Join(root, "up.txt"), []byte("round trip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := (xfer.Xup{}).Run(ctx, &termcmd.Invocation{
		Args: []string{filepath.Join(root, "up.txt"), "back/"}, Term: term, Env: deps,
	}); code != 0 {
		t.Fatalf("xup code = %d\n%s", code, term.out.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, "back", "up.txt")); err != nil || string(got) != "round trip" {
		t.Fatalf("uploaded %q, %v", got, err)
	}

	// A tree, recursively, through the same channel.
	if err := os.MkdirAll(filepath.Join(root, "tree", "sub", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tree", "sub", "deep.txt"), []byte("deep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := (xfer.Xup{}).Run(ctx, &termcmd.Invocation{
		Args: []string{filepath.Join(root, "tree"), "uploaded/"}, Term: term, Env: deps,
	}); code != 0 {
		t.Fatalf("xup tree code = %d\n%s", code, term.out.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, "uploaded", "tree", "sub", "deep.txt")); err != nil || string(got) != "deep" {
		t.Fatalf("tree upload = %q, %v", got, err)
	}
	if st, err := os.Stat(filepath.Join(root, "uploaded", "tree", "sub", "empty")); err != nil || !st.IsDir() {
		t.Fatalf("the empty directory did not survive: %v %v", st, err)
	}

	// Nothing of the .part files may be left anywhere under the tree.
	err = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, ".part") {
			t.Errorf("left a part file behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
