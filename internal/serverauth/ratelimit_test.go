package serverauth

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLimiterAllowsFiveThenRefuses(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	l := NewLimiterAt(DefaultPairLimit, DefaultPairWindow, func() time.Time { return now })
	for i := 0; i < DefaultPairLimit; i++ {
		if !l.Allow("10.0.0.5") {
			t.Fatalf("attempt %d was refused, the limit is %d", i+1, DefaultPairLimit)
		}
	}
	if l.Allow("10.0.0.5") {
		t.Fatalf("attempt %d was allowed, the limit is %d", DefaultPairLimit+1, DefaultPairLimit)
	}
	// A refused attempt does not reset the window: still refused.
	if l.Allow("10.0.0.5") {
		t.Fatal("a refused attempt reopened the window")
	}
	// Another address is unaffected.
	if !l.Allow("10.0.0.6") {
		t.Fatal("a second address was throttled by the first")
	}
}

func TestLimiterWindowSlides(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	l := NewLimiterAt(DefaultPairLimit, DefaultPairWindow, func() time.Time { return now })
	for i := 0; i < DefaultPairLimit; i++ {
		l.Allow("k")
	}
	if l.RetryAfter("k") <= 0 {
		t.Fatal("RetryAfter = 0 while the window is full")
	}
	if l.RetryAfter("k") > DefaultPairWindow {
		t.Fatalf("RetryAfter = %v, longer than the window %v", l.RetryAfter("k"), DefaultPairWindow)
	}
	now = now.Add(DefaultPairWindow + time.Second)
	if !l.Allow("k") {
		t.Fatal("the window did not slide: the address is still refused")
	}
	if got := l.RetryAfter("free"); got != 0 {
		t.Fatalf("RetryAfter for an untouched key = %v, want 0", got)
	}
}

func TestLimiterRetryAfterDoesNotRecord(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	l := NewLimiterAt(2, time.Minute, func() time.Time { return now })
	l.Allow("k")
	l.Allow("k")
	for i := 0; i < 5; i++ {
		if l.RetryAfter("k") == 0 {
			t.Fatal("RetryAfter dropped to 0 without time passing")
		}
	}
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("k") {
		t.Fatal("RetryAfter calls consumed the budget")
	}
}

func TestLimiterExpiresEntriesAndStaysBounded(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	l := NewLimiterAt(2, time.Minute, func() time.Time { return now })
	// Far more keys than the table holds: the limiter must not grow past
	// MaxLimiterKeys.
	for i := 0; i < MaxLimiterKeys*3; i++ {
		l.Allow(fmt.Sprintf("10.0.%d.%d", i/256, i%256))
	}
	if got := l.Keys(); got > MaxLimiterKeys {
		t.Fatalf("limiter tracks %d keys, the cap is %d", got, MaxLimiterKeys)
	}
	// After the window the budget is back.
	now = now.Add(2 * time.Minute)
	for i := 0; i < 2; i++ {
		if !l.Allow("10.9.9.9") {
			t.Fatalf("attempt %d after the window was refused", i+1)
		}
	}
	if l.Allow("10.9.9.9") {
		t.Fatal("the limit is not enforced on a fresh key")
	}
}

func TestLimiterDefaults(t *testing.T) {
	l := NewLimiterAt(0, 0, nil)
	if l.limit != DefaultPairLimit {
		t.Fatalf("limit = %d, want %d", l.limit, DefaultPairLimit)
	}
	if l.window != DefaultPairWindow {
		t.Fatalf("window = %v, want %v", l.window, DefaultPairWindow)
	}
	if DefaultPairLimit != 5 || DefaultPairWindow != time.Minute {
		t.Fatalf("defaults are %d per %v, design round says 5 per minute", DefaultPairLimit, DefaultPairWindow)
	}
	if MaxLimiterKeys != 1024 {
		t.Fatalf("MaxLimiterKeys = %d, want 1024", MaxLimiterKeys)
	}
}

func TestLimiterConcurrent(t *testing.T) {
	now := time.Now()
	l := NewLimiterAt(DefaultPairLimit, DefaultPairWindow, func() time.Time { return now })
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				l.Allow(fmt.Sprintf("10.0.0.%d", g))
				l.Allow(fmt.Sprintf("10.0.1.%d", i%5))
				l.RetryAfter("10.0.0.1")
				_ = l.Keys()
			}
		}(g)
	}
	wg.Wait()
	// The clock does not move, so the per-key budget is exact.
	l2 := NewLimiterAt(DefaultPairLimit, DefaultPairWindow, func() time.Time { return now })
	for i := 0; i < DefaultPairLimit; i++ {
		if !l2.Allow("10.0.0.1") {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if l2.Allow("10.0.0.1") {
		t.Fatal("the limit is not exact under a fixed clock")
	}
}
