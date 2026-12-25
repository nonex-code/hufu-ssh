package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

func TestDurationJSONForms(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{`"90s"`, 90 * time.Second},
		{`"1m30s"`, 90 * time.Second},
		{`90`, 90 * time.Second},
		{`null`, 0},
	}
	for _, c := range cases {
		var d Duration
		if err := json.Unmarshal([]byte(c.in), &d); err != nil {
			t.Fatalf("unmarshal %s: %v", c.in, err)
		}
		if time.Duration(d) != c.want {
			t.Errorf("%s = %v, want %v", c.in, time.Duration(d), c.want)
		}
	}

	out, err := json.Marshal(Duration(90 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `"1m30s"` {
		t.Fatalf("marshal = %s", out)
	}

	var bad Duration
	if err := json.Unmarshal([]byte(`"ninety"`), &bad); err == nil {
		t.Fatal("expected an error for an unparsable duration")
	}
}

func TestMarshalKeepsReferencesAndDurations(t *testing.T) {
	t.Setenv("CFG_PASS", "resolved-secret")
	src := `{
  "defaults": {"timeout": "45s"},
  "hosts": {
    "a": {
      "addr": "10.0.0.5:22",
      "user": "deploy",
      "auth": {"type": "key", "key": "/k", "passphrase": "env:CFG_PASS"},
      "elevate": {"mode": "sudo", "password": "literal-sudo"}
    }
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Timeout(cfg.Hosts["a"]); got != 45*time.Second {
		t.Fatalf("timeout = %v", got)
	}
	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "resolved-secret") {
		t.Fatalf("the resolved secret was written into the payload:\n%s", data)
	}
	if !strings.Contains(string(data), `"env:CFG_PASS"`) {
		t.Fatalf("the reference was lost:\n%s", data)
	}
	if !strings.Contains(string(data), `"45s"`) {
		t.Fatalf("durations should stay human readable:\n%s", data)
	}

	// What is stored must be exactly what a restart would load.
	again, err := Parse(data, "")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if got := again.Hosts["a"].Auth.Passphrase; got != "resolved-secret" {
		t.Fatalf("passphrase after reload = %q", got)
	}
}

func TestRedactedMasksLiteralSecrets(t *testing.T) {
	t.Setenv("CFG_SUDO", "sudo-secret")
	src := `{
  "hosts": {
    "a": {
      "addr": "10.0.0.5:22",
      "user": "deploy",
      "auth": {"type": "password", "password": "hunter2"},
      "elevate": {"mode": "sudo", "password": "env:CFG_SUDO"}
    }
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := cfg.Redacted().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Contains(text, "hunter2") {
		t.Fatalf("a literal secret leaked:\n%s", text)
	}
	if !strings.Contains(text, `"***"`) {
		t.Fatalf("the literal secret was not masked:\n%s", text)
	}
	if !strings.Contains(text, "env:CFG_SUDO") {
		t.Fatalf("a reference should stay visible:\n%s", text)
	}
}

func TestEmptyPayloadIsValidAndEmpty(t *testing.T) {
	plain, err := EmptyPayload()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(plain, "")
	if err != nil {
		t.Fatalf("the built-in empty payload must parse: %v", err)
	}
	if len(cfg.Hosts) != 0 {
		t.Fatalf("a new vault must start without hosts: %v", cfg.Hosts)
	}
	if cfg.Defaults.Approval != ApprovalAuto {
		t.Fatalf("approval default = %q", cfg.Defaults.Approval)
	}
	if got := cfg.Defaults.Timeout.Or(DefaultTimeout); got != DefaultTimeout {
		t.Fatalf("timeout default = %v", got)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	wantMemory := filepath.Join(home, appdir.Name, "ai-memory.md")
	if cfg.AI == nil || cfg.AI.Memory.Path != wantMemory {
		t.Fatalf("memory path = %v, want %s", cfg.AI, wantMemory)
	}
	if strings.Contains(string(plain), "__HUFU_MEMORY_PATH__") {
		t.Fatalf("memory placeholder left in the empty payload: %s", plain)
	}
}

func TestEmptyMemoryPathUsesAppDir(t *testing.T) {
	cfg, err := Parse([]byte(`{"ai": {"memory": {"enabled": true}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, appdir.Name, "ai-memory.md")
	if cfg.AI == nil || cfg.AI.Memory.Path != want {
		t.Fatalf("memory path = %v, want %s", cfg.AI, want)
	}
}

func TestLegacyMemoryPathIsReset(t *testing.T) {
	cfg, err := Parse([]byte(`{"ai": {"memory": {"path": "~/.ai-ssh/ai-memory.md"}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, appdir.Name, "ai-memory.md")
	if cfg.AI == nil || cfg.AI.Memory.Path != want {
		t.Fatalf("memory path = %v, want %s", cfg.AI, want)
	}
}

func TestGroupsFollowTheCatalogue(t *testing.T) {
	cfg, err := Parse([]byte(`{
  "defaults": {"groups": ["生产", "空分组"]},
  "hosts": {
    "a": {"addr": "a:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "测试"},
    "b": {"addr": "b:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "生产"}
  }
}`), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"生产", "空分组", "测试"}
	if !slices.Equal(cfg.Defaults.Groups, want) {
		t.Fatalf("groups = %v, want %v", cfg.Defaults.Groups, want)
	}
	if cfg.Hosts["a"].Group != "测试" || cfg.Hosts["b"].Group != "生产" {
		t.Fatalf("host groups = %q %q", cfg.Hosts["a"].Group, cfg.Hosts["b"].Group)
	}

	if !cfg.AddGroup("客户") || cfg.AddGroup("客户") {
		t.Fatal("AddGroup must report only a new group")
	}
	if cfg.GroupExists("生产") != true || cfg.GroupExists("不存在") != false {
		t.Fatal("GroupExists is wrong")
	}

	if err := cfg.RenameGroup("测试", "QA"); err != nil {
		t.Fatal(err)
	}
	if cfg.Hosts["a"].Group != "QA" {
		t.Fatalf("rename did not move the host: %q", cfg.Hosts["a"].Group)
	}
	found := false
	for _, g := range cfg.Defaults.Groups {
		if g == "QA" {
			found = true
		}
	}
	if !found {
		t.Fatalf("rename did not update the order: %v", cfg.Defaults.Groups)
	}
	if err := cfg.RenameGroup("QA", "生产"); err == nil {
		t.Fatal("renaming onto an existing group must be refused")
	}
	// Changing only the case of one group's own name is allowed; joining a
	// different group that folds to the same name is not.
	if err := cfg.RenameGroup("QA", "qa"); err != nil {
		t.Fatal(err)
	}
	if cfg.Hosts["a"].Group != "qa" {
		t.Fatalf("case rename did not move the host: %q", cfg.Hosts["a"].Group)
	}

	cfg.DeleteGroup("生产")
	if cfg.Hosts["b"].Group != "" {
		t.Fatalf("DeleteGroup must ungroup its hosts: %q", cfg.Hosts["b"].Group)
	}
	for _, g := range cfg.Defaults.Groups {
		if g == "生产" {
			t.Fatalf("group still listed: %v", cfg.Defaults.Groups)
		}
	}
	if _, ok := cfg.Hosts["b"]; !ok {
		t.Fatal("DeleteGroup must not delete servers")
	}
}

func TestHostKeyModesAndPins(t *testing.T) {
	const pin = "SHA256:Ux8n0n3Vq2kS9m1xYj5oZpQ0l5c4s1Ff2g7h8j9k0lm"
	parse := func(hostKey string) (*Config, error) {
		fields := `"addr": "a:22", "user": "u", "auth": {"type": "key", "key": "/k"}`
		if hostKey != "" {
			fields += `, "host_key": "` + hostKey + `"`
		}
		return Parse([]byte(`{"hosts": {"a": {`+fields+`}}}`), "")
	}

	// TOFU is the default: no file, no pin, nothing to look up.
	cfg, err := parse("")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Hosts["a"].HostKey; got != HostKeyTOFU {
		t.Fatalf("default host_key = %q, want %q", got, HostKeyTOFU)
	}

	for _, ok := range []string{HostKeyTOFU, HostKeyKnownHosts, HostKeyInsecure, pin, pin + ", " + pin, "~/.ssh/known_hosts", "/etc/ssh/known_hosts"} {
		if _, err := parse(ok); err != nil {
			t.Fatalf("host_key %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"SHA256:abc", "SHA256:", pin + ",nope"} {
		if _, err := parse(bad); err == nil {
			t.Fatalf("host_key %q accepted", bad)
		}
	}

	// A path is expanded like every other path, so "~/..." cannot silently
	// become a file that never exists and never matches.
	cfg, err = parse("~/kh")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Hosts["a"].HostKey; strings.HasPrefix(got, "~") {
		t.Fatalf("host_key path was not expanded: %q", got)
	}
}

func TestUnknownHostKeyIsAHostKeyError(t *testing.T) {
	// The default catalogue must never need ~/.ssh: a machine without it is a
	// first meeting, not a configuration error.
	cfg, err := Parse([]byte(`{"hosts": {"a": {"addr": "a:22", "user": "u",
      "auth": {"type": "key", "key": "/k"}, "host_key": "known_hosts"}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.KnownHosts == "" {
		t.Fatal("defaults.known_hosts must keep a default for known_hosts mode")
	}
}

func TestPolicyRuleValidation(t *testing.T) {
	// An all-empty rule would match every command: reject it.
	_, err := Parse([]byte(`{
		"defaults": {"policy": {"block": [{}]}}
	}`), "")
	if err == nil {
		t.Error("empty block rule should be rejected")
	}

	_, err = Parse([]byte(`{
		"defaults": {"policy": {"review": [{}]}}
	}`), "")
	if err == nil {
		t.Error("empty review rule should be rejected")
	}

	// A rule with only cmd is fine.
	c, err := Parse([]byte(`{
		"defaults": {"policy": {"block": [{"cmd": "reboot"}]}}
	}`), "")
	if err != nil {
		t.Fatalf("cmd-only rule should pass: %v", err)
	}
	if c.Defaults.Policy == nil || len(c.Defaults.Policy.Block) != 1 {
		t.Fatal("policy not preserved")
	}
}

func TestAddrWithoutPortDefaultsTo22(t *testing.T) {
	// A host on the default sshd port needs no typed port: "10.0.0.5" is
	// 10.0.0.5:22, and an explicit port is left as written.
	cases := []struct {
		addr string
		port int
		want string
	}{
		{"10.0.0.5", 0, "10.0.0.5:22"},
		{"10.0.0.5:2222", 0, "10.0.0.5:2222"},
		{"10.0.0.5:", 0, "10.0.0.5:22"},
		{" 10.0.0.5 ", 0, "10.0.0.5:22"},
		{"::1", 0, "[::1]:22"},
		{"[::1]", 0, "[::1]:22"},
		{"[::1]:2200", 0, "[::1]:2200"},
		{"10.0.0.5", 2200, "10.0.0.5:2200"},
	}
	for _, c := range cases {
		src := fmt.Sprintf(`{"hosts": {"a": {"addr": %q, "port": %d, "user": "u", "auth": {"type": "key", "key": "/k"}}}}`, c.addr, c.port)
		cfg, err := Parse([]byte(src), "")
		if err != nil {
			t.Fatalf("addr %q: %v", c.addr, err)
		}
		if got := cfg.Hosts["a"].Addr; got != c.want {
			t.Errorf("addr %q (port %d) = %q, want %q", c.addr, c.port, got, c.want)
		}
	}

	// A colon that is neither a port nor an IPv6 literal stays an error
	// instead of being guessed into an address.
	_, err := Parse([]byte(`{"hosts": {"a": {"addr": "10.0.0.5:22:22", "user": "u",
		"auth": {"type": "key", "key": "/k"}}}}`), "")
	if err == nil {
		t.Error("an address with two colons and no IPv6 form should still be rejected")
	}
}

func TestPrepareHostLeavesTheCatalogueAlone(t *testing.T) {
	// A temporary connection is prepared by the same rules as a saved host, but
	// nothing about it may leak into the catalogue the daemon is serving.
	cfg, err := Parse([]byte(`{"defaults": {"timeout": "30s"}, "hosts": {}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PREP_PW", "s3cret")
	h := &Host{User: "deploy", Addr: "10.0.0.5", Auth: Auth{Type: "password", Password: "env:PREP_PW"}}

	out, err := cfg.PrepareHost(h)
	if err != nil {
		t.Fatal(err)
	}
	if out.Addr != "10.0.0.5:22" || out.HostKey != HostKeyTOFU {
		t.Errorf("prepared host = %+v, want port 22 and TOFU", out)
	}
	if out.Auth.Password != "s3cret" || out.Auth.PasswordRef() != "env:PREP_PW" {
		t.Errorf("secret not resolved the way a saved host's is: %+v", out.Auth)
	}
	if len(cfg.Hosts) != 0 {
		t.Errorf("the catalogue gained a host: %v", cfg.Aliases())
	}
	if len(cfg.Secrets()) != 0 {
		t.Errorf("the prepared secret was recorded on the live catalogue: %v", cfg.Secrets())
	}
	if _, err := cfg.PrepareHost(nil); err == nil {
		t.Error("a nil host must be rejected")
	}
}
