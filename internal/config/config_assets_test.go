package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestLegacyVaultWithoutAssetsLoads is the "no manual migration" promise: a
// vault written before tags and notes existed must parse, and saving it back
// must not invent empty keys.
func TestLegacyVaultWithoutAssetsLoads(t *testing.T) {
	src := `{
  "hosts": {
    "prod": {
      "addr": "10.0.0.5:22",
      "user": "deploy",
      "auth": {"type": "key", "key": "/home/u/.ssh/id_ed25519"}
    }
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatalf("legacy vault: %v", err)
	}
	h := cfg.Hosts["prod"]
	if len(h.Tags) != 0 || h.Notes != "" {
		t.Fatalf("assets = %+v", h)
	}
	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"tags"`) || strings.Contains(string(data), `"notes"`) {
		t.Fatalf("empty assets should stay omitted:\n%s", data)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if again.Hosts["prod"].Alias != "prod" {
		t.Fatalf("round trip lost the host: %+v", again.Hosts)
	}
}

func TestTagsAndNotesRoundTrip(t *testing.T) {
	src := `{
  "hosts": {
    "prod": {
      "addr": "10.0.0.5:22",
      "user": "deploy",
      "auth": {"type": "key", "key": "/k"},
      "tags": ["env=prod", " ", "role=web", "env=prod", " Prod "],
      "notes": "  public gateway  "
    }
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.Hosts["prod"]
	want := []string{"env=prod", "role=web", "Prod"}
	if strings.Join(h.Tags, ",") != strings.Join(want, ",") {
		t.Fatalf("tags = %v, want %v", h.Tags, want)
	}
	if h.Notes != "public gateway" {
		t.Fatalf("notes = %q", h.Notes)
	}

	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if got := again.Hosts["prod"]; got.Notes != "public gateway" || len(got.Tags) != 3 {
		t.Fatalf("round trip assets = %+v", got)
	}
}

func TestParseTags(t *testing.T) {
	got := ParseTags(" env=prod, role=web ; Prod  env=prod ")
	want := []string{"env=prod", "role=web", "Prod"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ParseTags = %v, want %v", got, want)
	}
	if len(ParseTags(" , ; ")) != 0 {
		t.Fatalf("empty input = %v", ParseTags(" , ; "))
	}
}

func TestTagMatches(t *testing.T) {
	cases := []struct {
		host, want string
		match      bool
	}{
		{"env=prod", "env=prod", true},
		{"env=prod", "PROD", true},
		{"env=prod", "env", false},
		{"prod", "prod", true},
		{"prod", "env=prod", false},
		{"role=web", "role=db", false},
		{"", "prod", false},
	}
	for _, c := range cases {
		if got := TagMatches(c.host, c.want); got != c.match {
			t.Errorf("TagMatches(%q, %q) = %v, want %v", c.host, c.want, got, c.match)
		}
	}
}

func TestHostFilterByTagGroupAndKeyword(t *testing.T) {
	src := `{
  "hosts": {
    "web1": {"addr":"10.0.0.1:22","user":"u","group":"prod","auth":{"type":"key","key":"/k"},"tags":["env=prod","role=web"]},
    "web2": {"addr":"10.0.0.2:22","user":"u","group":"prod","auth":{"type":"key","key":"/k"},"tags":["env=prod","role=web"]},
    "db1":  {"addr":"10.0.0.3:22","user":"u","group":"test","auth":{"type":"key","key":"/k"},"tags":["env=test","role=db"],"notes":"primary database"},
    "box":  {"addr":"10.0.0.4:22","user":"u","auth":{"type":"key","key":"/k"}}
  }
}`
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	aliases := func(list []*Host) string {
		out := make([]string, len(list))
		for i, h := range list {
			out[i] = h.Alias
		}
		return strings.Join(out, ",")
	}
	cases := []struct {
		name string
		f    HostFilter
		want string
	}{
		{"tag", HostFilter{Tags: []string{"env=prod"}}, "web1,web2"},
		{"bare tag value", HostFilter{Tags: []string{"web"}}, "web1,web2"},
		{"tag and group", HostFilter{Tags: []string{"env=prod"}, Group: "test"}, ""},
		{"group", HostFilter{Group: "test"}, "db1"},
		{"keyword on notes", HostFilter{Keyword: "primary"}, "db1"},
		{"keyword on alias", HostFilter{Keyword: "BOX"}, "box"},
		{"keyword on tag", HostFilter{Keyword: "role=db"}, "db1"},
		{"no filter", HostFilter{}, "box,db1,web1,web2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := aliases(FilterHosts(cfg.Hosts, c.f)); got != c.want {
				t.Fatalf("filtered = %q, want %q", got, c.want)
			}
		})
	}
}

func TestHostMetadataSerialisesWithTags(t *testing.T) {
	h := &Host{Alias: "prod", Addr: "10.0.0.5:22", User: "deploy", Tags: []string{"env=prod"}, Notes: "gw"}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"tags":["env=prod"]`) || !strings.Contains(string(b), `"notes":"gw"`) {
		t.Fatalf("host JSON = %s", b)
	}
}
