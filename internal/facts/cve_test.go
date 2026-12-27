package facts

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolateHome points HOME at a temp dir so ~/.hufu-ssh/cve is empty and the
// test does not depend on what the developer has imported.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// installedBlock renders a collector output whose only section is installed.
func installedBlock(lines ...string) string {
	return "## hufu-facts:installed\n" + strings.Join(lines, "\n") + "\n## hufu-facts:end\n"
}

// The installed block is one row per package: dpkg-query prints the status
// words as well, rpm prints only name and version. A package removed but kept
// with its config files ("deinstall ok config-files") must not count as
// installed, or a CVE would be reported for a package the host no longer has.
func TestParseInstalledDpkgAndRpmSamples(t *testing.T) {
	dpkg := installedBlock(
		"install ok installed openssh-server 9.6p1-3ubuntu13.5",
		"install ok installed openssl 3.0.13-0ubuntu3.5",
		"hold ok installed libssl3 3.0.13-0ubuntu3.5",
		"deinstall ok config-files sudo 1.8.31",
		"purge ok not-installed nginx 1.18.0",
	)
	f := ParseWithCVEs(dpkg, time.Now(), nil)
	if len(f.Installed) != 3 {
		t.Fatalf("dpkg installed = %+v, want the 3 installed packages only", f.Installed)
	}
	if f.Installed[0] != (Package{Name: "openssh-server", Version: "9.6p1-3ubuntu13.5"}) {
		t.Fatalf("dpkg row 0 = %+v", f.Installed[0])
	}
	// A held package is installed: its selection word must not filter it out.
	if f.Installed[2] != (Package{Name: "libssl3", Version: "3.0.13-0ubuntu3.5"}) {
		t.Fatalf("held package = %+v", f.Installed[2])
	}

	rpm := installedBlock(
		"openssh-server 9.3p2-1.el9",
		"openssl 3.0.7-24.el9",
		"sudo 1.9.5p2-1.el9",
	)
	f = ParseWithCVEs(rpm, time.Now(), nil)
	if len(f.Installed) != 3 || f.Installed[1] != (Package{Name: "openssl", Version: "3.0.7-24.el9"}) {
		t.Fatalf("rpm installed = %+v", f.Installed)
	}

	// A multi-arch row carries :arch; the name is what a list entry matches.
	arch := ParseWithCVEs(installedBlock("install ok installed libssl3:amd64 3.0.13-0ubuntu3.5"), time.Now(), nil)
	if len(arch.Installed) != 1 || arch.Installed[0].Name != "libssl3" {
		t.Fatalf("arch suffix not stripped: %+v", arch.Installed)
	}
}

// A package that was only removed-with-config-files leaves a stale version in
// dpkg's database. It must never become a CVE hit.
func TestRemovedPackageWithConfigFilesIsNotVulnerable(t *testing.T) {
	entries := []CVEEntry{
		{ID: "CVE-2021-3156", Package: "sudo", Fixed: "1.9.5p2", Severity: "high"},
		{ID: "CVE-2024-6387", Package: "openssh-server", Fixed: "9.8p1", Severity: "high"},
	}
	f := ParseWithCVEs(installedBlock(
		"install ok installed openssh-server 9.8p1",
		"deinstall ok config-files sudo 1.8.31",
	), time.Now(), entries)
	if f.CVE.Vulnerable == nil {
		t.Fatalf("a decided snapshot must carry the array: %+v", f)
	}
	if len(f.CVE.Vulnerable) != 0 {
		t.Fatalf("a removed package became a hit: %+v", f.CVE.Vulnerable)
	}
	for _, p := range f.Installed {
		if p.Name == "sudo" {
			t.Fatalf("a removed package was listed as installed: %+v", f.Installed)
		}
	}
}

