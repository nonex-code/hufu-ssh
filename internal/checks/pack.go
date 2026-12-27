package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// Schema is the pack/profile schema version this build understands.
const Schema = 1

// Pack is one evaluable policy pack: a list of declarative checks. Description
// and the embedded Meta (category, tags, applies_to) are optional scene
// metadata (issue #43): a file without them behaves exactly as before.
type Pack struct {
	Schema      int    `json:"schema"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Meta
	Checks []Check `json:"checks"`
}

// Profile is a named set of packs to run together (for example a compliance
// baseline that is made of several packs). It carries the same optional scene
// metadata as a pack.
type Profile struct {
	Schema      int    `json:"schema"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Meta
	Packs []string `json:"packs"`
}

// Kinds of a listed policy object.
const (
	KindPack    = "pack"
	KindProfile = "profile"
)

// Where a pack or profile lives. The embedded ones ship inside the binary and
// the project level ./.hufu/policies belongs to the repository: both are
// read-only for the window. SourceUser is the flat file
// ~/.hufu-ssh/policies/<id>.json that SavePack and DeletePack own — the only
// level the window can edit or delete. A directory-shaped pack
// (policies/<id>/checks.json, at either level) stays read-only.
const (
	SourceEmbedded = "embedded"
	SourceProject  = "project"
	SourceUser     = "user"
)

// Entry is one pack or profile visible on this machine, with its optional
// scene metadata and where it lives: the catalogue entry the 运维 window's scene
// page builds its cards from.
type Entry struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title,omitempty"`
	Desc   string `json:"description,omitempty"`
	Source string `json:"source"`
	Items  int    `json:"items"`
	Meta
}

// IsBuiltin reports whether the entry is one of the packs or profiles compiled
// into the binary: it is read-only and can neither be edited nor deleted.
func IsBuiltin(e Entry) bool { return e.Source == SourceEmbedded }

// InUserDir reports whether the entry is the flat file the window may edit and
// delete in ~/.hufu-ssh/policies.
func InUserDir(e Entry) bool { return e.Source == SourceUser }

// UserDir is the per-user policies directory (~/.hufu-ssh/policies): the only
// level SavePack and DeletePack touch, so a click in the window can never
// change a repository file or the binary's own content. Empty when the home
// directory cannot be located.
func UserDir() string {
	d, err := appdir.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "policies")
}

// PolicyDirs are the two filesystem levels a pack or a runbook can live in,
// most specific first: the project's ./.hufu/policies, then the user's
// ~/.hufu-ssh/policies. The embedded packs are the third level and are only
// read when neither directory has the file.
func PolicyDirs() []string {
	dirs := []string{filepath.Join(".", ".hufu", "policies")}
	if d := UserDir(); d != "" {
		dirs = append(dirs, d)
	}
	return dirs
}

// ValidateName refuses a pack name that could escape the policies directory:
// a name is a file name, never a path.
func ValidateName(kind, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%s name is required", kind)
	}
	if strings.ContainsAny(name, `/\:`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("invalid %s name %q", kind, name)
	}
	return nil
}

// LoadPack finds a pack by name in three levels: ./.hufu/policies,
// ~/.hufu-ssh/policies and the packs embedded in the binary. Adding a pack
// means dropping a file in one of those directories; no Go change, no rebuild.
func LoadPack(name string) (Pack, error) {
	if err := ValidateName("pack", name); err != nil {
		return Pack{}, err
	}
	b, source, _, err := findPack(name)
	if err != nil {
		return Pack{}, err
	}
	var p Pack
	if err := json.Unmarshal(b, &p); err != nil {
		return Pack{}, fmt.Errorf("pack %s (%s): %w", name, source, err)
	}
	if err := validatePack(&p, name); err != nil {
		return Pack{}, fmt.Errorf("pack %s (%s): %w", name, source, err)
	}
	return p, nil
}

// LoadProfile finds a profile by name using the same three levels as LoadPack.
func LoadProfile(name string) (Profile, error) {
	if err := ValidateName("profile", name); err != nil {
		return Profile{}, err
	}
	b, source, _, err := findProfile(name)
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return Profile{}, fmt.Errorf("profile %s (%s): %w", name, source, err)
	}
	if err := validateProfile(&p, name); err != nil {
		return Profile{}, fmt.Errorf("profile %s (%s): %w", name, source, err)
	}
	return p, nil
}

// RunProfile loads every pack of a profile and merges the findings in order.
func RunProfile(p Profile, f facts.Facts) ([]Finding, error) {
	var out []Finding
	for _, name := range p.Packs {
		pack, err := LoadPack(name)
		if err != nil {
			return nil, err
		}
		out = append(out, RunPack(pack, f)...)
	}
	return out, nil
}

// ListPacks returns the pack names visible on this machine, embedded and
// filesystem levels together, sorted and de-duplicated.
func ListPacks() []string { return packNames() }

