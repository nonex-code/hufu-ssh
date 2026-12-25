package xfer

import (
	"fmt"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// humanBytes renders a size the way the summary and progress lines do.
func humanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < len(units)-1 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), units[exp])
}

// humanDuration is the summary's "4.5s".
func humanDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

const (
	progressEvery = 100 * time.Millisecond
	stallAfter    = 2 * time.Second
)

// progress draws one line that refreshes in place while a file moves: what is
// moving, how much of it, how fast, what is left, and how long since the last
// byte arrived. A stall is shown as a stall — deciding a transfer is dead
// belongs to the human and the SSH transport, not here.
type progress struct {
	term termcmd.Terminal
	now  func() time.Time

	start time.Time
	shown time.Time

	name      string
	total     int64
	done      int64
	fileStart time.Time
	lastByte  time.Time
	wrote     bool
}

func newProgress(term termcmd.Terminal) *progress {
	return &progress{term: term, now: time.Now}
}

func (p *progress) beginFile(name string, total int64) {
	now := p.now()
	if p.start.IsZero() {
		p.start = now
	}
	p.name, p.total, p.done = name, total, 0
	p.fileStart, p.lastByte = now, now
	p.drawAt(now, true)
}

// add counts bytes just read and refreshes the line. The stall is measured
// against the last byte before this one, so the gap is read, then closed.
func (p *progress) add(n int64) {
	now := p.now()
	p.done += n
	p.drawAt(now, false)
	p.lastByte = now
}

// endFile takes the progress line away: what stays is the summary.
func (p *progress) endFile() {
	if p.wrote {
		p.term.Feed([]byte("\r\x1b[K"))
		p.wrote = false
	}
}

func (p *progress) drawAt(now time.Time, force bool) {
	if !force && now.Sub(p.shown) < progressEvery {
		return
	}
	p.shown = now
	elapsed := now.Sub(p.fileStart).Seconds()
	rate := 0.0
	if elapsed > 0.05 {
		rate = float64(p.done) / elapsed
	}
	line := fmt.Sprintf("%s  %s", p.name, humanBytes(p.done))
	if p.total > 0 {
		pct := int(p.done * 100 / p.total)
		if pct > 100 {
			pct = 100
		}
		line += fmt.Sprintf("/%s  %3d%%", humanBytes(p.total), pct)
	}
	if rate > 0 {
		line += fmt.Sprintf("  %s/s", humanBytes(int64(rate)))
		if p.total > p.done {
			eta := time.Duration(float64(p.total-p.done) / rate * float64(time.Second))
			line += "  剩余 " + humanDuration(eta)
		}
	}
	if stalled := now.Sub(p.lastByte); stalled > stallAfter {
		line += fmt.Sprintf("  （已停滞 %s）", humanDuration(stalled))
	}
	p.term.Feed([]byte("\r\x1b[K" + line))
	p.wrote = true
}