// No package manager answered, the block was cut at the capture limit, or it
// held only noise: the field stays nil so the CVE facts stay absent (SKIP)
// instead of claiming a clean host.
func TestParseInstalledUnavailable(t *testing.T) {
	// No block at all: a snapshot cached before schema 4, or a host that never
	// answered.
	f := ParseWithCVEs("## hufu-facts:os\nid=ubuntu\n## hufu-facts:end\n", time.Now(), nil)
	if f.Installed != nil {
		t.Fatalf("installed = %+v, want nil without the block", f.Installed)
	}

	// Empty block: neither dpkg-query nor rpm exists (or the database is
	// unreadable). This is not an empty host.
	empty := ParseWithCVEs(installedBlock(), time.Now(), nil)
	if empty.Installed != nil {
		t.Fatalf("installed = %+v, want nil on an empty block", empty.Installed)
	}
	if !strings.Contains(strings.Join(empty.Unsupported, "\n"), "installed:") {
		t.Fatalf("unsupported = %q, want an installed note", empty.Unsupported)
	}

	// Reached the same cap the collector's head applies: the package a CVE
	// names may be among the lost rows.
	rows := make([]string, installedLimit)
	for i := range rows {
		rows[i] = "pkg" + strings.Repeat("x", i%3) + " 1.0"
	}
	cut := ParseWithCVEs(installedBlock(rows...), time.Now(), nil)
	if cut.Installed != nil {
		t.Fatalf("installed = %d rows, want nil from a cut list", len(cut.Installed))
	}
	if !strings.Contains(strings.Join(cut.Unsupported, "\n"), "installed: package list reached the capture limit") {
		t.Fatalf("unsupported = %q", cut.Unsupported)
	}

	// Only noise: a parser must not invent a name or a version.
	noise := ParseWithCVEs(installedBlock("Package Version Extra", "broken row with four fields", "onlyname"), time.Now(), nil)
	if noise.Installed != nil {
		t.Fatalf("installed = %+v, want nil from noise", noise.Installed)
	}
} // ComparePkgVersion decides only what it can decide: digits compare, letters
// compare for equality, and everything a packager's convention could order
// differently (epochs, letters, missing parts) is left undecided.
func TestComparePkgVersion(t *testing.T) {
	cases := []struct {
		installed, fixed string
		cmp              int
		ok               bool
	}{
		{"9.6p1", "9.6p1", 0, true},
		{"9.3p1", "9.3p2", -1, true},
		{"9.8p1", "9.6p1", 1, true},
		{"9.6p1", "9.8p1", -1, true},
		{"3.0.13-0ubuntu3.5", "3.0.13-0ubuntu3.9", -1, true},
		{"3.0.13-0ubuntu3.9", "3.0.13-0ubuntu3.5", 1, true},
		{"1.9.5p1", "1.9.5p2", -1, true},
		{"01.2", "1.2", 0, true}, // leading zeros: numerically the same

		// Not decidable: an epoch (dpkg "1:9.6p1-3ubuntu13.5", rpm "1:...").
		{"1:9.6p1-3ubuntu13.5", "9.6p1", 0, false},
		{"9.6p1", "1:9.6p1", 0, false},
		// Letters that differ: whether "rc" or "p" sorts lower is a convention.
		{"9.6p1", "9.6q1", 0, false},
		{"1.0rc1", "1.0", 0, false},
		// One side has more parts: "9.3" against "9.3p1" depends on the scheme.
		{"9.3", "9.3p1", 0, false},
		{"9.6p1", "9.6", 0, false},
		{"1.0", "1.0.0", 0, false},
		// A number against letters, an empty version and stray punctuation.
		{"1.0p1", "1.0.1", 0, false},
		{"", "1.0", 0, false},
		{"1.0", "", 0, false},
		{"1.0 beta", "1.0", 0, false},
		{"1.0：x", "1.0", 0, false},
	}
	for _, c := range cases {
		cmp, ok := ComparePkgVersion(c.installed, c.fixed)
		if ok != c.ok || (ok && cmp != c.cmp) {
			t.Errorf("ComparePkgVersion(%q, %q) = %d, %v; want %d, %v",
				c.installed, c.fixed, cmp, ok, c.cmp, c.ok)
		}
	}
}

