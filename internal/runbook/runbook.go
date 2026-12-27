// Package runbook is the multi-step container over the other three kernels:
// a runbook is a JSON list of steps, each one a safe action, a check pack or
// a facts collection. Every step ends up as one proto.OpExec on the daemon's
// single path, so the shell policy, the approval gate and the audit trail see
// it exactly like a hand-run command.
//
// Batch 1 is single-host and has no scripting: the host comes from the CLI,
// Step.Exec and Step.SkipIf are kept in the type for schema compatibility but
// Validate refuses them before anything runs (plan-3 §4.2).
package runbook

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// Schema is the runbook schema version this build understands.
const Schema = 1

// On-failure policies.
const (
	OnFailureStop     = "stop"
	OnFailureRollback = "rollback"
)

// Step kinds, derived from which field the step fills.
const (
	KindSafe  = "safe"
	KindCheck = "check"
	KindFacts = "facts"
)

// Runbook is one runbook file. It never names a host: the host is a CLI
// argument, which keeps the file shareable and reviewable (plan-3 §4.2).
type Runbook struct {
	Schema      int    `json:"schema"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	OnFailure   string `json:"on_failure,omitempty"`
	// Meta is the optional scene metadata (category, tags, applies_to) a
	// runbook shares with a policy pack (issue #43). A runbook written before
	// it has none of them and keeps validating as before.
	checks.Meta
	Steps []Step `json:"steps"`
}

// Step is one step. Exactly one of Safe, Check or Facts is filled.
//
// SkipIf and Exec are kept so a future file with those keys still parses, but
// Validate rejects them: batch 1 supports only safe, check and facts steps.
//
// Facts is declarative metadata: it names the sections the step cares about
// (Validate requires a non-empty list) while the step itself runs the one
// collection script, which gathers every section in a single round trip.
type Step struct {
	Name   string          `json:"name,omitempty"`
	Safe   string          `json:"safe,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Check  string          `json:"check,omitempty"`
	Facts  []string        `json:"facts,omitempty"`
	SkipIf string          `json:"skip_if,omitempty"`
	Exec   string          `json:"exec,omitempty"`
	// AI overrides the runbook's own ai declaration for this step (issue
	// #44 phase 2): allow, ask, deny or empty (inherit). See AIMode.
	AI string `json:"ai,omitempty"`
}

// AIMode returns the effective AI participation of one runbook under the
// global setting: a step's own ai overrides the runbook-level one, and the
// steps combine so the strictest declaration wins — any deny is deny, else any
// ask is ask, else allow; with no declaration at all the global setting
// decides (see checks.EffectiveAIMode).
func AIMode(r Runbook, global string) string {
	mode := ""
	for _, s := range r.Steps {
		m := s.AI
		if m == "" {
			m = r.AI
		}
		switch m {
		case checks.AIModeDeny:
			return checks.AIModeDeny
		case checks.AIModeAsk:
			mode = checks.AIModeAsk
		case checks.AIModeAllow:
			if mode == "" {
				mode = checks.AIModeAllow
			}
		}
	}
	if mode == "" {
		mode = r.AI
	}
	return checks.EffectiveAIMode(mode, global)
}

// Kind reports which kind of step this is, or "" when it is not exactly one.
func (s Step) Kind() string {
	kind := ""
	if strings.TrimSpace(s.Safe) != "" {
		kind = KindSafe
	}
	if strings.TrimSpace(s.Check) != "" {
		if kind != "" {
			return ""
		}
		kind = KindCheck
	}
	if len(s.Facts) > 0 {
		if kind != "" {
			return ""
		}
		kind = KindFacts
	}
	return kind
}

// UserDir is the per-user runbooks directory (~/.hufu-ssh/runbooks). It is
// the only level Save and Delete touch: the project level ./.hufu/runbooks and
// the embedded runbooks stay read-only, so a click in the window can never
// change a repository file or the binary's own content. Empty when the home
// directory cannot be located.
func UserDir() string {
	d, err := appdir.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "runbooks")
}

// RunbookDirs are the filesystem levels a runbook can live in, most specific
// first; the embedded runbooks are the third level.
func RunbookDirs() []string {
	dirs := []string{filepath.Join(".", ".hufu", "runbooks")}
	if d := UserDir(); d != "" {
		dirs = append(dirs, d)
	}
	return dirs
}

