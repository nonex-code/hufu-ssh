package config

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

func TestBuiltinPoliciesCatalogue(t *testing.T) {
	all := BuiltinPolicies()
	if len(all) == 0 {
		t.Fatal("built-in policy catalogue is empty")
	}
	seen := map[string]bool{}
	groups := map[string]bool{}
	defaults := 0
	for _, bp := range all {
		if bp.ID == "" || bp.Group == "" || bp.Title == "" {
			t.Errorf("incomplete built-in policy: %+v", bp)
		}
		if seen[bp.ID] {
			t.Errorf("duplicate built-in policy id %q", bp.ID)
		}
		seen[bp.ID] = true
		groups[bp.Group] = true
		if bp.Mode != PolicyModeBlock && bp.Mode != PolicyModeReview {
			t.Errorf("%s: unknown mode %q", bp.ID, bp.Mode)
		}
		if len(bp.Rules) == 0 {
			t.Errorf("%s: no rules", bp.ID)
		}
		for i, r := range bp.Rules {
			if r.Cmd == "" && r.Arg == "" && r.Path == "" {
				t.Errorf("%s: rule %d is empty and would match every command", bp.ID, i)
			}
		}
		if bp.Default {
			defaults++
			if bp.Mode != PolicyModeBlock {
				t.Errorf("%s: default policies must be block, got %s", bp.ID, bp.Mode)
			}
		}
		byID, ok := BuiltinPolicyByID(bp.ID)
		if !ok || byID.Title != bp.Title || byID.Mode != bp.Mode || len(byID.Rules) != len(bp.Rules) {
			t.Errorf("BuiltinPolicyByID(%q) = %+v, %v; want %+v", bp.ID, byID, ok, bp)
		}
	}
	if defaults == 0 {
		t.Error("no built-in policy is on by default")
	}
	for _, g := range []string{"删除破坏", "磁盘与文件系统", "关机重启", "权限与所有权", "远程访问自锁", "容器与数据库"} {
		if !groups[g] {
			t.Errorf("group %q is missing from the catalogue", g)
		}
	}
	if _, ok := BuiltinPolicyByID("no-such-policy"); ok {
		t.Error("unknown id resolved")
	}

	// The returned catalogue must be a copy: mutating it must not change the
	// package's data.
	all[0].Rules[0].Cmd = "mutated"
	if again, _ := BuiltinPolicyByID(all[0].ID); again.Rules[0].Cmd == "mutated" {
		t.Error("BuiltinPolicies shared its rules slice with the package state")
	}
}

func TestBuiltinPolicyChecklist(t *testing.T) {
	want := map[string]struct {
		mode string
		def  bool
	}{
		"rm-rf-root":      {PolicyModeBlock, true},
		"mkfs":            {PolicyModeBlock, true},
		"dd-write-device": {PolicyModeBlock, true},
		"wipefs":          {PolicyModeBlock, true},
		"power-control":   {PolicyModeReview, false},
		"firewall-flush":  {PolicyModeReview, false},
		"sshd-stop":       {PolicyModeReview, false},
		"docker-prune":    {PolicyModeReview, false},
		"kubectl-delete":  {PolicyModeReview, false},
		"sql-drop-table":  {PolicyModeReview, false},
		"chmod-777":       {PolicyModeReview, false},
	}
	for id, w := range want {
		bp, ok := BuiltinPolicyByID(id)
		if !ok {
			t.Errorf("built-in policy %q missing", id)
			continue
		}
		if bp.Mode != w.mode || bp.Default != w.def {
			t.Errorf("%s: mode/default = %s/%v, want %s/%v", id, bp.Mode, bp.Default, w.mode, w.def)
		}
		if bp.Title == "" {
			t.Errorf("%s: empty title", id)
		}
	}
}

func TestPolicyEnabledValidation(t *testing.T) {
	if _, err := Parse([]byte(`{"defaults":{"policy":{"enabled":["no-such-policy"]}}}`), ""); err == nil {
		t.Error("unknown enabled id must be rejected")
	}
	if _, err := Parse([]byte(`{"defaults":{"policy":{"enabled":[""]}}}`), ""); err == nil {
		t.Error("empty enabled id must be rejected")
	}
	if _, err := Parse([]byte(`{"defaults":{"policy":{"enabled":["mkfs","firewall-flush"]}}}`), ""); err != nil {
		t.Fatalf("known ids rejected: %v", err)
	}
}

