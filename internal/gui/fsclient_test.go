package gui

import (
	"context"
	"sync"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// TestFSClientOverMux: the remote file browser is the fs_* family now, and
// every op carries the tab's session id (the SFTP channel rides the shell's
// connection). The host-keyed upload/download stream their progress on the
// request's xfer stream.
func TestFSClientOverMux(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	rc := attachTestServer(t, a, f.ep)
	cli := newFsClient(rc, "prod", "s-test1")

	// Home is the server's fs_home answer (the workdir, else the login home).
	if got := cli.Home(); got != "/home/ops" {
		t.Fatalf("Home = %q, want the fs_home answer /home/ops", got)
	}
	if c, _ := f.callFor("fs_home"); c.Args["session"] != "s-test1" {
		t.Fatalf("fs_home args = %v, want the session", c.Args)
	}

	entries, err := cli.List("/home")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "a.txt" || entries[0].Dir || entries[0].Size != 10 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].ModTime.Year() != 2027 {
		t.Fatalf("mod time = %v", entries[0].ModTime)
	}
	if !entries[1].Dir {
		t.Fatalf("a directory entry is not marked as one: %+v", entries[1])
	}
	call, _ := f.callFor("fs_list")
	if call.Args["session"] != "s-test1" || call.Args["path"] != "/home" {
		t.Fatalf("fs_list args = %v, want session + path", call.Args)
	}

	if err := cli.Mkdir("/home/new"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if c, _ := f.callFor("fs_mkdir"); c.Args["session"] != "s-test1" || c.Args["path"] != "/home/new" {
		t.Fatalf("fs_mkdir args = %v", c.Args)
	}
	if err := cli.Rename("/home/a.txt", "/home/b.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if c, _ := f.callFor("fs_rename"); c.Args["from"] != "/home/a.txt" || c.Args["to"] != "/home/b.txt" {
		t.Fatalf("fs_rename args = %v", c.Args)
	}
	if err := cli.Remove("/home/dir", true); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if c, _ := f.callFor("fs_rm"); c.Args["recursive"] != true || c.Args["path"] != "/home/dir" {
		t.Fatalf("fs_rm args = %v", c.Args)
	}

	// A single file is the host-keyed upload op, and its progress arrives on
	// the request's xfer stream (40 of 100 in the fake).
	var mu sync.Mutex
	var lastDone, lastTotal int64
	n, err := cli.Upload(context.Background(), "/tmp/a", "/home/a.txt", agent.Transfer{
		Progress: func(done, total int64) {
			mu.Lock()
			lastDone, lastTotal = done, total
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if n != 100 {
		t.Fatalf("Upload bytes = %d, want 100", n)
	}
	waitUntil(t, "the xfer progress to reach the callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastDone == 40 && lastTotal == 100
	})
	up, _ := f.callFor("upload")
	if up.Args["host"] != nil {
		// host is a proto.Request field of the request line, not an arg
		t.Fatalf("upload args = %v", up.Args)
	}

	// A directory goes through the session-carried upload_dir.
	files, bytes, err := cli.UploadDir(context.Background(), "/tmp/tree", "/home/tree", agent.Transfer{})
	if err != nil {
		t.Fatalf("UploadDir: %v", err)
	}
	if files != 2 || bytes != 20 {
		t.Fatalf("UploadDir = %d files, %d bytes; want 2 / 20", files, bytes)
	}
	if c, _ := f.callFor("upload_dir"); c.Args["session"] != "s-test1" || c.Args["local"] != "/tmp/tree" || c.Args["path"] != "/home/tree" {
		t.Fatalf("upload_dir args = %v", c.Args)
	}

	// The tunnels: forward_start answers the id the handle stops.
	fw, err := a.openForward(context.Background(), "prod", "local", "127.0.0.1:8080", "10.0.0.5:80")
	if err != nil {
		t.Fatalf("openForward: %v", err)
	}
	if fw.ID() != "fw-1" || fw.Kind() != "local" || fw.Listen() != "127.0.0.1:8080" || fw.Target() != "10.0.0.5:80" {
		t.Fatalf("forward handle = %+v", fw)
	}
	if c, _ := f.callFor("forward_start"); c.Args["host"] != "prod" || c.Args["listen"] != "127.0.0.1:8080" {
		t.Fatalf("forward_start args = %v", c.Args)
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("forward Close: %v", err)
	}
	if c, _ := f.callFor("forward_stop"); c.Args["forward_id"] != "fw-1" {
		t.Fatalf("forward_stop args = %v", c.Args)
	}
}
