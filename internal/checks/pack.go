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

// Pack is one evaluable policy pack: a list of declarative checks.
type Pack struct {
	Schema  int     `json:"schema"`
	ID      string  `json:"id,omitempty"`
	Title   string  `json:"title,omitempty"`
	Version string  `json:"version,omitempty"`
	Checks  []Check `json:"checks"`
}

// Profile is a named set of packs to run together (for example a compliance
// baseline that is made of several packs).
type Profile struct {
	Schema int      `json:"schema"`
	ID     string   `json:"id,omitempty"`
	Title  string   `json:"title,omitempty"`
	Packs  []string `json:"packs"`
}

// PolicyDirs are the two filesystem levels a pack or a runbook can live in,
// most specific first: the project's ./.hufu/policies, then the user's
// ~/.hufu-ssh/policies. The embedded packs are the third level and are only
// read when neither directory has the file.
func PolicyDirs() []string {
	dirs := []string{filepath.Join(".", ".hufu", "policies")}
	if d, err := appdir.Dir(); err == nil {
		dirs = append(dirs, filepath.Join(d, "policies"))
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
	b, source, err := findPack(name)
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
	b, source, err := findProfile(name)
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return Profile{}, fmt.Errorf("profile %s (%s): %w", name, source, err)
	}
	if p.Schema > Schema {
		return Profile{}, fmt.Errorf("profile %s (%s): schema %d is newer than this build (%d)", name, source, p.Schema, Schema)
	}
	if len(p.Packs) == 0 {
		return Profile{}, fmt.Errorf("profile %s (%s): no packs listed", name, source)
	}
	if p.ID == "" {
		p.ID = name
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
func ListPacks() []string {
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
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ListProfiles returns the profile names visible on this machine, embedded
// and filesystem levels together, sorted and de-duplicated. It is the profile
// half of ListPacks: the GUI's ops pane lists both, so an operator picks what
// to run without typing a name.
func ListProfiles() []string {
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
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func findPack(name string) ([]byte, string, error) {
	var cands []string
	for _, dir := range PolicyDirs() {
		cands = append(cands,
			filepath.Join(dir, name, "checks.json"),
			filepath.Join(dir, name+".json"),
		)
	}
	for _, p := range cands {
		if b, err := os.ReadFile(p); err == nil {
			return b, p, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, p, err
		}
	}
	if b, err := embeddedPack(name); err == nil {
		return b, "embedded:packs/" + name + ".json", nil
	}
	return nil, "", fmt.Errorf("unknown pack %q: not in ./.hufu/policies, ~/.hufu-ssh/policies or the built-in packs", name)
}

func findProfile(name string) ([]byte, string, error) {
	var cands []string
	for _, dir := range PolicyDirs() {
		cands = append(cands,
			filepath.Join(dir, name, "profile.json"),
			filepath.Join(dir, name+".profile.json"),
		)
	}
	for _, p := range cands {
		if b, err := os.ReadFile(p); err == nil {
			return b, p, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, p, err
		}
	}
	if b, err := embeddedPack(name + ".profile"); err == nil {
		return b, "embedded:packs/" + name + ".profile.json", nil
	}
	return nil, "", fmt.Errorf("unknown profile %q: not in ./.hufu/policies, ~/.hufu-ssh/policies or the built-in packs", name)
}

func validatePack(p *Pack, name string) error {
	if p.Schema > Schema {
		return fmt.Errorf("schema %d is newer than this build (%d)", p.Schema, Schema)
	}
	if p.ID == "" {
		p.ID = name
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