func TestPolicyEnabledJSONRoundTrip(t *testing.T) {
	enabledField := func(t *testing.T, data []byte) json.RawMessage {
		t.Helper()
		var raw struct {
			Defaults struct {
				Policy map[string]json.RawMessage `json:"policy"`
			} `json:"defaults"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		return raw.Defaults.Policy["enabled"]
	}

	// nil (absent) stays null, and null keeps meaning "use the default set".
	c, err := Parse([]byte(`{"defaults":{"policy":{"block":[{"cmd":"reboot"}]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Defaults.Policy.Enabled != nil {
		t.Fatalf("absent enabled = %#v, want nil", c.Defaults.Policy.Enabled)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(enabledField(t, data)); got != "null" {
		t.Fatalf("marshalled enabled = %s, want null", got)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Defaults.Policy == nil || again.Defaults.Policy.Enabled != nil {
		t.Fatalf("nil did not round-trip: %#v", again.Defaults.Policy)
	}

	// An explicit empty list stays [], and [] means every built-in is off.
	c, err = Parse([]byte(`{"defaults":{"policy":{"enabled":[]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Defaults.Policy.Enabled == nil || len(c.Defaults.Policy.Enabled) != 0 {
		t.Fatalf("explicit [] = %#v, want empty non-nil", c.Defaults.Policy.Enabled)
	}
	data, err = c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(enabledField(t, data)); got != "[]" {
		t.Fatalf("marshalled enabled = %s, want []", got)
	}
	again, err = Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Defaults.Policy.Enabled == nil || len(again.Defaults.Policy.Enabled) != 0 {
		t.Fatalf("[] did not round-trip: %#v", again.Defaults.Policy.Enabled)
	}
	if got := again.EffectiveShellPolicy(); got != nil {
		t.Fatalf("enabled [] with no user rules should leave no policy, got %+v", got)
	}

	// A concrete selection keeps its order.
	c, err = Parse([]byte(`{"defaults":{"policy":{"enabled":["firewall-flush","mkfs"]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	data, err = c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err = Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"firewall-flush", "mkfs"}; !slices.Equal(again.Defaults.Policy.Enabled, want) {
		t.Fatalf("enabled round-trip = %v, want %v", again.Defaults.Policy.Enabled, want)
	}
}

func TestEffectiveShellPolicyDefaultsAndMerge(t *testing.T) {
	// No policy object at all: the default set is active (block only).
	c, err := Parse([]byte(`{}`), "")
	if err != nil {
		t.Fatal(err)
	}
	sp := c.EffectiveShellPolicy()
	if sp == nil {
		t.Fatal("default effective policy is nil")
	}
	if len(sp.Review) != 0 {
		t.Fatalf("defaults must not enable review policies: %+v", sp.Review)
	}
	for _, cmd := range []string{"mkfs.ext4 /dev/sda1", "dd if=/dev/zero of=/dev/sda", "wipefs -a /dev/sda", "rm -rf /"} {
		if v, _, _ := shellast.Decide(cmd, sp); v != shellast.VerdictBlock {
			t.Errorf("%q: default verdict = %s, want block", cmd, v)
		}
	}
	if v, _, _ := shellast.Decide("rm -rf /tmp/scratch", sp); v != shellast.VerdictAllow {
		t.Errorf("rm -rf /tmp/scratch: default verdict = %s, want allow (only the root is blocked)", v)
	}
	if v, _, _ := shellast.Decide("reboot", sp); v != shellast.VerdictAllow {
		t.Errorf("reboot: default verdict = %s, want allow (review policies are opt-in)", v)
	}

	// nil Enabled with user rules: defaults plus the user rule.
	c, err = Parse([]byte(`{"defaults":{"policy":{"block":[{"cmd":"reboot"}]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if sp = c.EffectiveShellPolicy(); len(sp.Block) != 5 {
		t.Fatalf("nil enabled block rules = %d, want 4 built-ins + 1 user: %+v", len(sp.Block), sp.Block)
	}

	// Explicit [] turns every built-in off, leaving only the user rules.
	c, err = Parse([]byte(`{"defaults":{"policy":{"enabled":[],"block":[{"cmd":"rm"}],"review":[{"cmd":"kill"}]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	sp = c.EffectiveShellPolicy()
	if len(sp.Block) != 1 || sp.Block[0].Cmd != "rm" {
		t.Fatalf("enabled [] block = %+v, want only the user rule", sp.Block)
	}
	if len(sp.Review) != 1 || sp.Review[0].Cmd != "kill" {
		t.Fatalf("enabled [] review = %+v, want only the user rule", sp.Review)
	}
	if v, _, _ := shellast.Decide("mkfs.ext4 /dev/sda1", sp); v != shellast.VerdictAllow {
		t.Errorf("mkfs with enabled []: verdict = %s, want allow", v)
	}

	// Named selection: built-ins enter by mode, user rules follow, duplicates
	// are dropped (both a duplicated id and a user rule equal to a built-in).
	c, err = Parse([]byte(`{"defaults":{"policy":{"enabled":["rm-rf-root","firewall-flush","firewall-flush"],"block":[{"cmd":"rm","arg":"-rf","path":"=/"},{"cmd":"reboot"}],"review":[{"cmd":"iptables","arg":"-F"}]}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	sp = c.EffectiveShellPolicy()
	if len(sp.Block) != 2 {
		t.Fatalf("block rules = %d, want 2 (rm-rf-root + reboot): %+v", len(sp.Block), sp.Block)
	}
	if len(sp.Review) != 2 {
		t.Fatalf("review rules = %d, want 2 (iptables -F, ufw disable): %+v", len(sp.Review), sp.Review)
	}
	for cmd, want := range map[string]shellast.Verdict{
		"rm -rf /":            shellast.VerdictBlock,
		"reboot":              shellast.VerdictBlock,
		"iptables -F":         shellast.VerdictReview,
		"ufw disable":         shellast.VerdictReview,
		"mkfs.ext4 /dev/sda1": shellast.VerdictAllow,
		"echo hello":          shellast.VerdictAllow,
	} {
		if v, _, _ := shellast.Decide(cmd, sp); v != want {
			t.Errorf("%q: verdict = %s, want %s", cmd, v, want)
		}
	}
}

func TestEnabledPolicyIDs(t *testing.T) {
	var nilPolicy *Policy
	if got := nilPolicy.EnabledPolicyIDs(); !slices.Equal(got, defaultPolicyIDs()) {
		t.Fatalf("nil policy enabled ids = %v, want defaults %v", got, defaultPolicyIDs())
	}
	if got := (&Policy{}).EnabledPolicyIDs(); !slices.Equal(got, defaultPolicyIDs()) {
		t.Fatalf("unset enabled ids = %v, want defaults %v", got, defaultPolicyIDs())
	}
	if got := (&Policy{Enabled: []string{}}).EnabledPolicyIDs(); len(got) != 0 {
		t.Fatalf("explicit [] enabled ids = %v, want empty", got)
	}
	p := &Policy{Enabled: []string{"mkfs", "firewall-flush"}}
	got := p.EnabledPolicyIDs()
	got[0] = "mutated"
	if p.Enabled[0] != "mkfs" {
		t.Fatal("EnabledPolicyIDs returned the underlying slice")
	}
}

// Every review built-in must be opt-in (Default false) and every default one
// must survive as a block rule in the effective policy.
func TestDefaultSetMatchesDefaultFlag(t *testing.T) {
	sp := (&Config{}).EffectiveShellPolicy()
	var wantBlocks int
	for _, bp := range BuiltinPolicies() {
		if bp.Default {
			wantBlocks += len(bp.Rules)
		}
	}
	if sp == nil || len(sp.Block) != wantBlocks || len(sp.Review) != 0 {
		t.Fatalf("default effective policy = %+v, want %d block rules and no review rules", sp, wantBlocks)
	}
}
