package daemon

// script_show: one script-library document (runbook, policy pack or profile)
// as a JSON document, so a mux client can open it in the editor, validate it
// before a run (runbook.Validate / runbook.AIMode) or read its details without
// the window process holding the store in memory.
//
// script_list answers only counts (steps/items), and script_export is a
// plan-first file writer (it writes an export file), so neither is a plain
// read of the document. script_show is:
//
//	request  {"op":"script_show","args":{"id":"<id>","kind":"runbook|pack|profile"}}
//	reply    {"ok":true,"data":{"id","kind","source","custom","document":{…}}}
//
// kind may be omitted; it is inferred the way the shared script ops do it (a
// runbook wins, then the catalogue entry). source is "embedded", "user" or
// "project" — the level the document was read from, the same labels
// script_list reports. custom is true only for a document in the user
// directory (~/.hufu-ssh/runbooks or ~/.hufu-ssh/policies), the only level
// script_save / script_delete write. document is the marshalled document
// script_export would write: valid input for script_save and for
// runbook.Validate / checks.SavePack.
//
// Capability: read, human-only (the script library is the user's own
// documents; the same tier as completer_state and settings_get).

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// handleScriptShow answers script_show.
func (s *Server) handleScriptShow(req proto.Request) proto.Response {
	var a struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	}
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, "script_show: the arguments are not a JSON object", req.Host)
		}
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		return fail(proto.ErrUsage, "script_show needs id (from script_list)", req.Host)
	}
	kind := strings.ToLower(strings.TrimSpace(a.Kind))
	switch kind {
	case "", "runbook", "pack", "profile":
	default:
		return fail(proto.ErrUsage, fmt.Sprintf("script_show: unknown kind %q (one of: runbook, pack, profile)", a.Kind), req.Host)
	}
	if kind == "" {
		kind = scriptKindOfID(id)
	}

	var (
		doc    any
		source string
		custom bool
		err    error
	)
	switch kind {
	case "runbook":
		var rb runbook.Runbook
		rb, err = runbook.LoadByName(id)
		if err == nil {
			doc = rb
			source, custom = runbookSourceOf(id)
		}
	case "pack":
		var p checks.Pack
		p, err = checks.LoadPack(id)
		if err == nil {
			doc = p
			source, custom = policySourceOf(id, "pack")
		}
	case "profile":
		var p checks.Profile
		p, err = checks.LoadProfile(id)
		if err == nil {
			doc = p
			source, custom = policySourceOf(id, "profile")
		}
	}
	if err != nil {
		return fail(proto.ErrConfig, "script_show: "+err.Error(), req.Host)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return fail(proto.ErrInternal, "script_show: "+err.Error(), req.Host)
	}
	data, err := json.Marshal(map[string]any{
		"id": id, "kind": kind, "source": source, "custom": custom,
		"document": json.RawMessage(raw),
	})
	if err != nil {
		return fail(proto.ErrInternal, "script_show: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// scriptKindOfID guesses an id's kind the way the shared script ops do: a
// runbook wins over a pack, and the catalogue decides when nothing else does.
func scriptKindOfID(id string) string {
	for _, e := range runbook.List() {
		if e.ID == id {
			return "runbook"
		}
	}
	for _, e := range checks.ListEntries() {
		if e.ID == id {
			return e.Kind
		}
	}
	return "runbook"
}

// runbookSourceOf reports the level label of one runbook and whether it lives
// in the user directory (editable / deletable). runbook.Entry.Source is the
// directory the file came from (or "embedded").
func runbookSourceOf(id string) (string, bool) {
	for _, e := range runbook.List() {
		if e.ID == id {
			return scriptSourceLabel(e.Source), runbook.InUserDir(e)
		}
	}
	return "", false
}

// policySourceOf is runbookSourceOf for a pack or profile: checks.Entry.Source
// is already the level word ("embedded" / "user" / "project").
func policySourceOf(id, kind string) (string, bool) {
	for _, e := range checks.ListEntries() {
		if e.ID == id && e.Kind == kind {
			return scriptSourceLabel(e.Source), checks.InUserDir(e)
		}
	}
	return "", false
}

// scriptSourceLabel maps a catalogue source onto the level words script_list
// reports: "embedded" for a built-in document, "user" for ~/.hufu-ssh/… and
// "project" for ./.hufu/… (a runbook Entry carries its directory as Source).
func scriptSourceLabel(source string) string {
	switch source {
	case "", "embedded":
		return "embedded"
	case "user", "project":
		return source
	}
	dir := filepath.Clean(source)
	if base := filepath.Base(dir); base == "runbooks" || base == "policies" {
		parent := filepath.Base(filepath.Dir(dir))
		if strings.Contains(parent, "hufu-ssh") {
			return "user"
		}
		return "project"
	}
	return source
}
