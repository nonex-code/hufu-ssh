package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/backup"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/version"
)

// backupUsage and restoreUsage are the one-line reminders printed with a usage
// error.
const (
	backupUsage  = "usage: hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions] [--no-facts] [--monitor-days N]"
	restoreUsage = "usage: hufu-ssh server restore FILE --data-dir DIR [--force]"
)

// cmdServerBackupRestore routes "server backup" and "server restore" — the two
// subcommands that move a data directory between machines (design #130, #186).
// Everything else under "server" stays with the other files that own it, so
// main.go only has to ask this question first.
func cmdServerBackupRestore(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "backup":
		return cmdServerBackup(args[1:]), true
	case "restore":
		return cmdServerRestore(args[1:]), true
	}
	return 0, false
}

// cmdServerBackup is "hufu-ssh server backup --out FILE ...".
//
// It packs server.json, the vault as ciphertext (so no master passphrase is
// ever needed), audit.log and its archives, policies/, ops-status.json,
// scheduler/, ai-sessions/ (--no-ai-sessions leaves it out), facts/
// (--no-facts), monitor/ (--monitor-days N, default 30, 0 = all) and
// MANIFEST.json. server-state.json is never carried: it is disposable runtime
// state.
func cmdServerBackup(args []string) int {
	const op = "server backup"
	f, err := parseFlags(args, map[string]bool{
		"out": true, "data-dir": true,
		"no-ai-sessions": false, "no-facts": false, "monitor-days": true,
	})
	if err != nil {
		return failResp(op, proto.ErrUsage, err.Error()+"\n"+backupUsage)
	}
	if len(f.pos) > 0 {
		return failResp(op, proto.ErrUsage, fmt.Sprintf("unexpected argument %q\n%s", f.pos[0], backupUsage))
	}
	out := strings.TrimSpace(f.str("out", ""))
	if out == "" {
		return failResp(op, proto.ErrUsage, "--out is required\n"+backupUsage)
	}
	days := 30
	if v := strings.TrimSpace(f.str("monitor-days", "")); v != "" {
		n, cerr := strconv.Atoi(v)
		if cerr != nil || n < 0 {
			return failResp(op, proto.ErrUsage, "--monitor-days must be a non-negative number (0 keeps every day)")
		}
		days = n
	}
	dir, err := backupDataDir(f)
	if err != nil {
		return failResp(op, proto.ErrConfig, err.Error())
	}
	m, err := backup.Create(backup.Options{
		DataDir: dir, Out: out,
		NoAISessions: f.bool("no-ai-sessions"), NoFacts: f.bool("no-facts"),
		MonitorDays: days, Version: version.Value,
	})
	if err != nil {
		return failResp(op, proto.ErrConfig, err.Error())
	}
	size := int64(0)
	if fi, serr := os.Stat(out); serr == nil {
		size = fi.Size()
	}
	return writeJSONLine(map[string]any{
		"ok": true, "action": op, "archive": out, "bytes": size,
		"files": len(m.Files), "manifest": m,
	})
}

// cmdServerRestore is "hufu-ssh server restore FILE --data-dir DIR [--force]".
//
// Restoring refuses a directory a server is using, refuses a non-empty target
// without --force, checks every file's sha256 against MANIFEST.json before a
// byte is written, and rebuilds the tree with 0700 directories and 0600 files.
// It never starts a server: the vault is unlocked by the next `serve`.
func cmdServerRestore(args []string) int {
	const op = "server restore"
	f, err := parseFlags(args, map[string]bool{"data-dir": true, "force": false, "endpoint": true})
	if err != nil {
		return failResp(op, proto.ErrUsage, err.Error()+"\n"+restoreUsage)
	}
	if len(f.pos) != 1 {
		return failResp(op, proto.ErrUsage, restoreUsage)
	}
	dir := strings.TrimSpace(f.str("data-dir", ""))
	if dir == "" {
		return failResp(op, proto.ErrUsage, "--data-dir is required\n"+restoreUsage)
	}
	// A server answering on the default endpoint while we restore into the
	// default data directory would keep writing to files we are replacing.
	if ep, eerr := endpointFor(f); eerr == nil && sameDir(dir, defaultDataDir()) && endpointAlive(ep) {
		return failResp(op, proto.ErrBlocked,
			"a server is answering on the endpoint: stop it before restoring into its data directory")
	}
	res, err := backup.Restore(backup.RestoreOptions{Archive: f.pos[0], DataDir: dir, Force: f.bool("force")})
	if err != nil {
		switch {
		case errors.Is(err, backup.ErrInUse):
			return failResp(op, proto.ErrBlocked, err.Error())
		case errors.Is(err, backup.ErrTargetNotEmpty):
			return failResp(op, proto.ErrConfig, err.Error())
		default:
			return failResp(op, proto.ErrConfig, err.Error())
		}
	}
	return writeJSONLine(map[string]any{
		"ok": true, "action": op, "archive": f.pos[0], "data_dir": dir,
		"files": res.Files, "monitor_files": res.MonitorFiles, "ai_sessions": res.AISessions,
		"manifest": res.Manifest,
		"note": fmt.Sprintf("includes ai-sessions (%d conversations) and monitor/ (%d files, raw remote output kept as the daemon wrote it)",
			res.AISessions, res.MonitorFiles),
	})
}

// backupDataDir resolves --data-dir, defaulting to ~/.hufu-ssh like every other
// server subcommand.
func backupDataDir(f *flags) (string, error) {
	if d := strings.TrimSpace(f.str("data-dir", "")); d != "" {
		return d, nil
	}
	return appdir.Dir()
}

// defaultDataDir is the data directory a server uses when nobody names one;
// the restore guard compares the target against it.
func defaultDataDir() string {
	d, err := appdir.Dir()
	if err != nil {
		return ""
	}
	return d
}

func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return strings.EqualFold(aa, bb)
}

// endpointAlive reports whether something answers a dial on ep. It is a
// variable so a test can stub it; the real one waits at most 300 ms.
var endpointAlive = func(ep ipc.Endpoint) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	conn, err := ep.Dial(ctx)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
