package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// handleHosts answers OpHosts: besides the host list it carries the catalogue's
// clusters in name order, with their members resolved against the catalogue
// (explicit members first, then the selector's matches in catalogue order) and
// the declaration copied beside them.
func TestHandleHostsCarriesClusters(t *testing.T) {
	s := tempTestServer(t, `{
	  "hosts": {
	    "web2": {"addr": "10.0.0.12:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["role=web"]},
	    "web1": {"addr": "10.0.0.11:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["role=web"]},
	    "db1":  {"addr": "10.0.0.13:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "data", "tags": ["role=db"]},
	    "api1": {"addr": "10.0.0.14:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "group": "prod", "tags": ["role=api"]}
	  },
	  "clusters": {
	    "web":  {"members": ["db1"], "tags": ["role=web"], "notes": "front tier", "roles": {"db1": "replica", "web1": "primary"}},
	    "prod": {"group": "prod"}
	  }
	}`)

	// A temporary connection is not in the catalogue, so no selector can name
	// it — even when it carries the very group and tag the selectors match.
	spec := tempSpec("10.0.0.99")
	spec.Group = "prod"
	spec.Tags = []string{"role=web"}
	tempAlias, err := s.RegisterTempHost("deploy@10.0.0.99:22", spec)
	if err != nil {
		t.Fatal(err)
	}

	resp := s.handleHosts(context.Background(), proto.Request{})
	if !resp.OK {
		t.Fatal("hosts list failed")
	}

	// The host list keeps its old behaviour: the temporary host is in it,
	// marked temporary, beside the four saved hosts.
	inHosts := false
	for _, h := range resp.Hosts {
		if h.Alias == tempAlias {
			inHosts = h.Temporary
		}
	}
	if len(resp.Hosts) != 5 || !inHosts {
		t.Fatalf("Hosts = %+v, want the 4 saved hosts and the temporary %q marked temporary", resp.Hosts, tempAlias)
	}

	// Clusters: name order, not declaration or map order.
	if len(resp.Clusters) != 2 {
		t.Fatalf("clusters = %+v, want 2", resp.Clusters)
	}
	if resp.Clusters[0].Name != "prod" || resp.Clusters[1].Name != "web" {
		t.Fatalf("clusters are not in name order: %q, %q", resp.Clusters[0].Name, resp.Clusters[1].Name)
	}

	// prod is a pure selector cluster: group=prod picks api1, web1, web2 in
	// catalogue (alias) order — and never the temporary host of that group.
	prod := resp.Clusters[0]
	if want := []string{"api1", "web1", "web2"}; !slices.Equal(prod.Members, want) {
		t.Fatalf("prod members = %v, want %v (group selector, catalogue order)", prod.Members, want)
	}
	if len(prod.Declared) != 0 || prod.Group != "prod" || prod.Keyword != "" || len(prod.Tags) != 0 || len(prod.Roles) != 0 || prod.Notes != "" {
		t.Fatalf("prod cluster = %+v", prod)
	}

	// web declares db1 (which comes first, before the selector's matches) and
	// selects role=web, which adds web1 and web2.
	web := resp.Clusters[1]
	if want := []string{"db1", "web1", "web2"}; !slices.Equal(web.Members, want) {
		t.Fatalf("web members = %v, want %v (declared first, then selector matches)", web.Members, want)
	}
	if want := []string{"db1"}; !slices.Equal(web.Declared, want) {
		t.Fatalf("web declared = %v, want %v", web.Declared, want)
	}
	if want := []string{"role=web"}; !slices.Equal(web.Tags, want) {
		t.Fatalf("web tags = %v, want %v", web.Tags, want)
	}
	if web.Notes != "front tier" || web.Group != "" || web.Keyword != "" {
		t.Fatalf("web pass-through = %+v", web)
	}
	if web.Roles["db1"] != "replica" || web.Roles["web1"] != "primary" || len(web.Roles) != 2 {
		t.Fatalf("web roles = %v", web.Roles)
	}

	// The temporary connection appears in no cluster, neither as a member nor
	// as a declaration.
	for _, c := range resp.Clusters {
		if slices.Contains(c.Members, tempAlias) || slices.Contains(c.Declared, tempAlias) {
			t.Fatalf("temporary host %q leaked into cluster %q: %+v", tempAlias, c.Name, c)
		}
	}

	// The answer is a copy: editing a cluster's roles, members, declaration or
	// tags must not touch the catalogue the next answer is built from.
	resp.Clusters[1].Roles["db1"] = "mutated"
	resp.Clusters[1].Members[0] = "mutated"
	resp.Clusters[1].Declared[0] = "mutated"
	resp.Clusters[1].Tags[0] = "mutated"
	again := s.handleHosts(context.Background(), proto.Request{})
	if len(again.Clusters) != 2 {
		t.Fatalf("second answer clusters = %+v", again.Clusters)
	}
	web = again.Clusters[1]
	if web.Roles["db1"] != "replica" || web.Members[0] != "db1" || web.Declared[0] != "db1" || web.Tags[0] != "role=web" {
		t.Fatalf("editing the answer touched the catalogue: %+v", web)
	}
}

// A catalogue without clusters leaves the field empty: the answer does not
// grow a clusters array for a feature nobody configured.
func TestHandleHostsWithoutClusters(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`)
	resp := s.handleHosts(context.Background(), proto.Request{})
	if !resp.OK || len(resp.Hosts) != 1 {
		t.Fatalf("response = %+v", resp)
	}
	if len(resp.Clusters) != 0 {
		t.Fatalf("clusters = %+v, want none", resp.Clusters)
	}
	// The wire form leaves the field out entirely.
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"clusters"`) {
		t.Fatalf("a cluster-less answer must not carry a clusters field: %s", raw)
	}
}

// An empty cluster (a name and nothing else) is still listed: members is an
// empty array, not null, so a client can render it without a nil check.
func TestHandleHostsWithEmptyCluster(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}, "clusters": {"empty": {}}}`)
	resp := s.handleHosts(context.Background(), proto.Request{})
	if len(resp.Clusters) != 1 {
		t.Fatalf("clusters = %+v, want the empty one", resp.Clusters)
	}
	c := resp.Clusters[0]
	if c.Name != "empty" || c.Members == nil || len(c.Members) != 0 {
		t.Fatalf("empty cluster = %+v (members must be [] not null)", c)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"members":[]`) {
		t.Fatalf("empty members must marshal as []: %s", raw)
	}
}
