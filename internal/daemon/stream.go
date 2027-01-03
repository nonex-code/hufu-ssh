package daemon

// Progress streams on the mux path: an op that runs for a while (a transfer,
// today) pushes progress frames on the request that asked for it —
// {"stream":"xfer","id":"<request id>","seq":N,"data":{...}} — before the
// response frame. Only the mux path has a connection to push to: the legacy
// one-shot path has none, so muxStreamFor answers nil there and every emitter
// is a no-op.

import (
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// muxStreamer writes stream frames for one request on one mux connection.
type muxStreamer struct {
	mc  *muxConn
	id  string
	seq atomic.Int64
}

// emit writes one stream frame for this request. A write failure is ignored:
// the response frame that follows reports the outcome anyway, and the
// connection dies with the peer.
func (m *muxStreamer) emit(stream string, data any) {
	if m == nil || m.mc == nil {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	seq := m.seq.Add(1)
	m.mc.writeMu.Lock()
	_ = wire.Encode(m.mc.conn, &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		ID: m.id, Stream: stream, Seq: seq, Data: raw,
	}})
	m.mc.writeMu.Unlock()
}

type muxStreamKey struct{}

// withMuxStream attaches the request's stream emitter to its context.
func withMuxStream(ctx context.Context, m *muxStreamer) context.Context {
	return context.WithValue(ctx, muxStreamKey{}, m)
}

// muxStreamFor returns the stream emitter of the request carried by ctx, or
// nil when there is none (the legacy path, a unit test).
func muxStreamFor(ctx context.Context) *muxStreamer {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(muxStreamKey{}).(*muxStreamer)
	return m
}

// xferProgress returns a throttled progress reporter for one transfer, or nil
// when the request did not arrive on the mux path. The payload is
// {"op","done","total","local","remote"}: done is monotonic and reaches total
// once the copy finished; a resumed transfer starts at the resume offset.
func xferProgress(ctx context.Context, op, local, remote string, total int64) func(done int64) {
	st := muxStreamFor(ctx)
	if st == nil {
		return nil
	}
	var lastAt time.Time
	lastDone := int64(-1)
	return func(done int64) {
		if done != total && lastDone >= 0 && time.Since(lastAt) < 200*time.Millisecond && done-lastDone < 128<<10 {
			return
		}
		lastAt = time.Now()
		lastDone = done
		st.emit(wire.StreamXfer, map[string]any{
			"op": op, "done": done, "total": total, "local": local, "remote": remote,
		})
	}
}

// progressReader reports every read through emit, so the emitter above decides
// how often a frame actually goes out.
type progressReader struct {
	r    io.Reader
	done int64
	emit func(done int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		if p.emit != nil {
			p.emit(p.done)
		}
	}
	return n, err
}
