package daemon

// completer_state / completer_import: the command-completer store
// (~/.hufu-ssh/complete: prefs.json plus one history file per host), which the
// window used to read and write in-process (completer.Open / Prefs / TopKeys).
// Now that the window is a mux client it takes one snapshot of the store
// through completer_state (prefs, the abbreviation table and every host's top
// keys) and keeps it in memory for the key path; the per-item edits stay the
// existing completer_abbr_add / completer_abbr_delete / completer_prefs /
// completer_clear_host ops, and completer_import replaces the whole prefs
// document (the one write those ops cannot express: pinned / hidden lists,
// maxRowsPerHost and a whole abbreviation table in one shot, for a migration).
//
// completer_state is a read, human-only (settings_get and completer_prefs are
// the same kind of window state). completer_import is admin, like every other
// write into the store.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// completerStateFullKeyCap is the "n" passed to TopKeys for the snapshot: large
// enough to return every aggregated key a host has.
const completerStateFullKeyCap = 1 << 30

// completerKeyRow is one row of a host's top keys in completer_state's answer.
type completerKeyRow struct {
	Key   string  `json:"key"`
	Uses  int     `json:"uses"`
	Score float64 `json:"score"`
}

// completerStoreDirPath is ~/.hufu-ssh/complete — the same directory the
// shared completer ops (internal/ops...) open.
func completerStoreDirPath() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "complete"), nil
}

// handleCompleterOp answers completer_state and completer_import.
func (s *Server) handleCompleterOp(req proto.Request) proto.Response {
	switch req.Op {
	case "completer_state":
		return s.handleCompleterState(req)
	case "completer_import":
		return s.handleCompleterImport(req)
	}
	return fail(proto.ErrUnsupported, "unknown completer op", req.Host)
}

// handleCompleterState answers the whole snapshot:
//
//	{"dir": "~/.hufu-ssh/complete",
//	 "prefs": {paused, sanitize, retentionDays, maxRowsPerHost, abbr, pinned, hidden},
//	 "abbr":  [{"k","v"}, …],                    // = prefs.abbr
//	 "hosts": {"<host>": [{"key","uses","score"}, …], …}}  // every host with history
//
// The host map holds only the hosts that have a history file; a host that is
// missing from it has no recorded command yet (an empty list).
func (s *Server) handleCompleterState(req proto.Request) proto.Response {
	dir, err := completerStoreDirPath()
	if err != nil {
		return fail(proto.ErrConfig, "completer_state: "+err.Error(), req.Host)
	}
	st, err := completer.Open(dir)
	if err != nil {
		return fail(proto.ErrConfig, "completer_state: "+err.Error(), req.Host)
	}
	hosts := map[string][]completerKeyRow{}
	for _, host := range completerStateHosts(dir) {
		keys := st.TopKeys(host, completerStateFullKeyCap)
		rows := make([]completerKeyRow, 0, len(keys))
		for _, k := range keys {
			rows = append(rows, completerKeyRow{Key: k.Key, Uses: k.Uses, Score: k.Score})
		}
		hosts[host] = rows
	}
	abbr := st.Abbr()
	if abbr == nil {
		abbr = []completer.Abbr{}
	}
	data, err := json.Marshal(map[string]any{
		"dir":   dir,
		"prefs": st.Prefs(),
		"abbr":  abbr,
		"hosts": hosts,
	})
	if err != nil {
		return fail(proto.ErrInternal, "completer_state: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// completerStateHosts lists the host aliases that have a history file. The
// file name is a hash of the alias, so the alias is read from the records
// themselves (the "h" field each Record carries).
func completerStateHosts(dir string) []string {
	entries, err := os.ReadDir(filepath.Join(dir, "history"))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, oerr := os.Open(filepath.Join(dir, "history", e.Name()))
		if oerr != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var rec struct {
				H string `json:"h"`
			}
			if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.H != "" {
				seen[rec.H] = true
				break
			}
		}
		_ = f.Close()
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// handleCompleterImport replaces the whole prefs document (paused, sanitize,
// retentionDays, maxRowsPerHost, abbr, pinned, hidden). The arguments are the
// prefs object itself, or {"prefs": {...}}.
//
// Validation mirrors what the panel and the shared completer ops accept: the
// retention range 0..3650 (0 = the default 90), a non-negative row cap, and
// abbreviations with a non-empty space-free key, a non-empty value and no
// duplicate keys. The answer carries the normalised prefs the store kept.
func (s *Server) handleCompleterImport(req proto.Request) proto.Response {
	raw := strings.TrimSpace(string(req.Args))
	if raw == "" {
		return fail(proto.ErrUsage, "completer_import needs the prefs object as its args", req.Host)
	}
	var wrap struct {
		Prefs json.RawMessage `json:"prefs"`
	}
	if json.Unmarshal([]byte(raw), &wrap) == nil && len(wrap.Prefs) > 0 && !isNullJSON(wrap.Prefs) {
		raw = strings.TrimSpace(string(wrap.Prefs))
	}
	if !isJSONObject([]byte(raw)) {
		return fail(proto.ErrUsage, "completer_import: the arguments must be a prefs object", req.Host)
	}
	var p completer.Prefs
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return fail(proto.ErrUsage, "completer_import: "+err.Error(), req.Host)
	}
	if p.RetentionDays < 0 || p.RetentionDays > 3650 {
		return fail(proto.ErrUsage, "completer_import: retentionDays must be 0..3650 (0 = the default 90)", req.Host)
	}
	if p.MaxRowsPerHost < 0 {
		return fail(proto.ErrUsage, "completer_import: maxRowsPerHost must not be negative", req.Host)
	}
	seen := map[string]bool{}
	for i, ab := range p.Abbr {
		k := strings.TrimSpace(ab.K)
		v := strings.TrimSpace(ab.V)
		if k == "" || strings.ContainsAny(k, " \t") {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_import: abbr[%d].k must be non-empty with no space or tab", i), req.Host)
		}
		if v == "" {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_import: abbr[%d].v must not be empty", i), req.Host)
		}
		if seen[k] {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_import: duplicate abbreviation key %q", k), req.Host)
		}
		seen[k] = true
		p.Abbr[i] = completer.Abbr{K: k, V: v}
	}
	dir, err := completerStoreDirPath()
	if err != nil {
		return fail(proto.ErrConfig, "completer_import: "+err.Error(), req.Host)
	}
	st, err := completer.Open(dir)
	if err != nil {
		return fail(proto.ErrConfig, "completer_import: "+err.Error(), req.Host)
	}
	if err := st.SetPrefs(p); err != nil {
		return fail(proto.ErrConfig, "completer_import: "+err.Error(), req.Host)
	}
	data, err := json.Marshal(map[string]any{"dir": dir, "prefs": st.Prefs()})
	if err != nil {
		return fail(proto.ErrInternal, "completer_import: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}
