package daemon

// Tests for completer_state / completer_import: the whole completer-store
// snapshot (prefs, abbreviation table, every host's top keys) and the
// whole-prefs import.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

type completerKeyView struct {
	Key   string  `json:"key"`
	Uses  int     `json:"uses"`
	Score float64 `json:"score"`
}

type completerStateView struct {
	Dir   string                        `json:"dir"`
	Prefs completer.Prefs               `json:"prefs"`
	Abbr  []completer.Abbr              `json:"abbr"`
	Hosts map[string][]completerKeyView `json:"hosts"`
}

func stateOf(t *testing.T, r proto.Response) completerStateView {
	t.Helper()
	if !r.OK {
		t.Fatalf("completer_state = %+v", r.Error)
	}
	var v completerStateView
	if err := json.Unmarshal(r.Data, &v); err != nil {
		t.Fatalf("completer_state data %s: %v", r.Data, err)
	}
	return v
}

func TestCompleterStateAndImport(t *testing.T) {
	home := isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	dir := filepath.Join(home, ".hufu-ssh", "complete")

	st, err := completer.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []completer.Record{
		{Text: "ls -la", K: "ls", H: "h1"},
		{Text: "ls -la", K: "ls", H: "h1"},
		{Text: "git status", K: "git status", H: "h1"},
		{Text: "ls", K: "ls", H: "local:bash"},
	} {
		if err := st.Append(rec); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()

	// The snapshot: prefs (defaults), abbr, and every host with history.
	v := stateOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterState}))
	if v.Dir != dir {
		t.Fatalf("state dir = %q, want %q", v.Dir, dir)
	}
	if !v.Prefs.Sanitize || v.Prefs.Paused || v.Prefs.RetentionDays != 90 {
		t.Fatalf("default prefs = %+v", v.Prefs)
	}
	if v.Abbr == nil || len(v.Abbr) != 0 {
		t.Fatalf("default abbr = %v, want an empty list", v.Abbr)
	}
	h1 := v.Hosts["h1"]
	if len(h1) != 2 {
		t.Fatalf("h1 top keys = %+v, want 2", h1)
	}
	if h1[0].Key != "ls" || h1[0].Uses != 2 || h1[0].Score <= 0 {
		t.Fatalf("h1 top key[0] = %+v, want ls x2", h1[0])
	}
	if h1[1].Key != "git status" || h1[1].Uses != 1 {
		t.Fatalf("h1 top key[1] = %+v, want git status x1", h1[1])
	}
	local := v.Hosts["local:bash"]
	if len(local) != 1 || local[0].Key != "ls" || local[0].Uses != 1 {
		t.Fatalf("local:bash top keys = %+v", local)
	}

	// A write through the shared op lands in the same store the state reads.
	add, _ := json.Marshal(map[string]any{"key": "ll", "value": "ls -l", "confirm": true, "dry_run": false})
	if r := s.dispatch(ctx, proto.Request{Op: "completer_abbr_add", Args: add}); !r.OK {
		t.Fatalf("completer_abbr_add = %+v %s", r.Error, r.Data)
	}
	v = stateOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterState}))
	if len(v.Abbr) != 1 || v.Abbr[0].K != "ll" || v.Abbr[0].V != "ls -l" || len(v.Prefs.Abbr) != 1 {
		t.Fatalf("abbr after add = %v (prefs %v)", v.Abbr, v.Prefs.Abbr)
	}

	// completer_import replaces the whole prefs document.
	doc := `{"paused": true, "sanitize": false, "retentionDays": 30, "maxRowsPerHost": 500,
	         "abbr": [{"k": "g", "v": "git status"}], "pinned": ["ls"], "hidden": ["rm"]}`
	r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterImport, Args: json.RawMessage(doc)})
	if !r.OK {
		t.Fatalf("completer_import = %+v", r.Error)
	}
	v = stateOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterState}))
	if !v.Prefs.Paused || v.Prefs.Sanitize || v.Prefs.RetentionDays != 30 || v.Prefs.MaxRowsPerHost != 500 {
		t.Fatalf("prefs after import = %+v", v.Prefs)
	}
	if len(v.Abbr) != 1 || v.Abbr[0].K != "g" || v.Abbr[0].V != "git status" {
		t.Fatalf("abbr after import = %v", v.Abbr)
	}
	if len(v.Prefs.Pinned) != 1 || v.Prefs.Pinned[0] != "ls" || len(v.Prefs.Hidden) != 1 || v.Prefs.Hidden[0] != "rm" {
		t.Fatalf("pinned/hidden after import = %v / %v", v.Prefs.Pinned, v.Prefs.Hidden)
	}
	// The {"prefs": {...}} wrapper is accepted too.
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterImport, Args: json.RawMessage(`{"prefs":{"retentionDays": 45}}`)}); !r.OK {
		t.Fatalf("completer_import wrapped = %+v", r.Error)
	}
	if v := stateOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterState})); v.Prefs.RetentionDays != 45 {
		t.Fatalf("retentionDays after wrapped import = %d", v.Prefs.RetentionDays)
	}

	// Refusals: out-of-range retention, empty or duplicated abbreviation keys,
	// a non-object payload.
	for _, bad := range []string{
		`{"retentionDays": 9999}`,
		`{"maxRowsPerHost": -1}`,
		`{"abbr": [{"k": "", "v": "x"}]}`,
		`{"abbr": [{"k": "a b", "v": "x"}]}`,
		`{"abbr": [{"k": "g", "v": ""}]}`,
		`{"abbr": [{"k": "g", "v": "a"}, {"k": "g", "v": "b"}]}`,
		`[1,2]`,
	} {
		r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterImport, Args: json.RawMessage(bad)})
		if r.Error == nil || r.Error.Code != proto.ErrUsage {
			t.Fatalf("completer_import %s = %+v, want usage", bad, r.Error)
		}
	}

	// Capabilities: the snapshot is a human read; the import is admin.
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpCompleterState); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("completer_state for a machine device = %+v, want blocked", perr)
	}
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpCompleterState); perr != nil {
		t.Fatalf("completer_state with read = %+v, want allowed", perr)
	}
	if perr := s.muxGate(reader, proto.OpCompleterImport); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("completer_import with read only = %+v, want blocked", perr)
	}
	// A paired machine device never holds admin (ValidateCaps refuses it), so
	// its real capability set is machineCaps() and the import is refused.
	pairedMachine := wire.DeviceIdentity{ID: "m2", Kind: wire.DeviceMCP, Caps: machineCaps()}
	if perr := s.muxGate(pairedMachine, proto.OpCompleterImport); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("completer_import for a paired machine device = %+v, want blocked", perr)
	}
	if perr := s.muxGate(wire.DeviceIdentity{ID: "d2", Kind: wire.DeviceCLI, Caps: []string{"admin"}}, proto.OpCompleterImport); perr != nil {
		t.Fatalf("completer_import with admin = %+v", perr)
	}

	// A fresh store with no history: hosts is an empty object, never null.
	isolateAppHome(t)
	r = s.dispatch(ctx, proto.Request{Op: proto.OpCompleterState})
	if !r.OK || !strings.Contains(string(r.Data), `"hosts":{}`) {
		t.Fatalf("empty-store state = %s %+v", r.Data, r.Error)
	}
}