// ValidateName refuses a runbook id that could escape the runbooks directory.
func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("runbook id is required")
	}
	if strings.ContainsAny(name, `/\:`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("invalid runbook id %q", name)
	}
	return nil
}

// LoadFile reads and validates one runbook file.
func LoadFile(path string) (Runbook, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Runbook{}, err
	}
	var r Runbook
	if err := json.Unmarshal(b, &r); err != nil {
		return Runbook{}, fmt.Errorf("runbook %s: %w", path, err)
	}
	if r.ID == "" {
		r.ID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if err := Validate(r); err != nil {
		return Runbook{}, fmt.Errorf("runbook %s: %w", path, err)
	}
	return r, nil
}

// LoadByName finds a runbook by id in ./.hufu/runbooks, ~/.hufu-ssh/runbooks
// and the runbooks embedded in the binary.
func LoadByName(name string) (Runbook, error) {
	if err := ValidateName(name); err != nil {
		return Runbook{}, err
	}
	var cands []string
	for _, dir := range RunbookDirs() {
		cands = append(cands, filepath.Join(dir, name+".json"))
	}
	for _, p := range cands {
		if _, err := os.Stat(p); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return Runbook{}, err
		}
		return LoadFile(p)
	}
	b, err := embeddedRunbook(name)
	if err != nil {
		return Runbook{}, fmt.Errorf("unknown runbook %q: not in ./.hufu/runbooks, ~/.hufu-ssh/runbooks or the built-in runbooks", name)
	}
	var r Runbook
	if err := json.Unmarshal(b, &r); err != nil {
		return Runbook{}, fmt.Errorf("built-in runbook %s: %w", name, err)
	}
	if r.ID == "" {
		r.ID = name
	}
	if err := Validate(r); err != nil {
		return Runbook{}, fmt.Errorf("built-in runbook %s: %w", name, err)
	}
	return r, nil
}

// Resolve loads a runbook from a file path when that file exists, otherwise
// by id (embedded or in a runbooks directory). `hufu-ssh run h ./x.json` and
// `hufu-ssh run h openssh-upgrade` both work.
func Resolve(ref string) (Runbook, error) {
	if st, err := os.Stat(ref); err == nil && !st.IsDir() {
		return LoadFile(ref)
	}
	return LoadByName(ref)
}

// Entry is one runbook in a listing, with its optional scene metadata.
// Desc and Meta feed the 运维 window's scene catalogue; Steps is the step
// count.
type Entry struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Desc   string `json:"description,omitempty"`
	Source string `json:"source"`
	Steps  int    `json:"steps"`
	checks.Meta
}

// IsBuiltin reports whether the entry is one of the runbooks compiled into the
// binary: it is read-only and can neither be edited nor deleted.
func IsBuiltin(e Entry) bool { return e.Source == "embedded" }

// InUserDir reports whether the entry's file lives in ~/.hufu-ssh/runbooks,
// the only level Save and Delete write to. A runbook in the project level
// ./.hufu/runbooks or one embedded in the binary is not.
func InUserDir(e Entry) bool {
	dir := UserDir()
	if dir == "" || e.Source == "" || IsBuiltin(e) {
		return false
	}
	return filepath.Clean(e.Source) == filepath.Clean(dir)
}

