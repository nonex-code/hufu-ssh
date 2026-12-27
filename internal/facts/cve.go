package facts

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

// CVE baseline of a host (issue #43 phase 3).
//
// This is deliberately NOT a vulnerability scanner. There is no remote CVE
// database, no distribution backport knowledge and no total order over version
// strings: the only question asked is "is the installed version strictly older
// than the fixed version the list names, under a comparison this code can make
// with certainty?". Anything else -- the package is not installed, the list
// has no entry for it, an epoch or a packager convention the comparison does
// not model -- stays undecided and the check is SKIP. A miss is preferred to a
// wrong hit: a false FAIL costs the operator's trust in every other check.
//
// What the model assumes, and the operator must know:
//
//   - An entry says "fixed: X" and the comparison treats every installed
//     version older than X as vulnerable. A CVE that only affects a range
//     (regreSSHion: 8.5p1-9.7p1) therefore also flags older, unaffected
//     versions; each entry's note says so.
//   - Distribution backports are invisible: Ubuntu's 1:9.6p1-3ubuntu13.5 has an
//     epoch and is not compared at all (SKIP), while a backported package
//     without an epoch (sudo 1.8.31) still compares older than 1.9.5p2 and is
//     reported. The imported list (~/.hufu-ssh/cve/) is the escape hatch: an
//     entry with the same id there replaces the built-in one.
//   - Nothing is fetched from the network: the list is a file the operator
//     reviews. It is a starting point for a checklist, not a compliance claim.

// cveSchema is the newest CVE list schema this build understands.
const cveSchema = 1

// CVEEntry is one row of a CVE list: one package name, and the version that
// fixes the issue. An installed version strictly older than Fixed, under a
// comparison ComparePkgVersion can make with certainty, is reported as a hit.
type CVEEntry struct {
	ID       string `json:"id"`
	Package  string `json:"package"`
	Fixed    string `json:"fixed"`
	Severity string `json:"severity,omitempty"`
	Title    string `json:"title,omitempty"`
	// Note is free text about the entry's limits (which versions are really
	// affected, whether distributions backport the fix). It is carried for the
	// reader and never changes the matching rule.
	Note string `json:"note,omitempty"`
}

// CVEMatch is one decisive hit: the installed version is older than the fixed
// version the list names.
type CVEMatch struct {
	ID        string `json:"id"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed"`
	Severity  string `json:"severity,omitempty"`
}

// CVEFact is what the CVE match derived from the installed packages.
//
// Vulnerable is not omitempty and not a pointer, the same rule UsersFact and
// NetFact follow: when the list could actually be matched against the host's
// packages the array is present (possibly empty, so a clean host reaches PASS
// on `.count == 0`); when nothing could be decided -- no package list, an empty
// list, or a listed package whose version cannot be ordered with certainty --
// it stays null and the check is SKIP, never a false PASS. A definite hit is
// always reported, even when other entries stayed undecided.
type CVEFact struct {
	Vulnerable []CVEMatch `json:"vulnerable"`
}

// cveList is one CVE list file: the built-in cve.json or a file the operator
// dropped in ~/.hufu-ssh/cve.
type cveList struct {
	Schema  int        `json:"schema"`
	Comment string     `json:"comment,omitempty"`
	Source  string     `json:"source,omitempty"`
	Updated string     `json:"updated,omitempty"`
	Entries []CVEEntry `json:"entries"`
}

// builtinCVEJSON is the list compiled into the binary. The data is a file, not
// code: editing internal/facts/cve.json and rebuilding changes the baseline,
// and a user file overrides individual entries without a rebuild.
//
//go:embed cve.json
var builtinCVEJSON []byte

var (
	builtinCVEOnce sync.Once
	builtinCVEList []CVEEntry
	builtinCVEErr  error
)

// BuiltinCVEs is the CVE list compiled into the binary. It is a copy, so a
// caller cannot change what the next call returns.
func BuiltinCVEs() ([]CVEEntry, error) {
	builtinCVEOnce.Do(func() {
		builtinCVEList, builtinCVEErr = parseCVEList(builtinCVEJSON, "embedded cve.json")
	})
	if builtinCVEErr != nil {
		return nil, builtinCVEErr
	}
	return append([]CVEEntry(nil), builtinCVEList...), nil
}

