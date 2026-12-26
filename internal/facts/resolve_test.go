package facts

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResolve(t *testing.T) {
	f := Parse(golden, time.Now())
	cases := []struct {
		path string
		want string
	}{
		{"os.id", "ubuntu"},
		{"sshd.effective.PermitRootLogin", "yes"},
		{"sshd.effective.permitrootlogin", "yes"},
		{"sshd.config_test_rc", "0"},
		{"sshd.files[0].mode", "644"},
		{"keys[0].type", "ssh-ed25519"},
		{"keys[?type=='ssh-rsa'].count", "1"},
		{"keys.count", "2"},
		{"users.empty_password.count", "1"},
		{"reboot.required", "true"},
		{"audit.ntp_synchronized", "true"},
		{"audit.services.auditd", "active"},
		{"net.listening[0]", "tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*"},
		{"packages[?name=='openssh-server'].count", "1"},
	}
	for _, c := range cases {
		got, ok := Resolve(f, c.path)
		if !ok {
			t.Fatalf("%s: not found", c.path)
		}
		if stringify(got) != c.want {
			t.Fatalf("%s = %v, want %s", c.path, got, c.want)
		}
	}
	for _, missing := range []string{"sshd.effective.Bogus", "os.nope", "keys[9].type", "nope.count", ""} {
		if _, ok := Resolve(f, missing); ok && missing != "" {
			t.Fatalf("%q should not resolve", missing)
		}
	}
}

func TestResolveMissingSectionReportsFalse(t *testing.T) {
	f := Facts{SchemaVersion: SchemaVersion}
	if _, ok := Resolve(f, "sshd.version"); ok {
		t.Fatal("empty snapshot must not resolve sshd.version")
	}
	if _, ok := Resolve(f, "users.empty_password.count"); ok {
		t.Fatal("nil array has no count")
	}
}

func TestResolveFilterNotEqual(t *testing.T) {
	f := Parse(golden, time.Now())
	got, ok := Resolve(f, "keys[?type!='ssh-rsa'].count")
	if !ok || stringify(got) != "1" {
		t.Fatalf("filter != = %v ok=%v", got, ok)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	f := Parse(golden, time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	p, err := Save("prod-1", f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, filepath.Join("facts", "prod-1.json")) {
		t.Fatalf("path = %s", p)
	}
	got, err := Load("prod-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "prod-1" || got.OS.ID != "ubuntu" || got.SSHd.Effective["permitrootlogin"] != "yes" {
		t.Fatalf("loaded = %+v", got)
	}
	// The cache file is plain JSON so a pack author can inspect it by hand.
	b, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(b), `"schema_version":`+strconv.Itoa(SchemaVersion)) {
		t.Fatalf("json = %s err=%v", b, err)
	}
	byFile, err := LoadFile(p)
	if err != nil || byFile.OS.ID != "ubuntu" {
		t.Fatalf("LoadFile = %+v err=%v", byFile, err)
	}
}

func TestStoreRejectsPathLikeHosts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for _, host := range []string{"", "..", "../x", "a/b", `a\b`, "c:x"} {
		if _, err := Path(host); err == nil {
			t.Fatalf("host %q was accepted as a file name", host)
		}
	}
}