// Save validates one runbook and writes it atomically to
// ~/.hufu-ssh/runbooks/<id>.json, returning that path. It never writes
// anywhere else: the embedded runbooks are compiled in and ./.hufu/runbooks is
// left alone. The document goes to a temporary file in the same directory and
// is renamed into place, so a crash or a full disk never leaves half a runbook
// behind. A file with the same id in the user directory is replaced — that is
// what makes 编辑 work — and by LoadByName's documented order it then shadows
// an embedded runbook of the same id.
func Save(r Runbook) (string, error) {
	r.ID = strings.TrimSpace(r.ID)
	if err := ValidateName(r.ID); err != nil {
		return "", err
	}
	if err := Validate(r); err != nil {
		return "", err
	}
	dir := UserDir()
	if dir == "" {
		return "", errors.New("cannot locate the user runbooks directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".runbook-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	target := filepath.Join(dir, r.ID+".json")
	if err := os.Rename(tmpName, target); err != nil {
		return "", err
	}
	cleanup = false
	return target, nil
}

// Delete removes one custom runbook from ~/.hufu-ssh/runbooks. It never
// touches a built-in runbook or the project level ./.hufu/runbooks: an id that
// only exists there is refused. The file name either comes from the validated
// id or is one os.ReadDir listed inside the user directory (a hand-written
// file whose id differs from its name), never from user input.
func Delete(id string) error {
	id = strings.TrimSpace(id)
	if err := ValidateName(id); err != nil {
		return err
	}
	dir := UserDir()
	if dir == "" {
		return errors.New("cannot locate the user runbooks directory")
	}
	target := filepath.Join(dir, id+".json")
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		return os.Remove(target)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("runbook %q is not a custom runbook in %s", id, dir)
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		r, lerr := LoadFile(filepath.Join(dir, e.Name()))
		if lerr != nil || r.ID != id {
			continue
		}
		return os.Remove(filepath.Join(dir, e.Name()))
	}
	return fmt.Errorf("runbook %q is not a custom runbook in %s", id, dir)
}

// List returns every runbook visible on this machine: the two filesystem
// levels plus the embedded ones, sorted by id.
func List() []Entry {
	seen := map[string]Entry{}
	for _, name := range embeddedNames() {
		r, err := LoadByName(name)
		if err != nil {
			continue
		}
		seen[r.ID] = Entry{ID: r.ID, Title: r.Title, Desc: r.Description, Source: "embedded", Steps: len(r.Steps), Meta: r.Meta}
	}
	for _, dir := range RunbookDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			r, err := LoadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			seen[r.ID] = Entry{ID: r.ID, Title: r.Title, Desc: r.Description, Source: dir, Steps: len(r.Steps), Meta: r.Meta}
		}
	}
	out := make([]Entry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Validate enforces the batch-1 contract: schema, one kind per step, known
// safe tools and check packs, and no exec/skip_if steps.
func Validate(r Runbook) error {
	if r.Schema > Schema {
		return fmt.Errorf("schema %d is newer than this build (%d)", r.Schema, Schema)
	}
	if len(r.Steps) == 0 {
		return fmt.Errorf("runbook has no steps")
	}
	// The id becomes part of the audit session id and the report file name, so
	// a local runbook cannot smuggle a path through it.
	if strings.TrimSpace(r.ID) != "" {
		if err := ValidateName(r.ID); err != nil {
			return err
		}
	}
	switch r.OnFailure {
	case "", OnFailureStop, OnFailureRollback:
	default:
		return fmt.Errorf("unknown on_failure %q (want stop or rollback)", r.OnFailure)
	}
	if err := checks.ValidateDescription(r.Description); err != nil {
		return err
	}
	if err := checks.ValidateMeta(r.Meta); err != nil {
		return err
	}
	for i, s := range r.Steps {
		where := fmt.Sprintf("step %d", i+1)
		if s.AI != "" && !checks.ValidAIMode(s.AI) {
			return fmt.Errorf("%s: unknown ai %q (want allow, ask or deny)", where, s.AI)
		}
		if strings.TrimSpace(s.Exec) != "" {
			return fmt.Errorf("%s: exec steps are not supported yet", where)
		}
		if strings.TrimSpace(s.SkipIf) != "" {
			return fmt.Errorf("%s: skip_if is not supported yet", where)
		}
		kind := s.Kind()
		if kind == "" {
			return fmt.Errorf("%s: needs exactly one of safe, check or facts", where)
		}
		switch kind {
		case KindSafe:
			if !safeops.Known(s.Safe) {
				return fmt.Errorf("%s: unknown safe tool %q", where, s.Safe)
			}
			if argsBelongToHost(s.Args) {
				return fmt.Errorf("%s: args must not name a host (the host is a command line argument)", where)
			}
			if len(s.Args) > 0 {
				var probe map[string]any
				if err := json.Unmarshal(s.Args, &probe); err != nil {
					return fmt.Errorf("%s: args must be a JSON object: %v", where, err)
				}
			}
		case KindCheck:
			if _, err := checks.LoadPack(s.Check); err != nil {
				return fmt.Errorf("%s: %v", where, err)
			}
		case KindFacts:
			for _, f := range s.Facts {
				if strings.TrimSpace(f) == "" {
					return fmt.Errorf("%s: facts sections must not be empty", where)
				}
			}
		}
	}
	return nil
}

func argsBelongToHost(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var probe struct {
		Host *string `json:"host"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	return probe.Host != nil && strings.TrimSpace(*probe.Host) != ""
}