type completerRecordsView struct {
	OK    bool                          `json:"ok"`
	Dir   string                        `json:"dir"`
	Host  string                        `json:"host"`
	Count int                           `json:"count"`
	Hosts map[string][]completer.Record `json:"hosts"`
}

func recordsOf(t *testing.T, r proto.Response) completerRecordsView {
	t.Helper()
	if !r.OK {
		t.Fatalf("completer_records_get = %+v", r.Error)
	}
	var v completerRecordsView
	if err := json.Unmarshal(r.Data, &v); err != nil {
		t.Fatalf("completer_records_get data %s: %v", r.Data, err)
	}
	return v
}

// TestCompleterRecordsGetAndAdd: the history itself lives on the server now.
// completer_record_add appends the lines the window's completer records,
// completer_records_get answers them back per host — the raw records
// completer_state only aggregates — with the store's own rules (retention,
// dedupe by id, the paused switch) and the same capability tiers as the rest
// of the completer family.
func TestCompleterRecordsGetAndAdd(t *testing.T) {
	home := isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	dir := filepath.Join(home, ".hufu-ssh", "complete")
	now := time.Now().UnixMilli()

	// Nothing recorded yet: an empty hosts object, never null.
	v := recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet}))
	if v.Dir != dir || v.Count != 0 || len(v.Hosts) != 0 {
		t.Fatalf("empty records_get = %+v, want dir %q and no host", v, dir)
	}

	// One call may carry one record ({"record": …}) or a batch ({"records": […]});
	// the batch is what the window's one-time import sends.
	add, _ := json.Marshal(map[string]any{"records": []completer.Record{
		{ID: "r1", T: now - 2000, Text: "ls -la", K: "ls", H: "h1"},
		{ID: "r1", T: now - 2000, Text: "ls -la", K: "ls", H: "h1"}, // same id: written once
		{ID: "r2", T: now - 1000, Text: "git status", K: "git status", H: "h1"},
	}})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordAdd, Args: add}); !r.OK {
		t.Fatalf("completer_record_add = %+v %s", r.Error, r.Data)
	}
	one, _ := json.Marshal(map[string]any{"record": completer.Record{
		ID: "r3", T: now, Text: "uname -a", K: "uname", H: "local:bash",
	}})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordAdd, Args: one}); !r.OK {
		t.Fatalf("completer_record_add (single) = %+v %s", r.Error, r.Data)
	}

	v = recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet}))
	if v.Count != 3 {
		t.Fatalf("count = %d, want 3 (records %+v)", v.Count, v.Hosts)
	}
	if len(v.Hosts["h1"]) != 2 || v.Hosts["h1"][0].Text != "ls -la" || v.Hosts["h1"][1].Text != "git status" {
		t.Fatalf("h1 records = %+v", v.Hosts["h1"])
	}
	if len(v.Hosts["local:bash"]) != 1 || v.Hosts["local:bash"][0].K != "uname" {
		t.Fatalf("local:bash records = %+v", v.Hosts["local:bash"])
	}

	// One host narrows the answer.
	byHost, _ := json.Marshal(map[string]any{"host": "local:bash"})
	v = recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet, Args: byHost}))
	if v.Host != "local:bash" || v.Count != 1 || len(v.Hosts["h1"]) != 0 {
		t.Fatalf("host filter = %+v", v)
	}
	none, _ := json.Marshal(map[string]any{"host": "nope"})
	if v := recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet, Args: none})); v.Count != 0 || len(v.Hosts) != 0 {
		t.Fatalf("records for an unknown host = %+v", v)
	}

	// The store's retention rule applies on the way out: a record older than
	// the window is not answered.
	old, _ := json.Marshal(map[string]any{"record": completer.Record{
		ID: "old", T: now - 200*24*60*60*1000, Text: "ancient", K: "ancient", H: "h1",
	}})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordAdd, Args: old}); !r.OK {
		t.Fatalf("completer_record_add (old) = %+v %s", r.Error, r.Data)
	}
	v = recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet}))
	if v.Count != 3 {
		t.Fatalf("an expired record was answered: %+v", v.Hosts["h1"])
	}

	// Paused: the store takes nothing, and the answer says it was paused (so
	// the window can tell "saved" from "the server is paused").
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterImport, Args: json.RawMessage(`{"paused": true}`)}); !r.OK {
		t.Fatalf("completer_import paused = %+v", r.Error)
	}
	extra, _ := json.Marshal(map[string]any{"record": completer.Record{
		ID: "r4", T: now, Text: "while paused", K: "while", H: "h1",
	}})
	r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordAdd, Args: extra})
	if !r.OK {
		t.Fatalf("completer_record_add while paused = %+v", r.Error)
	}
	var addView struct {
		Added  int  `json:"added"`
		Paused bool `json:"paused"`
	}
	if err := json.Unmarshal(r.Data, &addView); err != nil || !addView.Paused || addView.Added != 1 {
		t.Fatalf("record_add while paused = %s (%v), want paused:true added:1", r.Data, err)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterImport, Args: json.RawMessage(`{"paused": false}`)}); !r.OK {
		t.Fatalf("completer_import unpause = %+v", r.Error)
	}
	v = recordsOf(t, s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet}))
	if v.Count != 3 {
		t.Fatalf("a paused store recorded a line: %+v", v.Hosts["h1"])
	}

	// Refusals: no record at all, an empty text, a record without its host,
	// a batch that is not records.
	for _, bad := range []string{
		`{}`,
		`{"records": []}`,
		`{"records": [{"h": "h1", "text": ""}]}`,
		`{"record": {"text": "ls"}}`,
		`{"records": [{"h": "h1", "text": "ls"}, {"h": "", "text": "ls"}]}`,
		`{"host": "h1"}`,
		`{"records": "nope"}`,
	} {
		r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordAdd, Args: json.RawMessage(bad)})
		if r.Error == nil || r.Error.Code != proto.ErrUsage {
			t.Fatalf("completer_record_add %s = %+v, want usage", bad, r.Error)
		}
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpCompleterRecordsGet, Args: json.RawMessage(`{"host": 7}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("completer_records_get with a bad host = %+v, want usage", r.Error)
	}

	// Capabilities: reading the history is a human read, appending is admin
	// (like every other write into the store).
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpCompleterRecordsGet); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("completer_records_get for a machine device = %+v, want blocked", perr)
	}
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpCompleterRecordsGet); perr != nil {
		t.Fatalf("completer_records_get with read = %+v, want allowed", perr)
	}
	if perr := s.muxGate(reader, proto.OpCompleterRecordAdd); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("completer_record_add with read only = %+v, want blocked", perr)
	}
	if perr := s.muxGate(wire.DeviceIdentity{ID: "d3", Kind: wire.DeviceCLI, Caps: []string{"admin"}}, proto.OpCompleterRecordAdd); perr != nil {
		t.Fatalf("completer_record_add with admin = %+v", perr)
	}
}