// ListProfiles returns the profile names visible on this machine, embedded
// and filesystem levels together, sorted and de-duplicated. It is the profile
// half of ListPacks: the GUI's ops pane lists both, so an operator picks what
// to run without typing a name.
func ListProfiles() []string { return profileNames() }

func packNames() []string {
	seen := map[string]bool{}
	for _, name := range embeddedNames() {
		seen[name] = true
	}
	for _, dir := range PolicyDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			switch {
			case e.IsDir():
				if _, err := os.Stat(filepath.Join(dir, n, "checks.json")); err == nil {
					seen[n] = true
				}
			case strings.HasSuffix(n, ".json"):
				if strings.HasSuffix(n, ".profile.json") {
					continue
				}
				seen[strings.TrimSuffix(n, ".json")] = true
			}
		}
	}
	return sortedKeys(seen)
}

func profileNames() []string {
	seen := map[string]bool{}
	for _, name := range embeddedProfileNames() {
		seen[name] = true
	}
	for _, dir := range PolicyDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			switch {
			case e.IsDir():
				if _, err := os.Stat(filepath.Join(dir, n, "profile.json")); err == nil {
					seen[n] = true
				}
			case strings.HasSuffix(n, ".profile.json"):
				seen[strings.TrimSuffix(n, ".profile.json")] = true
			}
		}
	}
	return sortedKeys(seen)
}

func sortedKeys(seen map[string]bool) []string {
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ListEntries returns every pack and profile visible on this machine — the
// effective level of each name (the same resolution LoadPack/LoadProfile use)
// plus the optional scene metadata. A file that fails validation is left out,
// exactly as it could not run.
func ListEntries() []Entry {
	var out []Entry
	for _, name := range packNames() {
		if e, err := packEntry(name); err == nil {
			out = append(out, e)
		}
	}
	for _, name := range profileNames() {
		if e, err := profileEntry(name); err == nil {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// packEntry is the catalogue entry of one pack name: the file LoadPack would
// load, described by id (the name the ops pane selects by), kind, title,
// description, source level, check count and metadata.
func packEntry(name string) (Entry, error) {
	b, source, level, err := findPack(name)
	if err != nil {
		return Entry{}, err
	}
	var p Pack
	if err := json.Unmarshal(b, &p); err != nil {
		return Entry{}, fmt.Errorf("pack %s (%s): %w", name, source, err)
	}
	if err := validatePack(&p, name); err != nil {
		return Entry{}, fmt.Errorf("pack %s (%s): %w", name, source, err)
	}
	return Entry{
		ID: name, Kind: KindPack, Title: p.Title, Desc: p.Description,
		Source: level, Items: len(p.Checks), Meta: p.Meta,
	}, nil
}

// profileEntry is packEntry for a profile: Items is how many packs it runs.
func profileEntry(name string) (Entry, error) {
	b, source, level, err := findProfile(name)
	if err != nil {
		return Entry{}, err
	}
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return Entry{}, fmt.Errorf("profile %s (%s): %w", name, source, err)
	}
	if err := validateProfile(&p, name); err != nil {
		return Entry{}, fmt.Errorf("profile %s (%s): %w", name, source, err)
	}
	return Entry{
		ID: name, Kind: KindProfile, Title: p.Title, Desc: p.Description,
		Source: level, Items: len(p.Packs), Meta: p.Meta,
	}, nil
}

// SavePack validates one pack and writes it atomically to
// ~/.hufu-ssh/policies/<id>.json, returning that path. It never writes anywhere
// else: the embedded packs are compiled in and ./.hufu/policies is left alone.
// The document goes to a temporary file in the same directory and is renamed
// into place, so a crash or a full disk never leaves half a pack behind. A
// file with the same id in the user directory is replaced — that is what makes
// 编辑 work — and by findPack's documented order it then shadows an embedded
// pack of the same id.
func SavePack(p Pack) (string, error) {
	p.ID = strings.TrimSpace(p.ID)
	if err := ValidateName("pack", p.ID); err != nil {
		return "", err
	}
	if err := validatePack(&p, p.ID); err != nil {
		return "", err
	}
	dir := UserDir()
	if dir == "" {
		return "", errors.New("cannot locate the user policies directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".pack-*.tmp")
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
	target := filepath.Join(dir, p.ID+".json")
	if err := os.Rename(tmpName, target); err != nil {
		return "", err
	}
	cleanup = false
	return target, nil
}

// DeletePack removes one custom pack from ~/.hufu-ssh/policies. It never
// touches an embedded pack or the project level ./.hufu/policies: an id that
// only exists there is refused. The file name either comes from the validated
// id or is one os.ReadDir listed inside the user directory (a hand-written
// file whose declared id differs from its name), never from user input.
func DeletePack(id string) error {
	id = strings.TrimSpace(id)
	if err := ValidateName("pack", id); err != nil {
		return err
	}
	dir := UserDir()
	if dir == "" {
		return errors.New("cannot locate the user policies directory")
	}
	target := filepath.Join(dir, id+".json")
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		return os.Remove(target)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("pack %q is not a custom pack in %s", id, dir)
		}
		return err
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".profile.json") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, n))
		if rerr != nil {
			continue
		}
		var p Pack
		if json.Unmarshal(b, &p) != nil || p.ID != id {
			continue
		}
		return os.Remove(filepath.Join(dir, n))
	}
	return fmt.Errorf("pack %q is not a custom pack in %s", id, dir)
}

