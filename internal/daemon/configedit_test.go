package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// configEditServer builds a server whose catalogue writer behaves like
// agent.UpdateConfig: it applies fn to a fresh copy of the catalogue, parses
// the marshalled document again (the vault round-trip) and keeps it when the
// parse succeeds.
func configEditServer(t *testing.T, doc string) (*Server, func() *config.Config) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(doc), dir)
	if err != nil {
		t.Fatal(err)
	}
	cur := cfg
	s, err := New(Options{
		Config:    cfg,
		VaultPath: dir + "/vault",
		AuditPath: dir + "/audit.log",
		OnConfigWrite: func(fn func(*config.Config) error, _ map[string]any) error {
			data, err := cur.Marshal()
			if err != nil {
				return err
			}
			next, err := config.Parse(data, dir)
			if err != nil {
				return err
			}
			if err := fn(next); err != nil {
				return err
			}
			data, err = next.Marshal()
			if err != nil {
				return err
			}
			clean, err := config.Parse(data, dir)
			if err != nil {
				return err
			}
			cur = clean
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, func() *config.Config { return cur }
}

// A daemon without a catalogue writer (the credential-free MCP-side server, a
// plain test server) refuses the edit with a clear message.
func TestConfigEditWithoutWriterIsUnsupported(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log"})
	if err != nil {
		t.Fatal(err)
	}
	resp := s.handleConfigEdit(context.Background(), proto.Request{
		Op:     proto.OpConfigEdit,
		Source: proto.SourceCLI,
		Config: &proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: "x"},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnsupported {
		t.Fatalf("resp = %+v, want unsupported", resp)
	}
	for _, want := range []string{"vault master key", "window"} {
		if !strings.Contains(resp.Error.Message, want) {
			t.Fatalf("message %q does not tell the caller who can change the catalogue (want %q)", resp.Error.Message, want)
		}
	}
}

// A catalogue edit from a model-facing front end carries RequireApproval, so
// the daemon's gate asks a human — and refuses when nobody can answer. The
// edit must not be applied.
func TestConfigEditAsksForApproval(t *testing.T) {
	s, cur := configEditServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`)
	resp := s.handleConfigEdit(context.Background(), proto.Request{
		Op:              proto.OpConfigEdit,
		Source:          proto.SourceAI,
		Tool:            "host_delete",
		RequireApproval: true,
		Config:          &proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: "prod"},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalUnavailable {
		t.Fatalf("resp = %+v, want approval_unavailable", resp)
	}
	if cur().Hosts["prod"] == nil {
		t.Fatal("a refused config edit was applied anyway")
	}
}

// The whole host / group / forward / cluster lifecycle through OpConfigEdit,
// with a human-free policy so the gate is quiet (Source=cli, no RequireApproval).
func TestConfigEditHostGroupForwardClusterLifecycle(t *testing.T) {
	s, cur := configEditServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`)
	ctx := context.Background()
	apply := func(e *proto.ConfigEdit) proto.Response {
		t.Helper()
		return s.handleConfigEdit(ctx, proto.Request{Op: proto.OpConfigEdit, Source: proto.SourceCLI, Config: e})
	}

	// host_save: create a new host with everything it needs.
	resp := apply(&proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "web1",
		Host: &proto.HostEdit{
			Addr: "10.0.0.9", User: "deploy", AuthType: "key", Key: "/k",
		},
	})
	if resp.Error != nil {
		t.Fatalf("host_save create: %+v", resp.Error)
	}
	h := cur().Hosts["web1"]
	if h == nil || h.Addr != "10.0.0.9:22" || h.User != "deploy" {
		t.Fatalf("created host = %+v", h)
	}

	// Editing changes only what it names: notes and favorite here, the rest
	// stays as it was (旧字段不动).
	group := "prod"
	notes := "db primary"
	fav := true
	resp = apply(&proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "web1", From: "web1",
		Host: &proto.HostEdit{Notes: &notes, Favorite: &fav, Group: &group},
	})
	if resp.Error != nil {
		t.Fatalf("host_save edit: %+v", resp.Error)
	}
	h = cur().Hosts["web1"]
	if h.Addr != "10.0.0.9:22" || h.User != "deploy" || !strings.HasSuffix(h.Auth.Key, "k") {
		t.Fatalf("edit clobbered untouched fields: %+v", h)
	}
	if h.Notes != "db primary" || !h.Favorite || h.Group != "prod" {
		t.Fatalf("edit did not apply the given fields: %+v", h)
	}
	if !cur().GroupExists("prod") {
		t.Fatal("a group named on a host was not added to the group order")
	}

	// A rename moves the host to the new alias.
	resp = apply(&proto.ConfigEdit{Action: proto.ConfigHostSave, Alias: "web1b", From: "web1"})
	if resp.Error != nil {
		t.Fatalf("host_save rename: %+v", resp.Error)
	}
	if cur().Hosts["web1"] != nil || cur().Hosts["web1b"] == nil {
		t.Fatal("rename did not move the host")
	}

	// group_save: create, then rename (its host follows).
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigGroupSave, Name: "db"}); resp.Error != nil {
		t.Fatalf("group_save create: %+v", resp.Error)
	}
	if !cur().GroupExists("db") {
		t.Fatal("group_save did not create the group")
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigGroupSave, From: "prod", Name: "production"}); resp.Error != nil {
		t.Fatalf("group_save rename: %+v", resp.Error)
	}
	if cur().Hosts["web1b"].Group != "production" || !cur().GroupExists("production") {
		t.Fatalf("group rename did not follow: %+v groups=%v", cur().Hosts["web1b"], cur().Defaults.Groups)
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigGroupSave, From: "db", Name: "production"}); resp.Error == nil {
		t.Fatal("renaming onto an existing group was accepted")
	}

	// host_move_group and group_delete (the host stays, ungrouped).
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigHostMoveGroup, Alias: "web1b", Group: "db"}); resp.Error != nil {
		t.Fatalf("host_move_group: %+v", resp.Error)
	}
	if cur().Hosts["web1b"].Group != "db" {
		t.Fatalf("host was not moved: %+v", cur().Hosts["web1b"])
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigGroupDelete, Name: "db"}); resp.Error != nil {
		t.Fatalf("group_delete: %+v", resp.Error)
	}
	if cur().Hosts["web1b"] == nil || cur().Hosts["web1b"].Group != "" {
		t.Fatalf("group_delete must leave the host ungrouped: %+v", cur().Hosts["web1b"])
	}

	// forwards: save (twice = replace) and delete.
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigForwardSave, Alias: "web1b",
		Forward: &proto.ForwardEdit{Kind: "local", Listen: "127.0.0.1:8080", Target: "10.0.0.5:80"}}); resp.Error != nil {
		t.Fatalf("forward_save: %+v", resp.Error)
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigForwardSave, Alias: "web1b",
		Forward: &proto.ForwardEdit{Kind: "local", Listen: "127.0.0.1:8080", Target: "10.0.0.6:80"}}); resp.Error != nil {
		t.Fatalf("forward_save replace: %+v", resp.Error)
	}
	fws := cur().Hosts["web1b"].Forwards
	if len(fws) != 1 || fws[0].Target != "10.0.0.6:80" {
		t.Fatalf("forwards = %+v, want one replaced entry", fws)
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigForwardDelete, Alias: "web1b",
		Forward: &proto.ForwardEdit{Kind: "local", Listen: "127.0.0.1:8080"}}); resp.Error != nil {
		t.Fatalf("forward_delete: %+v", resp.Error)
	}
	if len(cur().Hosts["web1b"].Forwards) != 0 {
		t.Fatalf("forward_delete left entries: %+v", cur().Hosts["web1b"].Forwards)
	}

	// clusters: save and delete.
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigClusterSave, Name: "prod-cluster",
		Cluster: &proto.ClusterEdit{Members: []string{"prod", "web1b"}, Notes: "two hosts"}}); resp.Error != nil {
		t.Fatalf("cluster_save: %+v", resp.Error)
	}
	if cl, ok := cur().Clusters["prod-cluster"]; !ok || len(cl.Members) != 2 {
		t.Fatalf("cluster = %+v", cur().Clusters)
	}
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigClusterDelete, Name: "prod-cluster"}); resp.Error != nil {
		t.Fatalf("cluster_delete: %+v", resp.Error)
	}
	if _, ok := cur().Clusters["prod-cluster"]; ok {
		t.Fatal("cluster_delete left the cluster")
	}

	// host_delete removes the host and nothing else.
	if resp := apply(&proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: "web1b"}); resp.Error != nil {
		t.Fatalf("host_delete: %+v", resp.Error)
	}
	if cur().Hosts["web1b"] != nil || cur().Hosts["prod"] == nil {
		t.Fatalf("host_delete touched the wrong host: %+v", cur().Hosts)
	}
}

