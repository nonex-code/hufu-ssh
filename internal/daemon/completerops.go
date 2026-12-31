package daemon

// completer_state / completer_import / completer_records_get /
// completer_record_add: the command-completer store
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
// The history itself lives here too: completer_records_get answers every
// host's raw records (completer_state only aggregates them into top keys), and
// completer_record_add appends the line the window's completer just recorded —
// the window keeps no history file of its own any more. An older install's
// ~/.hufu-ssh/complete is imported once by the window (completer_record_add /
// completer_import) when the server has nothing yet.
//
// completer_state and completer_records_get are reads, human-only (settings_get
// and completer_prefs are the same kind of window state). completer_import and
// completer_record_add are admin, like every other write into the store.
//
// Append-only on purpose: completer_record_add takes records and never takes
// one away. Clearing a host stays completer_clear_host (plan-first, admin).

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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

// handleCompleterOp answers completer_state, completer_import,
// completer_records_get and completer_record_add.
func (s *Server) handleCompleterOp(req proto.Request) proto.Response {
	switch req.Op {
	case "completer_state":
		return s.handleCompleterState(req)
	case "completer_import":
		return s.handleCompleterImport(req)
	case "completer_records_get":
		return s.handleCompleterRecordsGet(req)
	case "completer_record_add":
		return s.handleCompleterRecordAdd(req)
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

// ── completer_records_get ──────────────────────────────────────────────────

// completerRecordsAnswer is completer_records_get's payload: every host that
// has records, each list in the order the records were written (oldest first,
// the order the store appends them in).
type completerRecordsAnswer struct {
	OK    bool                          `json:"ok"`
	Dir   string                        `json:"dir"`
	Host  string                        `json:"host,omitempty"`
	Count int                           `json:"count"`
	Hosts map[string][]completer.Record `json:"hosts"`
}

// handleCompleterRecordsGet answers completer_records_get: the raw history
// records behind completer_state's aggregated top keys. The arguments are
// optional — {"host": "prod"} narrows the answer to one host, nothing (or {})
// answers every host with a history file.
//
// The store's own rules apply: records older than the retention window are
// left out, a torn tail stops the readable part of a file, and a repeated
// record id is kept once — the same reading FileStore does on load.
func (s *Server) handleCompleterRecordsGet(req proto.Request) proto.Response {
	host := ""
	if raw := strings.TrimSpace(string(req.Args)); raw != "" && raw != "null" {
		var a struct {
			Host string `json:"host"`
		}
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return fail(proto.ErrUsage, "completer_records_get: "+err.Error(), req.Host)
		}
		host = strings.TrimSpace(a.Host)
	}
	dir, err := completerStoreDirPath()
	if err != nil {
		return fail(proto.ErrConfig, "completer_records_get: "+err.Error(), req.Host)
	}
	st, err := completer.Open(dir)
	if err != nil {
		return fail(proto.ErrConfig, "completer_records_get: "+err.Error(), req.Host)
	}
	cutoff := completerRetentionCutoff(st.Prefs().RetentionDays)
	hosts := completerHistoryRecords(dir, host, cutoff)
	total := 0
	for _, list := range hosts {
		total += len(list)
	}
	data, err := json.Marshal(completerRecordsAnswer{
		OK: true, Dir: dir, Host: host, Count: total, Hosts: hosts,
	})
	if err != nil {
		return fail(proto.ErrInternal, "completer_records_get: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// completerRetentionCutoff is the oldest record the store keeps, in Unix
// milliseconds — the same rule FileStore.cutoffLocked applies (90 days when
// the preference says nothing).
func completerRetentionCutoff(days int) int64 {
	if days <= 0 {
		days = 90
	}
	return time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
}

// completerHistoryFile is where one host's records live: the alias is hashed
// because it is free text (it may hold a slash) and must not shape a path —
// the store's own naming (completer.FileStore.historyPath).
func completerHistoryFile(dir, host string) string {
	sum := sha256.Sum256([]byte(host))
	return filepath.Join(dir, "history", hex.EncodeToString(sum[:])[:16]+".jsonl")
}

// completerHistoryRecords reads the history files of the store under dir.
// host == "" reads every *.jsonl file and groups the records by their own H
// field (the alias is kept in every line, so a file can be traced back to its
// host); a host narrows it to that host's file. A host with no record is left
// out of the map.
func completerHistoryRecords(dir, host string, cutoff int64) map[string][]completer.Record {
	out := map[string][]completer.Record{}
	files := []string{}
	if host != "" {
		files = append(files, completerHistoryFile(dir, host))
	} else {
		entries, err := os.ReadDir(filepath.Join(dir, "history"))
		if err != nil {
			return out
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			files = append(files, filepath.Join(dir, "history", name))
		}
	}
	seen := map[string]bool{} // host + id: a row is kept once, like the store
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var rec completer.Record
			if json.Unmarshal(line, &rec) != nil {
				// A torn tail: everything before it is good (the store does the
				// same on load).
				break
			}
			if rec.Text == "" || rec.H == "" {
				continue
			}
			if host != "" && rec.H != host {
				continue
			}
			if rec.T != 0 && rec.T < cutoff {
				continue
			}
			if rec.ID != "" {
				key := rec.H + "\x00" + rec.ID
				if seen[key] {
					continue
				}
				seen[key] = true
			}
			out[rec.H] = append(out[rec.H], rec)
		}
		_ = f.Close()
	}
	return out
}

// ── completer_record_add ───────────────────────────────────────────────────

// completerRecordAddMax bounds the records one completer_record_add call may
// carry (a migration sends a batch; ordinary use sends one) and one line's
// length, the store's own maxLineBytes.
const (
	completerRecordAddMax  = 5000
	completerRecordTextMax = 64 << 10
)

// handleCompleterRecordAdd answers completer_record_add: append command lines
// to the store. The arguments are {"records": [record, …]} or {"record":
// record}, where a record is the store's own Record shape ({id, t, text, k, d,
// c, s, h}).
//
// The store decides what lands: while its paused switch is set nothing is
// written, and a record whose id is already there is not written twice (its
// Append). The answer says how many records were handed to the store and
// whether it was paused, so a window can tell "saved" from "the server is
// paused".
func (s *Server) handleCompleterRecordAdd(req proto.Request) proto.Response {
	var a struct {
		Records []completer.Record `json:"records"`
		Record  *completer.Record  `json:"record"`
	}
	if raw := strings.TrimSpace(string(req.Args)); raw == "" || raw == "null" {
		return fail(proto.ErrUsage, "completer_record_add needs {\"records\": [...]} or {\"record\": {...}}", req.Host)
	}
	if err := json.Unmarshal(req.Args, &a); err != nil {
		return fail(proto.ErrUsage, "completer_record_add: "+err.Error(), req.Host)
	}
	recs := a.Records
	if a.Record != nil {
		recs = append(recs, *a.Record)
	}
	if len(recs) == 0 {
		return fail(proto.ErrUsage, "completer_record_add: at least one record is required", req.Host)
	}
	if len(recs) > completerRecordAddMax {
		return fail(proto.ErrUsage, fmt.Sprintf("completer_record_add: at most %d records per call", completerRecordAddMax), req.Host)
	}
	for i, rec := range recs {
		if strings.TrimSpace(rec.H) == "" {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_record_add: records[%d].h (the host) is required", i), req.Host)
		}
		if strings.TrimSpace(rec.Text) == "" {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_record_add: records[%d].text must not be empty", i), req.Host)
		}
		if len(rec.Text) > completerRecordTextMax {
			return fail(proto.ErrUsage, fmt.Sprintf("completer_record_add: records[%d].text is longer than %d bytes", i, completerRecordTextMax), req.Host)
		}
	}
	dir, err := completerStoreDirPath()
	if err != nil {
		return fail(proto.ErrConfig, "completer_record_add: "+err.Error(), req.Host)
	}
	st, err := completer.Open(dir)
	if err != nil {
		return fail(proto.ErrConfig, "completer_record_add: "+err.Error(), req.Host)
	}
	paused := st.Prefs().Paused
	added := 0
	for _, rec := range recs {
		if err := st.Append(rec); err != nil {
			_ = st.Close()
			return fail(proto.ErrConfig, "completer_record_add: "+err.Error(), req.Host)
		}
		added++
	}
	// The store was opened for this call alone: Close flushes the appended
	// lines and tidies the host file when the retention rule says so.
	_ = st.Close()
	data, err := json.Marshal(map[string]any{
		"ok": true, "dir": dir, "added": added, "paused": paused,
	})
	if err != nil {
		return fail(proto.ErrInternal, "completer_record_add: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}
