package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Every successful server-side save moves the catalogue revision by one, an
// edit built from an old rev is refused with config_stale (nothing written),
// and an edit with no if_rev stays last-write-wins for older clients.
func TestConfigRevBumpsAndCAS(t *testing.T) {
	// newTestServer is the "serve" form: the daemon owns the vault and seals
	// each save itself, exactly like the production writer.
	s := newTestServer(t, nil, "correct-horse")
	cur := func() int64 { return s.config().ConfigRev }
	if got := cur(); got != 0 {
		t.Fatalf("initial rev = %d, want 0", got)
	}
	edit := func(name string, ifRev *int64) proto.Response {
		return s.handleConfigEdit(context.Background(), proto.Request{Op: proto.OpConfigEdit,
			Config: &proto.ConfigEdit{Action: proto.ConfigGroupSave, Name: name, IfRev: ifRev}})
	}

	// A vault that never changed is rev 0, and if_rev=0 is accepted on it.
	zero := int64(0)
	r0 := edit("g0", &zero)
	if r0.Error != nil {
		t.Fatalf("if_rev=0 on a rev-0 catalogue: %+v", r0.Error)
	}
	if r0.Rev == nil || *r0.Rev != 1 || cur() != 1 {
		t.Fatalf("after first save: resp rev=%v cfg rev=%d, want 1", r0.Rev, cur())
	}

	// No if_rev: last-write-wins, rev moves 1 -> 2.
	r1 := edit("db", nil)
	if r1.Error != nil {
		t.Fatalf("edit without if_rev: %+v", r1.Error)
	}
	if r1.Rev == nil || *r1.Rev != 2 || cur() != 2 {
		t.Fatalf("after second save: resp rev=%v cfg rev=%d, want 2", r1.Rev, cur())
	}

	// if_rev matches: applied, rev 2 -> 3.
	two := int64(2)
	r2 := edit("cache", &two)
	if r2.Error != nil {
		t.Fatalf("edit with matching if_rev: %+v", r2.Error)
	}
	if r2.Rev == nil || *r2.Rev != 3 || cur() != 3 {
		t.Fatalf("after third save: resp rev=%v cfg rev=%d, want 3", r2.Rev, cur())
	}

	// The same if_rev again (another writer saved in between): refused,
	// nothing written, and the reply carries the current rev with the error.
	r3 := edit("stale-group", &two)
	if r3.Error == nil || r3.Error.Code != proto.ErrConfigStale {
		t.Fatalf("stale edit = %+v, want %s", r3.Error, proto.ErrConfigStale)
	}
	if r3.Rev == nil || *r3.Rev != 3 {
		t.Fatalf("stale reply rev = %v, want the current rev 3", r3.Rev)
	}
	if cur() != 3 {
		t.Fatalf("a refused edit moved the rev to %d", cur())
	}
	for _, g := range s.config().Defaults.Groups {
		if g == "stale-group" {
			t.Fatal("a refused edit was applied")
		}
	}
	// config_stale is not a new exit code: it falls into the default (usage).
	if got := r3.ExitCodeFor(); got != proto.ExitUsage {
		t.Fatalf("config_stale exit = %d, want %d", got, proto.ExitUsage)
	}

	// An if_rev above the current rev is stale as well.
	five := int64(5)
	if r := edit("future", &five); r.Error == nil || r.Error.Code != proto.ErrConfigStale {
		t.Fatalf("if_rev above the current rev = %+v, want %s", r.Error, proto.ErrConfigStale)
	}

	// The hosts view carries the rev the client builds its next edit on, and
	// an edit with that rev is accepted.
	hosts := s.handleHosts(context.Background(), proto.Request{Op: proto.OpHosts})
	if hosts.Rev == nil || *hosts.Rev != cur() {
		t.Fatalf("hosts rev = %v, want %d", hosts.Rev, cur())
	}
	fromHosts := *hosts.Rev
	if r := edit("after-hosts", &fromHosts); r.Error != nil {
		t.Fatalf("edit with the hosts rev: %+v", r.Error)
	}
}