// The matching rule: hit only when the package is installed, the versions can
// be ordered with certainty and installed < fixed. Everything else is skipped
// -- never reported and never counted as a pass either.
func TestDeriveCVEHitNoHitSkip(t *testing.T) {
	entries := []CVEEntry{
		{ID: "CVE-2024-6387", Package: "openssh-server", Fixed: "9.8p1", Severity: "high"},
		{ID: "CVE-2021-3156", Package: "sudo", Fixed: "1.9.5p2", Severity: "high"},
		{ID: "CVE-2022-0778", Package: "openssl", Fixed: "3.0.2", Severity: "high"},
	}
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)

	// Hit: 9.3p1 < 9.8p1; sudo 1.9.5p1 < 1.9.5p2.
	f := ParseWithCVEs(installedBlock("openssh-server 9.3p1", "sudo 1.9.5p1"), now, entries)
	if f.CVE.Vulnerable == nil || len(f.CVE.Vulnerable) != 2 {
		t.Fatalf("vulnerable = %+v, want 2 hits", f.CVE.Vulnerable)
	}
	if f.CVE.Vulnerable[0].ID != "CVE-2021-3156" || f.CVE.Vulnerable[0].Installed != "1.9.5p1" || f.CVE.Vulnerable[0].Fixed != "1.9.5p2" {
		t.Fatalf("hit 0 = %+v", f.CVE.Vulnerable[0])
	}
	if f.CVE.Vulnerable[1].ID != "CVE-2024-6387" || f.CVE.Vulnerable[1].Severity != "high" {
		t.Fatalf("hit 1 = %+v", f.CVE.Vulnerable[1])
	}
	if v, ok := Resolve(f, "cve.vulnerable.count"); !ok || stringify(v) != "2" {
		t.Fatalf("cve.vulnerable.count = %v ok=%v", v, ok)
	}

	// No hit: equal to the fixed version, newer than it, or the package is not
	// installed at all. The array is present and empty (a PASS for the pack).
	f = ParseWithCVEs(installedBlock("openssh-server 9.8p1", "sudo 1.9.5p4"), now, entries)
	if f.CVE.Vulnerable == nil || len(f.CVE.Vulnerable) != 0 {
		t.Fatalf("vulnerable = %+v, want an empty array", f.CVE.Vulnerable)
	}
	if v, ok := Resolve(f, "cve.vulnerable.count"); !ok || stringify(v) != "0" {
		t.Fatalf("cve.vulnerable.count = %v ok=%v, want 0", v, ok)
	}

	// SKIP: versions that cannot be ordered (an epoch here, a letter
	// convention) and two builds of one name at different versions. Nothing
	// was compared, so the array stays nil: an unknown version must not turn
	// into a clean host.
	f = ParseWithCVEs(installedBlock(
		"openssh-server 1:9.3p1-1ubuntu1",
		"sudo 1.9.5p2-1rc",
		"openssl 3.0.1",
		"openssl 3.0.9",
	), now, entries)
	if f.CVE.Vulnerable != nil {
		t.Fatalf("undecidable comparisons produced a verdict: %+v", f.CVE.Vulnerable)
	}
	if _, ok := Resolve(f, "cve.vulnerable.count"); ok {
		t.Fatal("cve.vulnerable.count resolved although nothing was comparable")
	}
	if !strings.Contains(strings.Join(f.Unsupported, "\n"), "cve: 3 listed package(s) could not be compared") {
		t.Fatalf("unsupported = %q, want the undecided entries named", f.Unsupported)
	}

	// A definite hit is never hidden by an undecided neighbour.
	f = ParseWithCVEs(installedBlock("openssh-server 1:9.3p1-1ubuntu1", "sudo 1.9.5p1"), now, entries)
	if f.CVE.Vulnerable == nil || len(f.CVE.Vulnerable) != 1 || f.CVE.Vulnerable[0].ID != "CVE-2021-3156" {
		t.Fatalf("a hit was hidden by an undecided entry: %+v", f.CVE.Vulnerable)
	}

	// SKIP: none of the packages the list names is installed, so the list says
	// nothing about this host: no hit, but no verdict either.
	f = ParseWithCVEs(installedBlock("nginx 1.24.0"), now, entries)
	if f.CVE.Vulnerable != nil {
		t.Fatalf("a host the list does not cover was judged: %+v", f.CVE.Vulnerable)
	}

	// SKIP: the host reported no packages at all -> the field stays nil.
	f = ParseWithCVEs("## hufu-facts:os\nid=rocky\n## hufu-facts:end\n", now, entries)
	if f.CVE.Vulnerable != nil {
		t.Fatalf("vulnerable = %+v, want nil without an installed list", f.CVE.Vulnerable)
	}
	if _, ok := Resolve(f, "cve.vulnerable.count"); ok {
		t.Fatal("cve.vulnerable.count must not resolve without an installed list")
	}

	// SKIP: no list at all is no verdict, not "zero vulnerabilities".
	f = ParseWithCVEs(installedBlock("openssh-server 9.3p1"), now, nil)
	if f.CVE.Vulnerable != nil {
		t.Fatalf("vulnerable = %+v, want nil with an empty list", f.CVE.Vulnerable)
	}
	if _, ok := Resolve(f, "cve.vulnerable.count"); ok {
		t.Fatal("cve.vulnerable.count must not resolve with an empty list")
	}
}

