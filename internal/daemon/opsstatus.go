package daemon

// ops_status_get / ops_status_save: the ops workbench's per-host memory
// (~/.hufu-ssh/ops-status.json — each host's last checkup conclusion, its
// recent actions, the history of its checkups and the last run of each
// scene), which internal/gui used to read and write in-process.
//
// The document is opaque to the daemon: it is the window's own JSON shape
// (version 3, with the older shapes migrated by the window when it loads it).
// Saving one is admin: it writes server-side state, and a paired ai/mcp device
// never holds admin.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// opsStatusEmpty is the document ops_status_get answers with when no file
// exists yet (or the file holds no JSON object): the window's empty state.
const opsStatusEmpty = `{"version":3,"hosts":{},"scenes":{}}`

// opsStatusMaxBytes bounds one ops_status_save payload.
const opsStatusMaxBytes = 8 << 20

// opsStatusPath is ~/.hufu-ssh/ops-status.json, the same file internal/gui's
// opsStore reads and writes.
func opsStatusPath() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ops-status.json"), nil
}

// handleOpsStatusOp answers ops_status_get and ops_status_save.
func (s *Server) handleOpsStatusOp(req proto.Request) proto.Response {
	path, err := opsStatusPath()
	if err != nil {
		return fail(proto.ErrConfig, "ops status: "+err.Error(), req.Host)
	}
	if req.Op == proto.OpOpsStatusGet {
		data, rerr := os.ReadFile(path)
		if rerr != nil || !isJSONObject(data) {
			// A missing or unreadable file is the empty state, never an
			// error: that is what the window's own load does.
			return proto.Response{OK: true, Host: req.Host, Data: json.RawMessage(opsStatusEmpty)}
		}
		return proto.Response{OK: true, Host: req.Host, Data: json.RawMessage(data)}
	}

	// ops_status_save
	data := []byte(strings.TrimSpace(string(req.Args)))
	if len(data) == 0 {
		return fail(proto.ErrUsage, "ops_status_save needs the status document as its args", req.Host)
	}
	if len(data) > opsStatusMaxBytes {
		return fail(proto.ErrUsage, "ops_status_save: the status document is too large", req.Host)
	}
	if !isJSONObject(data) {
		return fail(proto.ErrUsage, "ops_status_save: the status document must be a JSON object", req.Host)
	}
	if err := writeStateFileAtomic(path, data); err != nil {
		return fail(proto.ErrConfig, "ops_status_save: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host}
}

// isJSONObject reports whether b is a JSON object.
func isJSONObject(b []byte) bool {
	trimmed := strings.TrimSpace(string(b))
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	return json.Valid([]byte(trimmed))
}

// writeStateFileAtomic writes data to path through a temporary file in the same
// directory and a rename, 0600, creating the directory 0700 — the same
// discipline the window's own state files use.
func writeStateFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
