package xfer

import (
	"strings"
	"testing"
	"time"
)

func TestProgressDrawsBytesRateEtaAndStall(t *testing.T) {
	term := &fakeTerm{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgress(term)
	p.now = func() time.Time { return now }

	p.beginFile("a.bin", 1024*1024)
	first := term.text()
	if !strings.Contains(first, "a.bin  0 B/1.0 MiB    0%") {
		t.Fatalf("first line = %q", first)
	}

	// Half the file at 200ms: rate and ETA appear.
	now = now.Add(200 * time.Millisecond)
	p.add(512 * 1024)
	mid := term.text()
	for _, want := range []string{"512.0 KiB/1.0 MiB", " 50%", "/s", "剩余"} {
		if !strings.Contains(mid, want) {
			t.Errorf("mid line missing %q: %q", want, mid)
		}
	}

	// Throttled: a second chunk inside 100ms does not redraw.
	p.add(1)
	if strings.Count(term.text(), "\r\x1b[K") != strings.Count(mid, "\r\x1b[K") {
		t.Errorf("progress redrew inside the throttle window")
	}

	// A 3s gap before the next byte shows as a stall, then closes.
	now = now.Add(3 * time.Second)
	p.add(1024)
	if got := term.text(); !strings.Contains(got, "已停滞") {
		t.Errorf("no stall shown: %q", got)
	}
	now = now.Add(150 * time.Millisecond)
	p.add(1024)
	if got := term.text(); strings.Contains(got[strings.LastIndex(got, "\r\x1b[K"):], "已停滞") {
		t.Errorf("the stall did not close: %q", got)
	}

	p.endFile()
	if got := term.text(); !strings.HasSuffix(got, "\r\x1b[K") {
		t.Errorf("the progress line was not cleared: %q", got)
	}
}

func TestHumanBytesAndDuration(t *testing.T) {
	cases := map[int64]string{
		0:                  "0 B",
		512:                "512 B",
		1024:               "1.0 KiB",
		1536:               "1.5 KiB",
		1024 * 1024:        "1.0 MiB",
		1258291:            "1.2 MiB",
		1024 * 1024 * 1024: "1.0 GiB",
	}
	for n, want := range cases {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
	if got := humanDuration(4500 * time.Millisecond); got != "4.5s" {
		t.Errorf("humanDuration = %q", got)
	}
}