// The embedded list is data, not code: it must parse, carry the fields a
// finding needs, and actually match an old OpenSSH.
func TestBuiltinCVEListIsUsable(t *testing.T) {
	entries, err := BuiltinCVEs()
	if err != nil {
		t.Fatalf("built-in list: %v", err)
	}
	if len(entries) < 3 || len(entries) > 8 {
		t.Fatalf("built-in list has %d entries, want the small starter list (3-8)", len(entries))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.ID == "" || e.Package == "" || e.Fixed == "" {
			t.Fatalf("entry lacks a field: %+v", e)
		}
		if e.Title == "" || e.Severity == "" {
			t.Fatalf("entry %s lacks title or severity: %+v", e.ID, e)
		}
		switch e.Severity {
		case "low", "medium", "high", "critical":
		default:
			t.Fatalf("entry %s has an unknown severity %q", e.ID, e.Severity)
		}
		if seen[e.ID] {
			t.Fatalf("duplicate entry %s", e.ID)
		}
		seen[e.ID] = true
	}
	// The list is a copy: changing it must not change the next call.
	entries[0].Fixed = "999.0"
	again, err := BuiltinCVEs()
	if err != nil || again[0].Fixed == "999.0" {
		t.Fatalf("BuiltinCVEs returned the internal slice: %+v err=%v", again[0], err)
	}

	// A host that is clearly behind on OpenSSH hits at least one entry.
	f := ParseWithCVEs(installedBlock("openssh-server 9.3p1", "openssl 3.0.1"), time.Now(), again)
	if len(f.CVE.Vulnerable) == 0 {
		t.Fatal("an old openssh-server/openssl matched nothing in the built-in list")
	}
	for _, m := range f.CVE.Vulnerable {
		if m.Package == "openssh-server" && strings.HasPrefix(m.ID, "CVE-") == false {
			t.Fatalf("hit without a CVE id: %+v", m)
		}
	}
}

