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
	Steps       []Step `json:"steps"`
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

// RunbookDirs are the filesystem levels a runbook can live in, most specific
// first; the embedded runbooks are the third level.
func RunbookDirs() []string {
	dirs := []string{filepath.Join(".", ".hufu", "runbooks")}
	if d, err := appdir.Dir(); err == nil {
		dirs = append(dirs, filepath.Join(d, "runbooks"))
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

// Entry is one runbook in a listing.
type Entry struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Source string `json:"source"`
	Steps  int    `json:"steps"`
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
		seen[r.ID] = Entry{ID: r.ID, Title: r.Title, Source: "embedded", Steps: len(r.Steps)}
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
			seen[r.ID] = Entry{ID: r.ID, Title: r.Title, Source: dir, Steps: len(r.Steps)}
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
	for i, s := range r.Steps {
		where := fmt.Sprintf("step %d", i+1)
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
