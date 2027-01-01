package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// clusterHosts is the catalogue the resolution cases run against, in the
// order HostMetas reports it (alias order: stage1 before web1).
func clusterHosts() []HostMeta {
	return []HostMeta{
		{Alias: "api1", Group: "prod", Tags: []string{"env=prod", "role=api"}},
		{Alias: "api2", Group: "prod", Tags: []string{"env=prod", "role=api"}},
		{Alias: "db1", Group: "prod", Tags: []string{"env=prod", "role=db"}},
		{Alias: "stage1", Group: "stage", Tags: []string{"env=stage", "role=web"}},
		{Alias: "web1", Group: "prod", Tags: []string{"env=prod", "role=web"}},
	}
}

// Explicit members come first, in the order they were declared, even when the
// catalogue would sort them differently; the selector only adds what is not
// already there.
func TestResolveClusterMembersExplicitOrderFirst(t *testing.T) {
	c := Cluster{
		Members: []string{"web1", "db1"},
		Group:   "prod",
	}
	got := ResolveClusterMembers(c, clusterHosts())
	want := []string{"web1", "db1", "api1", "api2"}
	if !slices.Equal(got, want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
}

// The selector is the HostFilter the rest of the catalogue uses: tags AND, the
// group, the keyword; its matches are a union with the explicit members and
// never repeat one.
func TestResolveClusterMembersSelectorUnionDedupes(t *testing.T) {
	hosts := clusterHosts()
	// A tag selector only.
	got := ResolveClusterMembers(Cluster{Tags: []string{"role=web"}}, hosts)
	if want := []string{"stage1", "web1"}; !slices.Equal(got, want) {
		t.Fatalf("tag selector = %v, want %v", got, want)
	}
	// Explicit member that the selector also matches: once, at its explicit
	// position.
	got = ResolveClusterMembers(Cluster{Members: []string{"web1"}, Group: "prod", Tags: []string{"role=web"}}, hosts)
	if want := []string{"web1"}; !slices.Equal(got, want) {
		t.Fatalf("dedupe = %v, want %v", got, want)
	}
	// Two tags are AND, the group is a third condition.
	got = ResolveClusterMembers(Cluster{Tags: []string{"env=prod", "role=api"}}, hosts)
	if want := []string{"api1", "api2"}; !slices.Equal(got, want) {
		t.Fatalf("two tags = %v, want %v", got, want)
	}
	// Keyword matches the alias (and the notes/tags), case-insensitively.
	got = ResolveClusterMembers(Cluster{Keyword: "STAGE"}, hosts)
	if want := []string{"stage1"}; !slices.Equal(got, want) {
		t.Fatalf("keyword = %v, want %v", got, want)
	}
	// A selector that matches nothing and no members is an empty cluster, not
	// an error and not nil-vs-empty noise.
	got = ResolveClusterMembers(Cluster{Tags: []string{"role=nope"}}, hosts)
	if len(got) != 0 {
		t.Fatalf("empty selector = %v, want nothing", got)
	}
}

// An explicit alias the catalogue does not know stays in the member list: the
// member line then reports that the host is missing, instead of the host
// disappearing silently from the cluster.
func TestResolveClusterMembersKeepsUnknownAlias(t *testing.T) {
	got := ResolveClusterMembers(Cluster{Members: []string{"web1", "ghost"}}, clusterHosts())
	if want := []string{"web1", "ghost"}; !slices.Equal(got, want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
}

// A cluster with nothing in it resolves to nothing (no members, no selector).
func TestResolveClusterMembersEmptyCluster(t *testing.T) {
	if got := ResolveClusterMembers(Cluster{}, clusterHosts()); len(got) != 0 {
		t.Fatalf("empty cluster = %v, want nothing", got)
	}
	if got := ResolveClusterMembers(Cluster{Members: []string{"  ", ""}}, clusterHosts()); len(got) != 0 {
		t.Fatalf("whitespace members = %v, want nothing", got)
	}
}

// Roles travel with the cluster, keyed by alias; the resolver does not touch
// them (a role for a selector member is the common case).
func TestClusterRolesSurviveNormalization(t *testing.T) {
	c, err := Parse([]byte(`{
	  "hosts": {
	    "web1": {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}},
	    "web2": {"addr": "10.0.0.6:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}}
	  },
	  "clusters": {
	    " web ": {
	      "members": [" web1 ", "web1", "web2"],
	      "roles": {"web1": " primary ", " web2 ": "replica", "": "x", "web1 ": ""},
	      "notes": "  web tier  "
	    }
	  }
	}`), t.TempDir())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cl, ok := c.Clusters["web"]
	if !ok {
		t.Fatalf("cluster  web  was not normalized to web: %+v", c.Clusters)
	}
	if len(c.Clusters) != 1 {
		t.Fatalf("clusters = %+v", c.Clusters)
	}
	if want := []string{"web1", "web2"}; !slices.Equal(cl.Members, want) {
		t.Fatalf("members = %v, want %v", cl.Members, want)
	}
	if cl.Notes != "web tier" {
		t.Fatalf("notes = %q", cl.Notes)
	}
	if got := cl.Roles; len(got) != 2 || got["web1"] != "primary" || got["web2"] != "replica" {
		t.Fatalf("roles = %v", got)
	}
	// The roles still name the resolved members.
	resolved := ResolveClusterMembers(cl, c.HostMetas())
	for alias := range cl.Roles {
		if !slices.Contains(resolved, alias) {
			t.Fatalf("role %q is not a member of %v", alias, resolved)
		}
	}
}

// Normalization: empty cluster names and empty members are dropped, duplicates
// removed in declaration order, tags normalized like host tags, and a cluster
// with nothing left is still kept if it has a name (it may get members from
// its selector later).
func TestClustersNormalizedOnParse(t *testing.T) {
	c, err := Parse([]byte(`{
	  "hosts": {},
	  "clusters": {
	    "": {"members": ["a"]},
	    "   ": {"members": ["b"]},
	    "spaced": {"members": ["  x  ", "", "y", "x"], "tags": [" Prod ", "prod", ""]},
	    "selector-only": {"group": " prod ", "keyword": " web "}
	  }
	}`), t.TempDir())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(c.Clusters) != 2 {
		t.Fatalf("clusters = %+v", c.Clusters)
	}
	if _, ok := c.Clusters[""]; ok {
		t.Fatal("an empty cluster name must be dropped")
	}
	sp := c.Clusters["spaced"]
	if want := []string{"x", "y"}; !slices.Equal(sp.Members, want) {
		t.Fatalf("members = %v, want %v", sp.Members, want)
	}
	if want := []string{"Prod"}; !slices.Equal(sp.Tags, want) {
		t.Fatalf("tags = %v, want %v", sp.Tags, want)
	}
	sel := c.Clusters["selector-only"]
	if sel.Group != "prod" || sel.Keyword != "web" {
		t.Fatalf("selector = %+v", sel)
	}
	if len(sel.Members) != 0 {
		t.Fatalf("selector-only members = %v", sel.Members)
	}
}

// A config without clusters stays without them (no empty map in the JSON), and
// the names come back sorted for the daemon and the CLI.
func TestClusterNamesAndAbsentField(t *testing.T) {
	c, err := Parse([]byte(`{"hosts": {}}`), t.TempDir())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.Clusters != nil {
		t.Fatalf("clusters = %+v, want nil when absent", c.Clusters)
	}
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"clusters"`) {
		t.Fatalf("an absent cluster map must not be marshalled: %s", out)
	}
	if names := c.ClusterNames(); len(names) != 0 {
		t.Fatalf("names = %v, want nothing", names)
	}

	c.Clusters = map[string]Cluster{
		"web":  {Members: []string{"web1"}},
		"data": {Members: []string{"db1"}},
		"app":  {Members: []string{"api1"}},
	}
	if got := c.ClusterNames(); !slices.Equal(got, []string{"app", "data", "web"}) {
		t.Fatalf("names = %v, want sorted", got)
	}
}

// Two keys that trim to the same name collide: the exact key wins over a
// padded one whichever order the map hands them over, and two padded keys are
// resolved by sorted key order — never by map iteration order. A cluster with
// a name but no members at all is kept (it may get a selector later, and it is
// still a valid empty cluster to list).
func TestClusterNameCollisionsAreDeterministic(t *testing.T) {
	for i := 0; i < 20; i++ {
		c, err := Parse([]byte(`{
		  "hosts": {},
		  "clusters": {
		    " web ": {"members": ["padded"]},
		    "web":   {"members": ["exact"]},
		    " api ": {"members": ["a"]},
		    "api ":  {"members": ["b"]},
		    "empty": {}
		  }
		}`), t.TempDir())
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(c.Clusters) != 3 {
			t.Fatalf("run %d: clusters = %v, want web/api/empty", i, c.Clusters)
		}
		if got := c.Clusters["web"].Members; !slices.Equal(got, []string{"exact"}) {
			t.Fatalf("run %d: the exact key must win, members = %v", i, got)
		}
		// " api " sorts before "api ", so the first padded key in sorted order
		// stays either way.
		if got := c.Clusters["api"].Members; !slices.Equal(got, []string{"a"}) {
			t.Fatalf("run %d: padded collision must pick the first sorted key, members = %v", i, got)
		}
		// An empty cluster (name only) is kept, with no members.
		if cl, ok := c.Clusters["empty"]; !ok || len(cl.Members) != 0 {
			t.Fatalf("run %d: empty cluster = %+v (ok=%v)", i, cl, ok)
		}
	}
}

// HostMetas is the catalogue in alias order, which is the order the selector
// adds hosts in: a cluster's member list must not depend on map iteration.
func TestHostMetasAreSortedAndResolverIsStable(t *testing.T) {
	c, err := Parse([]byte(`{
	  "hosts": {
	    "web1": {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["env=prod"]},
	    "api1": {"addr": "10.0.0.4:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["env=prod"]},
	    "db1":  {"addr": "10.0.0.3:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["env=prod"]}
	  },
	  "clusters": {"prod": {"members": ["web1"], "group": "prod"}}
	}`), t.TempDir())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	metas := c.HostMetas()
	aliases := make([]string, 0, len(metas))
	for _, m := range metas {
		aliases = append(aliases, m.Alias)
	}
	if want := []string{"api1", "db1", "web1"}; !slices.Equal(aliases, want) {
		t.Fatalf("HostMetas = %v, want %v", aliases, want)
	}
	// Ten resolutions in a row must agree: the selector's hosts come in
	// catalogue order, not map order.
	for i := 0; i < 10; i++ {
		got := ResolveClusterMembers(c.Clusters["prod"], metas)
		if want := []string{"web1", "api1", "db1"}; !slices.Equal(got, want) {
			t.Fatalf("run %d: members = %v, want %v", i, got, want)
		}
	}
	if got := (&Config{}).HostMetas(); len(got) != 0 {
		t.Fatalf("empty catalogue = %v", got)
	}
}