// A list file with a row that cannot be used is refused as a whole and
// reported: a half-read list must not quietly shrink to "nothing found".
func TestParseCVEListRejectsBrokenEntries(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"missing id", `{"schema":1,"entries":[{"package":"sudo","fixed":"1.9.5p2"}]}`, "needs id, package and fixed"},
		{"missing package", `{"schema":1,"entries":[{"id":"CVE-2099-0001","fixed":"1.0"}]}`, "needs id, package and fixed"},
		{"missing fixed", `{"schema":1,"entries":[{"id":"CVE-2099-0001","package":"sudo"}]}`, "needs id, package and fixed"},
		{"blank fixed", `{"schema":1,"entries":[{"id":"CVE-2099-0001","package":"sudo","fixed":"  "}]}`, "needs id, package and fixed"},
		{"duplicate id", `{"schema":1,"entries":[{"id":"CVE-2099-0001","package":"sudo","fixed":"1.0"},{"id":"CVE-2099-0001","package":"sudo","fixed":"2.0"}]}`, "duplicate entry CVE-2099-0001"},
		{"future schema", `{"schema":2,"entries":[]}`, "is newer than this build"},
		{"broken json", `{`, ""},
	}
	for _, c := range cases {
		got, err := parseCVEList([]byte(c.body), "x.json")
		if err == nil {
			t.Errorf("%s: accepted as %+v", c.name, got)
			continue
		}
		if got != nil {
			t.Errorf("%s: returned %+v together with an error", c.name, got)
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	// The whole file goes, even when only one of its rows is broken: the one
	// good row must not survive as a partial list.
	mixed := `{"schema":1,"entries":[
	  {"id":"CVE-2099-0001","package":"sudo","fixed":"1.9.5p2"},
	  {"id":"CVE-2099-0002","package":"openssl"}
	]}`
	if got, err := parseCVEList([]byte(mixed), "mixed.json"); err == nil || len(got) != 0 {
		t.Fatalf("a partly broken file was accepted: %+v err=%v", got, err)
	}
}

// A user file in ~/.hufu-ssh/cve is merged with the built-in list; the same id
// overrides the built-in entry, a new id is added, and a broken file is
// reported and ignored rather than taken as an empty list.
func TestCVEsMergeUserDirectory(t *testing.T) {
	home := isolateHome(t)
	dir := filepath.Join(home, ".hufu-ssh", "cve")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCVE := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCVE("10-local.json", `{
  "schema": 1,
  "entries": [
    {"id": "CVE-2022-0778", "package": "openssl", "fixed": "1.1.1n", "severity": "high", "title": "distro pin"},
    {"id": "CVE-2099-0001", "package": "nginx", "fixed": "1.25.4", "severity": "medium", "title": "local entry"}
  ]
}`)
	writeCVE("20-broken.json", `{not json`)
	writeCVE("30-future.json", `{"schema": 99, "entries": []}`)
	writeCVE("40-missing-fixed.json", `{
  "schema": 1,
  "entries": [
    {"id": "CVE-2099-0002", "package": "curl", "fixed": "8.0.0", "severity": "low", "title": "usable row"},
    {"id": "CVE-2099-0003", "package": "curl", "severity": "low", "title": "no fixed version"}
  ]
}`)
	writeCVE("notes.txt", `ignored: not a .json file`)

	entries, notes := CVEs()
	byID := map[string]CVEEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	if got := byID["CVE-2022-0778"]; got.Fixed != "1.1.1n" || got.Package != "openssl" {
		t.Fatalf("user entry did not override the built-in one: %+v", got)
	}
	if _, ok := byID["CVE-2099-0001"]; !ok {
		t.Fatalf("user entry was not merged in: %+v", entries)
	}
	if got := byID["CVE-2024-6387"]; got.Fixed != "9.8p1" {
		t.Fatalf("built-in entry disappeared: %+v", got)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "20-broken.json") || !strings.Contains(joined, "30-future.json") || !strings.Contains(joined, "40-missing-fixed.json") {
		t.Fatalf("broken user files were not reported: %q", notes)
	}
	// A file whose row lacks a fixed version is refused as a whole: neither of
	// its entries is used, not even the complete one next to it.
	if _, ok := byID["CVE-2099-0002"]; ok {
		t.Fatalf("an entry from a partly broken file was merged in: %+v", byID["CVE-2099-0002"])
	}
	if _, ok := byID["CVE-2099-0003"]; ok {
		t.Fatalf("an entry without a fixed version was merged in: %+v", byID["CVE-2099-0003"])
	}
	if !strings.Contains(joined, "needs id, package and fixed") {
		t.Fatalf("the reason for refusing the file is missing: %q", notes)
	}
	if strings.Contains(joined, "notes.txt") {
		t.Fatalf("a non-json file was read as a list: %q", notes)
	}
	// The list is sorted by id, so the derived facts are stable.
	for i := 1; i < len(entries); i++ {
		if entries[i-1].ID > entries[i].ID {
			t.Fatalf("entries are not sorted by id: %s before %s", entries[i-1].ID, entries[i].ID)
		}
	}

	// Parse is the path the CLI and the window use, so it must pick the user
	// list up: an entry pinned to the host's real version turns the hit off.
	f := Parse(installedBlock("openssl 1.1.1w"), time.Now())
	for _, m := range f.CVE.Vulnerable {
		if m.ID == "CVE-2022-0778" {
			t.Fatalf("the user override (fixed 1.1.1n) was not used: %+v", m)
		}
	}
	f = Parse(installedBlock("nginx 1.24.0"), time.Now())
	if len(f.CVE.Vulnerable) != 1 || f.CVE.Vulnerable[0].ID != "CVE-2099-0001" {
		t.Fatalf("the imported entry did not match: %+v", f.CVE.Vulnerable)
	}
	// The broken files are named in Unsupported so the operator can see why
	// their list is incomplete.
	if !strings.Contains(strings.Join(f.Unsupported, "\n"), "cve: ") {
		t.Fatalf("unsupported = %q, want a cve note", f.Unsupported)
	}
}

// A snapshot cached before schema 4 has no installed list and no cve block.
// facts.Load does not compare schema_version, so the nil field is the only
// guard: the path must not resolve, and the check stays SKIP.
func TestOldCacheSnapshotWithoutInstalledStaysSkip(t *testing.T) {
	old := `{
  "schema_version": 3,
  "collected_at": "2026-01-02T03:04:05Z",
  "packages": [{"name": "openssh-server", "version": "1:9.6p1-3ubuntu13.5"}]
}`
	path := filepath.Join(t.TempDir(), "old.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.SchemaVersion != 3 || f.Installed != nil || f.CVE.Vulnerable != nil {
		t.Fatalf("old snapshot loaded as installed=%v cve=%+v", f.Installed, f.CVE)
	}
	if _, ok := Resolve(f, "cve.vulnerable.count"); ok {
		t.Fatal("cve.vulnerable.count resolved on a schema-3 snapshot, want SKIP")
	}
	// Even the queried packages block (openssh-server 1:...) must not be used
	// as an installed list: it is one package the caller asked about.
	if b, err := json.Marshal(f); err != nil || strings.Contains(string(b), `"installed"`) {
		t.Fatalf("json = %s err=%v", b, err)
	}
}

// The collector block must stay POSIX sh and read-only: no sudo, no backtick,
// no command substitution added beyond what the script already had, and the
// two package managers in the documented order.
func TestCollectCommandInstalledBlock(t *testing.T) {
	probe := installedProbe(t)
	for _, bad := range []string{"sudo", "`", "$("} {
		if strings.Contains(probe, bad) {
			t.Fatalf("the installed probe contains %q: %s", bad, probe)
		}
	}
	for _, want := range []string{
		"command -v dpkg-query >/dev/null 2>&1",
		`dpkg-query -W -f='${Status} ${Package} ${Version}\n'`,
		"command -v rpm >/dev/null 2>&1",
		`rpm -qa --qf '%{NAME} %{VERSION}-%{RELEASE}\n'`,
		"head -2000",
	} {
		if !strings.Contains(probe, want) {
			t.Fatalf("the installed probe lacks %q: %s", want, probe)
		}
	}
	// dpkg comes first: a host with both (a dpkg-based host with rpm installed)
	// should answer with the distribution's own database.
	if strings.Index(probe, "dpkg-query") > strings.Index(probe, "rpm -qa") {
		t.Fatalf("rpm is asked before dpkg-query: %s", probe)
	}

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available to syntax-check the collection script")
	}
	if out, err := exec.Command(sh, "-n", "-c", CollectCommand).CombinedOutput(); err != nil {
		t.Fatalf("CollectCommand is not valid POSIX sh: %v\n%s", err, out)
	}

	// Run the exact line the remote host gets with a stub dpkg-query: the
	// output must be the rows the parser reads, and a package that was removed
	// with its config files kept must not survive the parse.
	cmd := exec.Command(sh, "-c",
		"dpkg-query() { printf 'install ok installed openssh-server 9.6p1\\n'; printf 'install ok installed openssl 3.0.13\\n'; printf 'deinstall ok config-files sudo 1.8.31\\n'; }\n"+probe+"\ntrue\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh failed: %v\n%s", err, out)
	}
	f := ParseWithCVEs(string(out), time.Now(), nil)
	if len(f.Installed) != 2 || f.Installed[0] != (Package{Name: "openssh-server", Version: "9.6p1"}) ||
		f.Installed[1] != (Package{Name: "openssl", Version: "3.0.13"}) {
		t.Fatalf("probe output parsed as %+v:\n%s", f.Installed, out)
	}

	// With no dpkg-query and no rpm in PATH the block is empty, not a clean
	// host: the parsed snapshot must report it as unsupported and keep nil.
	emptyPath := t.TempDir()
	cmd = exec.Command(sh, "-c", probe+"\ntrue\n")
	cmd.Env = []string{"PATH=" + emptyPath}
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh failed without package managers: %v\n%s", err, out)
	}
	f = ParseWithCVEs(string(out), time.Now(), nil)
	if f.Installed != nil {
		t.Fatalf("installed = %+v without a package manager, want nil:\n%s", f.Installed, out)
	}
	if !strings.Contains(strings.Join(f.Unsupported, "\n"), "installed:") {
		t.Fatalf("unsupported = %q, want an installed note", f.Unsupported)
	}

	// The rpm branch, with only rpm on PATH. head is a builtin-only stub so the
	// run needs no external binary at all (an empty PATH is what makes
	// dpkg-query and rpm absent on a host that has them).
	headStub := "head() { n=0; while IFS= read -r line; do n=$((n+1)); [ \"$n\" -le 2000 ] || break; printf '%s\\n' \"$line\"; done; }\n"
	cmd = exec.Command(sh, "-c", headStub+"rpm() { printf 'openssh-server 9.3p2-1.el9\\n'; }\n"+probe+"\ntrue\n")
	cmd.Env = []string{"PATH=" + emptyPath}
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh failed with the rpm stub: %v\n%s", err, out)
	}
	f = ParseWithCVEs(string(out), time.Now(), nil)
	if len(f.Installed) != 1 || f.Installed[0] != (Package{Name: "openssh-server", Version: "9.3p2-1.el9"}) {
		t.Fatalf("rpm probe parsed as %+v:\n%s", f.Installed, out)
	}
}

// installedProbe extracts the installed line of CollectCommand, so the test
// runs the exact shell the remote host gets.
func installedProbe(t *testing.T) string {
	t.Helper()
	start := strings.Index(CollectCommand, `printf '## hufu-facts:installed\n'`)
	if start < 0 {
		t.Fatal("CollectCommand has no installed block")
	}
	rest := CollectCommand[start:]
	end := strings.Index(rest, "\n")
	if end < 0 {
		t.Fatal("the installed block is not a single line")
	}
	return rest[:end]
}