// Malformed edits are usage errors and change nothing; a literal password is never
// stored by a tool.
func TestConfigEditRefusals(t *testing.T) {
	s, cur := configEditServer(t, `{}`)
	ctx := context.Background()
	apply := func(e *proto.ConfigEdit) proto.Response {
		t.Helper()
		return s.handleConfigEdit(ctx, proto.Request{Op: proto.OpConfigEdit, Source: proto.SourceCLI, Config: e})
	}

	for _, tc := range []struct {
		name string
		edit *proto.ConfigEdit
	}{
		{"no action", &proto.ConfigEdit{}},
		{"unknown action", &proto.ConfigEdit{Action: "host_rename"}},
		{"save without alias", &proto.ConfigEdit{Action: proto.ConfigHostSave, Host: &proto.HostEdit{}}},
		{"delete unknown host", &proto.ConfigEdit{Action: proto.ConfigHostDelete, Alias: "nope"}},
		{"move unknown host", &proto.ConfigEdit{Action: proto.ConfigHostMoveGroup, Alias: "nope", Group: "g"}},
		{"delete unknown group", &proto.ConfigEdit{Action: proto.ConfigGroupDelete, Name: "nope"}},
		{"move to unknown host", &proto.ConfigEdit{Action: proto.ConfigForwardSave, Alias: "nope",
			Forward: &proto.ForwardEdit{Kind: "local", Listen: "127.0.0.1:1", Target: "t"}}},
		{"delete unknown cluster", &proto.ConfigEdit{Action: proto.ConfigClusterDelete, Name: "nope"}},
		{"literal password", &proto.ConfigEdit{Action: proto.ConfigHostSave, Alias: "bad",
			Host: &proto.HostEdit{Addr: "10.0.0.9", User: "u", AuthType: "password", PasswordRef: "hunter2"}}},
	} {
		resp := apply(tc.edit)
		if resp.Error == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !strings.Contains(strings.Join([]string{proto.ErrUsage, proto.ErrConfig}, ","), resp.Error.Code) {
			t.Errorf("%s: code = %s, want usage or config", tc.name, resp.Error.Code)
		}
	}
	if len(cur().Hosts) != 0 {
		t.Fatalf("refused edits changed the catalogue: %+v", cur().Hosts)
	}

	// A new host without addr/user is refused by the catalogue parser, not
	// half-written.
	resp := apply(&proto.ConfigEdit{Action: proto.ConfigHostSave, Alias: "incomplete",
		Host: &proto.HostEdit{Addr: "10.0.0.9", AuthType: "key", Key: "/k"}})
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "user is required") {
		t.Fatalf("incomplete host = %+v, want the parser's user-is-required", resp.Error)
	}
	if cur().Hosts["incomplete"] != nil {
		t.Fatal("an invalid host was stored")
	}
}
