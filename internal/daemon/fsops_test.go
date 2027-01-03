package daemon

// Tests for the fs_* operations (a session's own SFTP channel, design #117).
// The remote filesystem is this machine's temp directory behind
// xfer.NewLocalRemote, so the five ops run without an SSH host; what is being
// tested is the op layer: arguments, answers, the session gate, the capability
// gate and the audit rows.

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// fsTestServer is a daemon with one session in its registry and a local
// directory standing in for the session's remote filesystem.
func fsTestServer(t *testing.T) (s *Server, root string) {
	t.Helper()
	s = newTestServer(t, nil, "correct-horse")
	newSessionForTest(s, "s-fs", newFakePTY())
	s.fsOpen = func(se *session) (xfer.Remote, error) {
		return xfer.NewLocalRemote(xfer.LocalOptions{}), nil
	}
	return s, t.TempDir()
}

func fsOp(t *testing.T, s *Server, mc *muxConn, op string, args map[string]any) (proto.Response, string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		t.Fatal(err)
	}
	return s.handleFSOp(context.Background(), mc, proto.Request{Op: op, Host: "h1"}, raw)
}

func fsConn(id string, caps ...string) *muxConn {
	if len(caps) == 0 {
		caps = []string{"session"}
	}
	return &muxConn{id: id, dev: wire.DeviceIdentity{ID: "dev-" + id, Name: id, Kind: wire.DeviceCLI, Caps: caps}}
}

