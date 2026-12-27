package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// issue #43 phase 3: the cve-baseline pack is an ordinary pack reading the
// derived cve.vulnerable array; it is a card of the scene catalogue with no
// extra wiring, and it never guesses when the host did not report its packages.

func loadCVEBaseline(t *testing.T) Pack {
	t.Helper()
	chdirTemp(t)
	p, err := LoadPack("cve-baseline")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func cveFinding(t *testing.T, p Pack, snapshot string) Finding {
	t.Helper()
	findings := RunPack(p, facts.Parse(snapshot, time.Now()))
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want one", findings)
	}
	return findings[0]
}

func TestCVEBaselinePackMetadata(t *testing.T) {
	p := loadCVEBaseline(t)
	if p.ID != "cve-baseline" || p.Title == "" || p.Description == "" {
		t.Fatalf("pack = %+v", p)
	}
	if p.Category != CategoryVuln {
		t.Fatalf("category = %q, want %q", p.Category, CategoryVuln)
	}
	if len(p.Checks) != 1 || p.Checks[0].ID != "cve.open-vulnerabilities" {
		t.Fatalf("checks = %+v", p.Checks)
	}
	c := p.Checks[0]
	if c.Title == "" || c.Severity == "" || c.Control == "" || c.Path != "cve.vulnerable.count" || c.Op != "eq" {
		t.Fatalf("check = %+v", c)
	}
	// No new DSL: the pack is a plain leaf check on a derived facts array.
	if c.Value != float64(0) && c.Value != 0 {
		t.Fatalf("check value = %v, want 0", c.Value)
	}

	// It reaches the catalogue on its own: listed among the packs and as an
	// entry with the 漏洞 category.
	if !strings.Contains(strings.Join(ListPacks(), ","), "cve-baseline") {
		t.Fatalf("cve-baseline is not among the packs: %v", ListPacks())
	}
	found := false
	for _, e := range ListEntries() {
		if e.Kind == KindPack && e.ID == "cve-baseline" {
			found = true
			if e.Category != CategoryVuln || !IsBuiltin(e) || e.Items != 1 {
				t.Fatalf("entry = %+v", e)
			}
		}
	}
	if !found {
		t.Fatalf("cve-baseline is not in ListEntries: %v", ListEntries())
	}
}

func TestCVEBaselinePackPassFailSkip(t *testing.T) {
	p := loadCVEBaseline(t)

	// PASS: every installed package is at or above the fixed version the
	// built-in list names.
	pass := `## hufu-facts:installed
openssh-server 9.8p1
openssl 3.0.8
sudo 1.9.5p2
## hufu-facts:end
`
	f := cveFinding(t, p, pass)
	if f.Result != Pass || !strings.Contains(f.Evidence, "cve.vulnerable.count = 0") {
		t.Fatalf("clean host = %s (%s), want PASS with count 0", f.Result, f.Evidence)
	}

	// FAIL: an OpenSSH older than 9.8p1, 9.6p1 and 9.3p2 hits three entries.
	fail := `## hufu-facts:installed
openssh-server 9.3p1
nginx 1.24.0
## hufu-facts:end
`
	f = cveFinding(t, p, fail)
	if f.Result != Fail || !strings.Contains(f.Evidence, "cve.vulnerable.count = 3") {
		t.Fatalf("old openssh = %s (%s), want FAIL with count 3", f.Result, f.Evidence)
	}

	// SKIP: the snapshot has no installed block (a host whose package manager
	// did not answer, or a cached snapshot from before schema 4). No verdict.
	skip := `## hufu-facts:os
id=rocky
## hufu-facts:end
`
	f = cveFinding(t, p, skip)
	if f.Result != Skip || !strings.Contains(f.Evidence, "is not present in the snapshot") {
		t.Fatalf("no installed block = %s (%s), want SKIP", f.Result, f.Evidence)
	}

	// SKIP: the block answered but is empty (no dpkg-query, no rpm).
	f = cveFinding(t, p, "## hufu-facts:installed\n## hufu-facts:end\n")
	if f.Result != Skip {
		t.Fatalf("empty installed block = %s (%s), want SKIP", f.Result, f.Evidence)
	}

	// SKIP: the only listed package is installed at a version that cannot be
	// ordered (a dpkg epoch). It is neither a hit nor a clean bill of health.
	epoch := `## hufu-facts:installed
openssh-server 1:9.3p1-1ubuntu1
## hufu-facts:end
`
	f = cveFinding(t, p, epoch)
	if f.Result != Skip {
		t.Fatalf("epoch version = %s (%s), want SKIP", f.Result, f.Evidence)
	}

	// FAIL: a definite hit on one package is reported even when another listed
	// package could not be compared.
	mixed := `## hufu-facts:installed
openssh-server 1:9.3p1-1ubuntu1
sudo 1.9.5p1
## hufu-facts:end
`
	f = cveFinding(t, p, mixed)
	if f.Result != Fail || !strings.Contains(f.Evidence, "cve.vulnerable.count = 1") {
		t.Fatalf("mixed snapshot = %s (%s), want FAIL with count 1", f.Result, f.Evidence)
	}

	// SKIP: none of the packages the list names is installed, so the list says
	// nothing about this host.
	uncovered := `## hufu-facts:installed
nginx 1.24.0
## hufu-facts:end
`
	f = cveFinding(t, p, uncovered)
	if f.Result != Skip {
		t.Fatalf("uncovered host = %s (%s), want SKIP", f.Result, f.Evidence)
	}
}

// A snapshot cached before schema 4 has neither the installed list nor the cve
// block: facts.Load does not compare schema_version, so the pack itself must
// keep the check SKIP instead of reporting the host as clean.
func TestCVEBaselinePackSkipsOldSchemaSnapshot(t *testing.T) {
	p := loadCVEBaseline(t)
	old := `{
  "schema_version": 3,
  "collected_at": "2026-01-02T03:04:05Z",
  "packages": [{"name": "openssh-server", "version": "1:9.6p1-3ubuntu13.5"}]
}`
	path := filepath.Join(t.TempDir(), "old.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := facts.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f := RunPack(p, snap)
	if len(f) != 1 || f[0].Result != Skip {
		t.Fatalf("findings = %+v, want one SKIP on a schema-3 snapshot", f)
	}
}