// parseCVEList reads one list file. A list whose schema is newer than this
// build, whose JSON is broken, or that holds a row without an id, a package or
// a fixed version is refused as a whole and reported: a half-understood list
// must not quietly shrink to "no vulnerabilities".
func parseCVEList(b []byte, name string) ([]CVEEntry, error) {
	var l cveList
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if l.Schema > cveSchema {
		return nil, fmt.Errorf("%s: schema %d is newer than this build (%d)", name, l.Schema, cveSchema)
	}
	out := make([]CVEEntry, 0, len(l.Entries))
	seen := map[string]bool{}
	for i, e := range l.Entries {
		e.ID = strings.TrimSpace(e.ID)
		e.Package = strings.TrimSpace(e.Package)
		e.Fixed = strings.TrimSpace(e.Fixed)
		if e.ID == "" || e.Package == "" || e.Fixed == "" {
			return nil, fmt.Errorf("%s: entry %d needs id, package and fixed", name, i+1)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("%s: duplicate entry %s", name, e.ID)
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	return out, nil
}

// CVEDir is ~/.hufu-ssh/cve: where the operator drops additional *.json lists.
// They are merged with the built-in list and an entry with the same id in a
// user file replaces the built-in one, so a distribution's real fixed version
// can be pinned without touching the binary. Empty when the home directory
// cannot be located.
func CVEDir() string {
	d, err := appdir.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "cve")
}

// CVEs returns the CVE list in effect and the problems met while reading it:
// the built-in list merged with every ~/.hufu-ssh/cve/*.json, in file-name
// order, later entries overriding earlier ones of the same id. The result is
// sorted by id so the derived facts are stable from run to run.
//
// A user file that cannot be read or parsed is left out and reported in notes
// (the caller records them in Unsupported); it never silently replaces the
// built-in list with nothing.
func CVEs() (entries []CVEEntry, notes []string) {
	byID := map[string]CVEEntry{}
	var order []string
	add := func(e CVEEntry) {
		if _, ok := byID[e.ID]; !ok {
			order = append(order, e.ID)
		}
		byID[e.ID] = e
	}
	builtin, err := BuiltinCVEs()
	if err != nil {
		notes = append(notes, "cve: "+err.Error())
	}
	for _, e := range builtin {
		add(e)
	}
	dir := CVEDir()
	if dir == "" {
		return mergeCVEList(byID, order), notes
	}
	items, rerr := os.ReadDir(dir)
	if rerr != nil {
		if !errors.Is(rerr, os.ErrNotExist) {
			notes = append(notes, "cve: "+dir+": "+rerr.Error())
		}
		return mergeCVEList(byID, order), notes
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		if it.IsDir() || !strings.HasSuffix(it.Name(), ".json") {
			continue
		}
		names = append(names, it.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		p := filepath.Join(dir, name)
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			notes = append(notes, "cve: "+p+": "+rerr.Error())
			continue
		}
		list, perr := parseCVEList(b, p)
		if perr != nil {
			notes = append(notes, "cve: "+perr.Error())
			continue
		}
		for _, e := range list {
			add(e)
		}
	}
	return mergeCVEList(byID, order), notes
}

func mergeCVEList(byID map[string]CVEEntry, order []string) []CVEEntry {
	out := make([]CVEEntry, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// deriveCVE fills f.CVE from the installed packages and the list. It never
// guesses:
//
//   - a listed package that is not installed is simply not affected (no hit);
//   - a definite hit (the version is older than the fixed version, decided)
//     is always reported, so an undecided neighbour can never hide it;
//   - a hitless host reaches PASS (an empty array) only when every installed
//     package the list names could be compared;
//   - otherwise -- no package list, an empty list, nothing of the list
//     installed, or a listed package whose version cannot be ordered (an
//     epoch, a packager's letter convention, two builds of one name at
//     different versions) -- the field stays null so the check is SKIP.
//
// The undecided entries are named in Unsupported, so the operator sees why the
// check skipped instead of being handed a clean bill of health.
func deriveCVE(f *Facts, entries []CVEEntry) {
	if len(f.Installed) == 0 || len(entries) == 0 {
		return
	}
	installed := make(map[string]string, len(f.Installed))
	ambiguous := map[string]bool{}
	for _, p := range f.Installed {
		if old, dup := installed[p.Name]; dup && old != p.Version {
			// Two architectures of one name at different versions: there is
			// no single installed version to compare.
			ambiguous[p.Name] = true
			continue
		}
		installed[p.Name] = p.Version
	}
	hits := []CVEMatch{}
	compared, undecided := 0, 0
	var notes []string
	for _, e := range entries {
		ver, ok := installed[e.Package]
		if !ok {
			continue // the package is not installed: this CVE cannot affect it
		}
		if ambiguous[e.Package] {
			undecided++
			notes = append(notes, e.Package+" is installed at more than one version")
			continue
		}
		cmp, decided := ComparePkgVersion(ver, e.Fixed)
		if !decided {
			undecided++
			notes = append(notes, e.Package+" "+ver+" against fixed "+e.Fixed)
			continue
		}
		compared++
		if cmp < 0 {
			hits = append(hits, CVEMatch{
				ID: e.ID, Package: e.Package, Installed: ver, Fixed: e.Fixed,
				Severity: e.Severity,
			})
		}
	}
	if undecided > 0 {
		f.Unsupported = append(f.Unsupported, fmt.Sprintf(
			"cve: %d listed package(s) could not be compared (%s); the check is SKIP unless a definite hit is found",
			undecided, strings.Join(notes, "; ")))
	}
	if len(hits) == 0 && (compared == 0 || undecided > 0) {
		return // nothing decided: the field stays null and the check SKIPs
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].ID != hits[j].ID {
			return hits[i].ID < hits[j].ID
		}
		return hits[i].Package < hits[j].Package
	})
	f.CVE.Vulnerable = hits
}

// ComparePkgVersion compares an installed version with the fixed version of a
// list entry: it returns -1 when installed is older, 0 when the two are the
// same, 1 when installed is newer, and ok=false when they cannot be ordered
// with certainty.
//
// The comparison is deliberately narrow (prefer a miss to a wrong hit):
//
//   - both versions are cut into runs of digits and runs of ASCII letters,
//     with '.', '-', '+', '_' and '~' as separators;
//   - anything else -- notably an epoch ("1:9.6p1-3ubuntu13.5"), a space or a
//     non-ASCII byte -- makes the pair incomparable, because the ordering it
//     implies (epochs, Debian's '~', RPM's tilde) is not modelled here;
//   - digit runs compare numerically, so "9.3p2" > "9.3p1" and
//     "3.0.13-0ubuntu3.9" > "3.0.13-0ubuntu3.5" are decided;
//   - letter runs compare only for equality: "9.6p1" against "9.6q1" or
//     "1.0rc1" against "1.0" is not decided, since whether letters sort before
//     the release among themselves is a packager's convention;
//   - one version running out of runs while the other still has some is not
//     decided either ("9.3" against "9.3p1", "1.0" against "1.0.0"), for the
//     same reason.
func ComparePkgVersion(installed, fixed string) (cmp int, ok bool) {
	a, aok := splitVersion(installed)
	b, bok := splitVersion(fixed)
	if !aok || !bok {
		return 0, false
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		xn, xnum := isAllDigits(x)
		yn, ynum := isAllDigits(y)
		switch {
		case xnum && ynum:
			na, err1 := strconv.ParseUint(xn, 10, 64)
			nb, err2 := strconv.ParseUint(yn, 10, 64)
			if err1 != nil || err2 != nil {
				return 0, false // a digit run too large to hold: do not guess
			}
			if na != nb {
				if na < nb {
					return -1, true
				}
				return 1, true
			}
		case xnum != ynum:
			return 0, false // a number against letters: no order we can trust
		default:
			if !strings.EqualFold(x, y) {
				return 0, false // "rc" against "p": depends on the convention
			}
		}
	}
	if len(a) != len(b) {
		return 0, false // one version has more parts than the other
	}
	return 0, true
}

// splitVersion cuts a version string into its runs of digits and ASCII
// letters and reports whether it fits the grammar ComparePkgVersion models.
// ok is false for an empty version, a character outside the grammar, or an
// absurdly long string.
func splitVersion(v string) (tokens []string, ok bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 128 {
		return nil, false
	}
	for i := 0; i < len(v); {
		c := v[i]
		switch {
		case isDigitByte(c):
			j := i
			for j < len(v) && isDigitByte(v[j]) {
				j++
			}
			tokens = append(tokens, v[i:j])
			i = j
		case isLetterByte(c):
			j := i
			for j < len(v) && isLetterByte(v[j]) {
				j++
			}
			tokens = append(tokens, v[i:j])
			i = j
		case c == '.' || c == '-' || c == '+' || c == '_' || c == '~':
			i++
		default:
			return nil, false
		}
	}
	if len(tokens) == 0 || len(tokens) > 32 {
		return nil, false
	}
	return tokens, true
}

func isDigitByte(c byte) bool  { return c >= '0' && c <= '9' }
func isLetterByte(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// isAllDigits reports whether s is a non-empty run of digits, returning it
// unchanged (leading zeros are fine for strconv base 10).
func isAllDigits(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if !isDigitByte(s[i]) {
			return "", false
		}
	}
	return s, true
}
