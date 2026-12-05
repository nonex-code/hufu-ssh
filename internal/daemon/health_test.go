package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestHandleHealthRedactsAndBounds(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{
  "hosts": {
    "a": {"addr": "127.0.0.1:22", "user": "u", "auth": {"type": "password", "password": "hunter2"}}
  }
}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: filepath.Join(dir, "audit.log")})
	if err != nil {
		t.Fatal(err)
	}

	ring := health.NewRing(3)
	// Raw remote output is where a secret could leak; keep it large enough to
	// also exercise the size cap.
	ring.Add(health.Sample{
		Time: time.Now(), OS: "freebsd", Raw: strings.Repeat("hunter2 ", 3000),
	})
	hs := &healthSampler{
		id:         "a#1",
		host:       "a",
		interval:   15 * time.Second,
		thresholds: health.DefaultThresholds(),
		collector:  &health.Collector{Ring: ring},
		source:     healthSource,
		state:      health.StateConnected,
		status:     health.StatusUnsupported,
		reason:     "auth failed with hunter2",
	}
	s.healthByID[hs.id] = hs

	resp := s.handleHealth(context.Background(), proto.Request{Op: proto.OpHealth, Host: "a", SessionID: "a#1"})
	if resp.Error != nil || resp.Health == nil {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Health.Current == nil {
		t.Fatal("the current sample was dropped")
	}
	if strings.Contains(resp.Health.Current.Raw, "hunter2") || strings.Contains(resp.Health.Reason, "hunter2") {
		t.Fatalf("secret leaked: %+v", resp.Health)
	}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > health.MaxToolBytes+2048 {
		t.Fatalf("health reply is %d bytes", len(body))
	}
}

func TestStopHealthSamplerReleasesRegistry(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: filepath.Join(dir, "audit.log")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sh := &Shell{host: "a", srv: s}
	hs := &healthSampler{
		id:        "a#1",
		host:      "a",
		collector: &health.Collector{Ring: health.NewRing(2)},
		ctx:       ctx,
		cancel:    cancel,
	}
	s.healthByID[hs.id] = hs
	s.healthBySh[sh] = hs

	s.stopHealthSampler(sh)
	if len(s.healthByID) != 0 || len(s.healthBySh) != 0 {
		t.Fatalf("registry kept the closed session: %d/%d", len(s.healthByID), len(s.healthBySh))
	}
	if s.healthSamplerFor("a", "a#1") != nil {
		t.Fatal("a stopped session id still resolves")
	}
}
