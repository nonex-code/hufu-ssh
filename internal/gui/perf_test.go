package gui

import (
	"fmt"
	"testing"
	"time"
	"unsafe"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// F7.2.1: three baseline benchmarks. They are deliberately cheap enough to run
// in CI (`go test -bench Baseline -benchmem ./internal/gui`) and give a number
// to compare a change against, rather than a flaky wall-clock assertion.
func BenchmarkBaselineStartupConfig(b *testing.B) {
	payload, err := config.EmptyPayload()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := config.Parse(payload, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBaselineLargeHostList(b *testing.B) {
	hosts := make([]proto.HostInfo, 10000)
	for i := range hosts {
		hosts[i] = proto.HostInfo{
			Alias: fmt.Sprintf("host-%05d", i),
			User:  "deploy",
			Addr:  fmt.Sprintf("10.%d.%d.%d:22", i/65536%256, i/256%256, i%256),
			Group: fmt.Sprintf("group-%d", i%20),
		}
	}
	a := &App{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := a.filterHosts(hosts, "host-099"); len(got) == 0 {
			b.Fatal("filter returned nothing")
		}
	}
}

func BenchmarkBaselineTerminalTabAllocation(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tb := &terminalTab{
			id: i, host: "prod", label: "prod",
			forwardPane: newForwardPane(),
			status:      tabConnecting,
		}
		if tb.id != i {
			b.Fatal("bad tab")
		}
	}
}

// The terminal tab is the per-session state the window keeps while a shell is
// open. Keep the struct small enough that opening many tabs is cheap.
func TestTerminalTabMemoryBaseline(t *testing.T) {
	const limit = 1024
	if got := unsafe.Sizeof(terminalTab{}); got > limit {
		t.Fatalf("terminalTab grew to %d bytes (baseline limit %d)", got, limit)
	}
}

func TestLargeHostListBaseline(t *testing.T) {
	hosts := make([]proto.HostInfo, 5000)
	for i := range hosts {
		hosts[i] = proto.HostInfo{Alias: fmt.Sprintf("host-%04d", i), Group: "prod"}
	}
	a := &App{}
	start := time.Now()
	got := a.filterHosts(hosts, "host-4999")
	elapsed := time.Since(start)
	if len(got) != 1 || got[0].Alias != "host-4999" {
		t.Fatalf("filter result = %+v", got)
	}
	// This is not a hard performance gate; it keeps an accidental O(n²)
	// regression visible even when benchmarks are not run.
	if elapsed > 500*time.Millisecond {
		t.Fatalf("filtering 5000 hosts took %s", elapsed)
	}
}