// A successful edit publishes config_changed{rev, summary} on the config
// topic; a stale one publishes nothing.
func TestConfigChangedBroadcast(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	startRev := s.config().ConfigRev

	var mu sync.Mutex
	type ev struct {
		Type string
		Rev  int64
		Sum  string
	}
	var got []ev
	s.bus.subscribe("sub-cfg", "conn-test", []string{wire.TopicConfig}, nil, func(f *wire.Frame) bool {
		if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Topic != wire.TopicConfig {
			return true
		}
		var p struct {
			Type    string `json:"type"`
			Rev     int64  `json:"rev"`
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal(f.Event.Event, &p); err == nil {
			mu.Lock()
			got = append(got, ev{p.Type, p.Rev, p.Summary})
			mu.Unlock()
		}
		return true
	})

	edit := func(name string, ifRev int64) proto.Response {
		return s.handleConfigEdit(context.Background(), proto.Request{Op: proto.OpConfigEdit,
			Config: &proto.ConfigEdit{Action: proto.ConfigGroupSave, Name: name, IfRev: &ifRev}})
	}
	resp := edit("rev-grp", startRev)
	if resp.Error != nil {
		t.Fatalf("edit: %+v", resp.Error)
	}
	if resp.Rev == nil || *resp.Rev != startRev+1 {
		t.Fatalf("edit reply rev = %v, want %d", resp.Rev, startRev+1)
	}

	mu.Lock()
	if len(got) != 1 {
		mu.Unlock()
		t.Fatalf("config events = %d, want 1", len(got))
	}
	e := got[0]
	mu.Unlock()
	if e.Type != "config_changed" || e.Rev != startRev+1 || e.Sum == "" {
		t.Fatalf("config_changed payload = %+v", e)
	}

	// A stale edit publishes nothing.
	stale := edit("rev-grp-2", startRev)
	if stale.Error == nil || stale.Error.Code != proto.ErrConfigStale {
		t.Fatalf("stale edit = %+v", stale.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("a stale edit published an event: %+v", got)
	}
}

// The serve form's own writer bumps the revision for a first-use pin too, and
// a pin that decided nothing (the host is already pinned) is neither a write
// nor a revision nor an event.
func TestOwnPinHostKeyBumpsRevAndBroadcasts(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")

	var mu sync.Mutex
	var revs []int64
	var summaries []string
	s.bus.subscribe("sub-pin", "conn-test", []string{wire.TopicConfig}, nil, func(f *wire.Frame) bool {
		if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Topic != wire.TopicConfig {
			return true
		}
		var p struct {
			Rev     int64  `json:"rev"`
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal(f.Event.Event, &p); err != nil {
			return true
		}
		mu.Lock()
		revs = append(revs, p.Rev)
		summaries = append(summaries, p.Summary)
		mu.Unlock()
		return true
	})

	// One host in the catalogue (config_edit through the same own writer).
	edit := s.handleConfigEdit(context.Background(), proto.Request{Op: proto.OpConfigEdit,
		Config: &proto.ConfigEdit{Action: proto.ConfigHostSave, Alias: "tofu",
			Host: &proto.HostEdit{Addr: "192.0.2.10", User: "deploy", AuthType: "key", Key: "/k"}}})
	if edit.Error != nil {
		t.Fatalf("host_save: %+v", edit.Error)
	}
	if rev := s.config().ConfigRev; rev != 1 {
		t.Fatalf("rev after the host save = %d, want 1", rev)
	}

	const pin = "SHA256:Ux8n0n3Vq2kS9m1xYj5oZpQ0l5c4s1Ff2g7h8j9k0lm"
	if err := s.ownPinHostKey("tofu", pin); err != nil {
		t.Fatalf("ownPinHostKey: %v", err)
	}
	if rev := s.config().ConfigRev; rev != 2 {
		t.Fatalf("rev after one pin = %d, want 2", rev)
	}
	// An explicit pin is not overwritten, and a pin that decided nothing is
	// not a revision: neither the rev nor the topic moves.
	if err := s.ownPinHostKey("tofu", "SHA256:other"); err != nil {
		t.Fatalf("second ownPinHostKey: %v", err)
	}
	if err := s.ownPinHostKey("nope", pin); err != nil {
		t.Fatalf("ownPinHostKey of a vanished host: %v", err)
	}
	if rev := s.config().ConfigRev; rev != 2 {
		t.Fatalf("rev after no-op pins = %d, want 2", rev)
	}
	if got := s.config().Hosts["tofu"].HostKey; got != pin {
		t.Fatalf("host key = %q, want the first pin %q", got, pin)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []int64{1, 2}
	if len(revs) != len(want) {
		t.Fatalf("config_changed events = %d (revs %v), want %v", len(revs), revs, want)
	}
	for i, r := range want {
		if revs[i] != r {
			t.Fatalf("config_changed revs = %v, want %v", revs, want)
		}
	}
	if summaries[1] == "" {
		t.Fatalf("the pin's config_changed carries no summary: %v", summaries)
	}
}

// A daemon whose writer comes from outside (the embedded agent's
// UpdateConfig, which has no bus of its own) still announces config_changed
// once per write the revision moved for.
func TestConfigChangedFromAForeignWriter(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	var srv *Server
	s, err := New(Options{
		Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: filepath.Join(dir, "audit.log"),
		OnConfigWrite: func(fn func(*config.Config) error, _ map[string]any) error {
			data, err := srv.config().Marshal()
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
			next.ConfigRev++ // what agent.saveLocked does for a write
			out, err := next.Marshal()
			if err != nil {
				return err
			}
			clean, err := config.Parse(out, dir)
			if err != nil {
				return err
			}
			srv.SetConfig(clean)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv = s
	t.Cleanup(s.Shutdown)

	var mu sync.Mutex
	var got []int64
	s.bus.subscribe("sub-foreign", "conn-test", []string{wire.TopicConfig}, nil, func(f *wire.Frame) bool {
		if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Topic != wire.TopicConfig {
			return true
		}
		var p struct {
			Type string `json:"type"`
			Rev  int64  `json:"rev"`
			Sum  string `json:"summary"`
		}
		if err := json.Unmarshal(f.Event.Event, &p); err == nil && p.Type == "config_changed" && p.Sum != "" {
			mu.Lock()
			got = append(got, p.Rev)
			mu.Unlock()
		}
		return true
	})

	resp := s.handleConfigEdit(context.Background(), proto.Request{Op: proto.OpConfigEdit,
		Config: &proto.ConfigEdit{Action: proto.ConfigGroupSave, Name: "g1"}})
	if resp.Error != nil || resp.Rev == nil || *resp.Rev != 1 {
		t.Fatalf("edit through a foreign writer = %+v", resp)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("config_changed from a foreign writer = %v, want one event at rev 1", got)
	}
}