func TestFSListStatAndWrites(t *testing.T) {
	s, root := fsTestServer(t)
	mc := fsConn("conn-1")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("bye"), 0o600); err != nil {
		t.Fatal(err)
	}

	// fs_list: the directory's entries, by name, with path/size/mode/is_dir
	list, _ := fsOp(t, s, mc, "fs_list", map[string]any{"session": "s-fs", "path": root})
	if !list.OK {
		t.Fatalf("fs_list = %+v", list)
	}
	if len(list.Files) != 2 {
		t.Fatalf("fs_list returned %d entries, want 2: %+v", len(list.Files), list.Files)
	}
	a, sub := list.Files[0], list.Files[1]
	if a.Name != "a.txt" || sub.Name != "sub" {
		t.Fatalf("entries are not sorted by name: %q, %q", a.Name, sub.Name)
	}
	if a.Size != 5 || a.IsDir || a.Mode == "" || a.Path != path.Join(root, "a.txt") {
		t.Fatalf("entry a.txt = %+v", a)
	}
	if !sub.IsDir || sub.Path != path.Join(root, "sub") {
		t.Fatalf("entry sub = %+v", sub)
	}

	// fs_stat: one entry, for a file and for a directory
	stat, _ := fsOp(t, s, mc, "fs_stat", map[string]any{"session": "s-fs", "path": filepath.Join(root, "a.txt")})
	if !stat.OK || len(stat.Files) != 1 || stat.Files[0].Name != "a.txt" || stat.Files[0].Size != 5 || stat.Files[0].IsDir {
		t.Fatalf("fs_stat of a file = %+v", stat)
	}
	stat, _ = fsOp(t, s, mc, "fs_stat", map[string]any{"session": "s-fs", "path": filepath.Join(root, "sub")})
	if !stat.OK || len(stat.Files) != 1 || !stat.Files[0].IsDir {
		t.Fatalf("fs_stat of a directory = %+v", stat)
	}
	if r, _ := fsOp(t, s, mc, "fs_stat", map[string]any{"session": "s-fs"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("fs_stat without a path = %+v, want usage", r)
	}

	// fs_mkdir: one level, with a Detail naming the session and the device
	mk, detail := fsOp(t, s, mc, "fs_mkdir", map[string]any{"session": "s-fs", "path": filepath.Join(root, "new")})
	if !mk.OK {
		t.Fatalf("fs_mkdir = %+v", mk)
	}
	if fi, err := os.Stat(filepath.Join(root, "new")); err != nil || !fi.IsDir() {
		t.Fatalf("fs_mkdir did not create the directory: %v", err)
	}
	if !strings.Contains(detail, "s-fs") || !strings.Contains(detail, filepath.Join(root, "new")) || !strings.Contains(detail, "dev-conn-1") {
		t.Fatalf("fs_mkdir detail = %q", detail)
	}
	if again, _ := fsOp(t, s, mc, "fs_mkdir", map[string]any{"session": "s-fs", "path": filepath.Join(root, "new")}); again.Error == nil {
		t.Fatalf("fs_mkdir over an existing directory should fail: %+v", again)
	}
	// with all:true the parents come too
	deep := filepath.Join(root, "x", "y", "z")
	if r, _ := fsOp(t, s, mc, "fs_mkdir", map[string]any{"session": "s-fs", "path": deep, "all": true}); !r.OK {
		t.Fatalf("fs_mkdir all = %+v", r)
	}
	if fi, err := os.Stat(deep); err != nil || !fi.IsDir() {
		t.Fatalf("fs_mkdir all did not create the tree: %v", err)
	}

	// fs_rename
	ren, rdetail := fsOp(t, s, mc, "fs_rename", map[string]any{
		"session": "s-fs", "from": filepath.Join(root, "a.txt"), "to": filepath.Join(root, "renamed.txt"),
	})
	if !ren.OK {
		t.Fatalf("fs_rename = %+v", ren)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("fs_rename left the old name behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatalf("fs_rename did not create the new name: %v", err)
	}
	if !strings.Contains(rdetail, "fs_rename") || !strings.Contains(rdetail, "dev-conn-1") {
		t.Fatalf("fs_rename detail = %q", rdetail)
	}

	// fs_rm: a file, then a non-empty tree refused without recursive and
	// removed with it
	if r, _ := fsOp(t, s, mc, "fs_rm", map[string]any{"session": "s-fs", "path": filepath.Join(root, "renamed.txt")}); !r.OK {
		t.Fatalf("fs_rm of a file = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(root, "renamed.txt")); !os.IsNotExist(err) {
		t.Fatalf("fs_rm left the file behind: %v", err)
	}
	if r, _ := fsOp(t, s, mc, "fs_rm", map[string]any{"session": "s-fs", "path": filepath.Join(root, "sub")}); r.Error == nil {
		t.Fatalf("fs_rm of a non-empty directory without recursive should fail: %+v", r)
	}
	rm, rmDetail := fsOp(t, s, mc, "fs_rm", map[string]any{"session": "s-fs", "path": filepath.Join(root, "sub"), "recursive": true})
	if !rm.OK {
		t.Fatalf("fs_rm recursive = %+v", rm)
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); !os.IsNotExist(err) {
		t.Fatalf("fs_rm recursive left the tree behind: %v", err)
	}
	if !strings.Contains(rmDetail, "tree") || !strings.Contains(rmDetail, "dev-conn-1") {
		t.Fatalf("fs_rm detail = %q", rmDetail)
	}

	// errors: a path that is not there
	if r, _ := fsOp(t, s, mc, "fs_list", map[string]any{"session": "s-fs", "path": filepath.Join(root, "nope")}); r.Error == nil {
		t.Fatalf("fs_list of a missing directory = %+v", r)
	}
	if r, _ := fsOp(t, s, mc, "fs_stat", map[string]any{"session": "s-fs", "path": filepath.Join(root, "nope")}); r.Error == nil {
		t.Fatalf("fs_stat of a missing path = %+v", r)
	}
	if r, _ := fsOp(t, s, mc, "fs_rm", map[string]any{"session": "s-fs", "path": filepath.Join(root, "nope")}); r.Error == nil {
		t.Fatalf("fs_rm of a missing path = %+v", r)
	}
}

// Every fs op names a session; a session that is gone answers session_gone
// (exit 1), like the other session ops.
func TestFSOpsNeedASession(t *testing.T) {
	s, root := fsTestServer(t)
	mc := fsConn("conn-1")
	for _, op := range []string{"fs_list", "fs_stat", "fs_rename", "fs_mkdir", "fs_rm"} {
		r, _ := fsOp(t, s, mc, op, map[string]any{
			"session": "s-nope", "path": root, "from": root, "to": root,
		})
		if r.Error == nil || r.Error.Code != "session_gone" {
			t.Errorf("%s on a gone session = %+v, want code session_gone", op, r)
			continue
		}
		if r.ExitCodeFor() != 1 {
			t.Errorf("%s: session_gone exits %d, want 1", op, r.ExitCodeFor())
		}
		// no session argument at all is a usage error, not a gone session
		if u, _ := fsOp(t, s, mc, op, map[string]any{"path": root}); u.Error == nil || u.Error.Code != proto.ErrUsage {
			t.Errorf("%s without a session = %+v, want usage", op, u)
		}
	}
}

// The ops are gated by the shared opcap table: the session capability, and a
// human device (a machine device may not touch a session's files).
func TestFSOpsAreGated(t *testing.T) {
	s, root := fsTestServer(t)
	ctx := context.Background()
	args, err := json.Marshal(map[string]any{"args": map[string]any{"session": "s-fs", "path": root}})
	if err != nil {
		t.Fatal(err)
	}

	reader := &muxConn{id: "conn-r", dev: wire.DeviceIdentity{ID: "d-r", Kind: wire.DeviceCLI, Caps: []string{"read"}}}
	if resp, _ := s.muxDispatch(ctx, reader, "r1", proto.Request{Op: "fs_list"}, args); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("fs_list without the session cap = %+v, want blocked", resp)
	}
	machine := &muxConn{id: "conn-m", dev: wire.DeviceIdentity{ID: "d-m", Kind: wire.DeviceMCP, Caps: []string{"session", "read"}}}
	for _, op := range []string{"fs_list", "fs_stat", "fs_mkdir", "fs_rm", "fs_rename"} {
		if resp, _ := s.muxDispatch(ctx, machine, "rm", proto.Request{Op: op}, args); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
			t.Fatalf("%s for a machine device = %+v, want blocked", op, resp)
		}
	}
	human := fsConn("conn-h")
	if resp, _ := s.muxDispatch(ctx, human, "r2", proto.Request{Op: "fs_list", Host: "h1"}, args); resp.Error != nil || !resp.OK {
		t.Fatalf("fs_list for a human device with the session cap = %+v (%v)", resp.Error, resp.Error)
	}
}