func findPack(name string) ([]byte, string, string, error) {
	for _, dir := range PolicyDirs() {
		for _, p := range []string{
			filepath.Join(dir, name, "checks.json"),
			filepath.Join(dir, name+".json"),
		} {
			b, err := os.ReadFile(p)
			if err == nil {
				return b, p, policyLevel(dir, p), nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, p, "", err
			}
		}
	}
	if b, err := embeddedPack(name); err == nil {
		return b, "embedded:packs/" + name + ".json", SourceEmbedded, nil
	}
	return nil, "", "", fmt.Errorf("unknown pack %q: not in ./.hufu/policies, ~/.hufu-ssh/policies or the built-in packs", name)
}

func findProfile(name string) ([]byte, string, string, error) {
	for _, dir := range PolicyDirs() {
		for _, p := range []string{
			filepath.Join(dir, name, "profile.json"),
			filepath.Join(dir, name+".profile.json"),
		} {
			b, err := os.ReadFile(p)
			if err == nil {
				return b, p, policyLevel(dir, p), nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, p, "", err
			}
		}
	}
	if b, err := embeddedPack(name + ".profile"); err == nil {
		return b, "embedded:packs/" + name + ".profile.json", SourceEmbedded, nil
	}
	return nil, "", "", fmt.Errorf("unknown profile %q: not in ./.hufu/policies, ~/.hufu-ssh/policies or the built-in packs", name)
}

// policyLevel says which level a found file belongs to: SourceUser for the
// flat file in ~/.hufu-ssh/policies (the one SavePack/DeletePack own), and
// SourceProject for everything else on disk (the project directory, and a
// directory-shaped pack/profile in any directory, which stays read-only).
func policyLevel(dir, file string) string {
	u := UserDir()
	if u != "" && samePath(dir, u) && samePath(filepath.Dir(file), dir) {
		return SourceUser
	}
	return SourceProject
}

func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

func validatePack(p *Pack, name string) error {
	if p.Schema > Schema {
		return fmt.Errorf("schema %d is newer than this build (%d)", p.Schema, Schema)
	}
	if p.ID == "" {
		p.ID = name
	}
	if err := ValidateDescription(p.Description); err != nil {
		return err
	}
	if err := ValidateMeta(p.Meta); err != nil {
		return err
	}
	if len(p.Checks) == 0 {
		return fmt.Errorf("pack has no checks")
	}
	seen := map[string]bool{}
	for i := range p.Checks {
		c := &p.Checks[i]
		if strings.TrimSpace(c.ID) == "" {
			return fmt.Errorf("check %d has no id", i)
		}
		if seen[c.ID] {
			return fmt.Errorf("duplicate check id %q", c.ID)
		}
		seen[c.ID] = true
		if err := validateCheck(*c); err != nil {
			return fmt.Errorf("check %q: %w", c.ID, err)
		}
	}
	return nil
}

func validateProfile(p *Profile, name string) error {
	if p.Schema > Schema {
		return fmt.Errorf("schema %d is newer than this build (%d)", p.Schema, Schema)
	}
	if p.ID == "" {
		p.ID = name
	}
	if err := ValidateDescription(p.Description); err != nil {
		return err
	}
	if err := ValidateMeta(p.Meta); err != nil {
		return err
	}
	if len(p.Packs) == 0 {
		return fmt.Errorf("no packs listed")
	}
	return nil
}

func validateCheck(c Check) error {
	kinds := 0
	if strings.TrimSpace(c.Path) != "" {
		kinds++
	}
	if len(c.All) > 0 {
		kinds++
	}
	if len(c.Any) > 0 {
		kinds++
	}
	if kinds != 1 {
		return fmt.Errorf("needs exactly one of path, all or any (found %d)", kinds)
	}
	if len(c.All) > 0 {
		for _, child := range c.All {
			if err := validateCheck(child); err != nil {
				return err
			}
		}
		return nil
	}
	if len(c.Any) > 0 {
		for _, child := range c.Any {
			if err := validateCheck(child); err != nil {
				return err
			}
		}
		return nil
	}
	op := strings.ToLower(strings.TrimSpace(c.Op))
	if op == "" {
		op = "eq"
	}
	if !operators[op] {
		return fmt.Errorf("unknown operator %q (want eq, ne, gt, lt, matches or not_matches)", c.Op)
	}
	if (op == "matches" || op == "not_matches") && c.Value != nil {
		if _, ok := c.Value.(string); !ok {
			return fmt.Errorf("operator %q needs a string pattern", op)
		}
	}
	return nil
}
