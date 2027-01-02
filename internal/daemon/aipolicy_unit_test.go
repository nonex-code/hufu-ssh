package daemon

import (
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func leaseConfig(window time.Duration, hosts map[string]*config.Host) *config.Config {
	return &config.Config{
		AI:    &config.AIConfig{Policy: config.AIPolicy{ConfirmWindow: config.Duration(window)}},
		Hosts: hosts,
	}
}

func TestAILeaseExpiresAtItsDeadline(t *testing.T) {
	s := &Server{}
	now := time.Now()
	if s.aiLeaseValid("dev", now) {
		t.Fatal("a host with no lease must not be valid")
	}
	s.setAILease("dev", now.Add(time.Minute))
	if !s.aiLeaseValid("dev", now) {
		t.Fatal("a fresh lease must be valid")
	}
	if s.aiLeaseValid("other", now) {
		t.Fatal("a lease must only cover its own host")
	}
	if !s.aiLeaseValid("dev", now.Add(59*time.Second)) {
		t.Fatal("the lease must stay valid until its deadline")
	}
	if s.aiLeaseValid("dev", now.Add(time.Minute)) {
		t.Fatal("the lease must expire at its deadline")
	}
	s.aiLeaseMu.Lock()
	_, kept := s.aiLeases["dev"]
	s.aiLeaseMu.Unlock()
	if kept {
		t.Fatal("an expired lease must be dropped, not kept in the map")
	}
}

func TestSetConfigClearsStaleAILeases(t *testing.T) {
	now := time.Now()
	host := func(ai string, confirm bool, win time.Duration) *config.Host {
		return &config.Host{Alias: "x", AI: ai, AIConfirm: confirm, AIConfirmWindow: config.Duration(win)}
	}

	t.Run("host changes", func(t *testing.T) {
		old := leaseConfig(15*time.Minute, map[string]*config.Host{
			"same":     host("", true, 10*time.Minute),
			"gone":     host("", true, 10*time.Minute),
			"window":   host("", true, 10*time.Minute),
			"toggle":   host("", true, 10*time.Minute),
			"aichange": host("allow", true, 10*time.Minute),
		})
		next := leaseConfig(15*time.Minute, map[string]*config.Host{
			"same":     host("", true, 10*time.Minute),
			"window":   host("", true, 5*time.Minute),
			"toggle":   host("", false, 10*time.Minute),
			"aichange": host("deny", true, 10*time.Minute),
		})
		s := &Server{aiLeases: map[string]time.Time{}}
		for alias := range old.Hosts {
			s.setAILease(alias, now.Add(time.Minute))
		}
		// A temporary host's lease survives a save: it is not in the catalogue.
		s.temp.m = map[string]*config.Host{"tmp": {Alias: "tmp"}}
		s.setAILease("tmp", now.Add(time.Minute))

		s.clearStaleAILeases(old, next)

		s.aiLeaseMu.Lock()
		defer s.aiLeaseMu.Unlock()
		if _, ok := s.aiLeases["same"]; !ok {
			t.Error("unchanged host lost its lease")
		}
		for _, alias := range []string{"gone", "window", "toggle", "aichange"} {
			if _, ok := s.aiLeases[alias]; ok {
				t.Errorf("%s kept its lease across a change", alias)
			}
		}
		if _, ok := s.aiLeases["tmp"]; !ok {
			t.Error("temporary host lost its lease on an unrelated save")
		}
	})

	t.Run("global window change", func(t *testing.T) {
		hosts := map[string]*config.Host{"dev": host("", true, 0)}
		old := leaseConfig(15*time.Minute, hosts)
		next := leaseConfig(30*time.Minute, hosts)
		s := &Server{aiLeases: map[string]time.Time{"dev": now.Add(time.Minute)}}
		s.clearStaleAILeases(old, next)
		if s.aiLeaseValid("dev", now) {
			t.Error("changing ai.policy.confirm_window must drop the lease")
		}
	})
}