// The three ops that change the remote filesystem leave one audit row each,
// with the session, the path and the device in its Detail; a listing leaves
// the ordinary request row and no Detail.
func TestFSAuditRecordsWritesWithDevice(t *testing.T) {
	s, root := fsTestServer(t)
	mc := pipeConn(t, "conn-1", "dev-a", "t-cli")
	ctx := context.Background()
	raw := func(args map[string]any) json.RawMessage {
		b, err := json.Marshal(map[string]any{"args": args})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	s.serveMuxRequest(ctx, mc, "r1", proto.Request{Op: "fs_list", Host: "h1"},
		raw(map[string]any{"session": "s-fs", "path": root}))
	s.serveMuxRequest(ctx, mc, "r2", proto.Request{Op: "fs_mkdir", Host: "h1"},
		raw(map[string]any{"session": "s-fs", "path": filepath.Join(root, "d1")}))
	s.serveMuxRequest(ctx, mc, "r3", proto.Request{Op: "fs_rename", Host: "h1"},
		raw(map[string]any{"session": "s-fs", "from": filepath.Join(root, "d1"), "to": filepath.Join(root, "d2")}))
	s.serveMuxRequest(ctx, mc, "r4", proto.Request{Op: "fs_rm", Host: "h1"},
		raw(map[string]any{"session": "s-fs", "path": filepath.Join(root, "d2")}))

	text, err := os.ReadFile(s.audit.path)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	counts := map[string]int{}
	details := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(text)), "\n") {
		if line == "" {
			continue
		}
		var e auditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		counts[e.Op]++
		details[e.Op] = e.Detail
	}
	for _, op := range []string{"fs_list", "fs_mkdir", "fs_rename", "fs_rm"} {
		if counts[op] != 1 {
			t.Fatalf("audit rows for %s = %d, want 1 (%v)", op, counts[op], counts)
		}
	}
	for _, op := range []string{"fs_mkdir", "fs_rename", "fs_rm"} {
		d := details[op]
		if !strings.Contains(d, "s-fs") || !strings.Contains(d, "dev-a (t-cli)") || !strings.Contains(d, root) {
			t.Fatalf("%s audit Detail = %q, want the session, the path and the device", op, d)
		}
	}
	if details["fs_list"] != "" {
		t.Fatalf("a listing wrote a Detail: %q", details["fs_list"])
	}
}
