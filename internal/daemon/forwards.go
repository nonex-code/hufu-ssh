package daemon

// Port forwards the server holds for a client (design #274, W3-A4).
//
// The forward is the server's: the listener lives on the server machine and
// the credentials stay there, the client only learns an id and what the tunnel
// is. A client that disconnects does not end it — only forward_stop or the
// server shutting down does.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Forward states reported in proto.ForwardInfo.State.
const (
	forwardStarted = "started"
	forwardStopped = "stopped"
)

// forwardEntry is one forward the server holds.
type forwardEntry struct {
	info proto.ForwardInfo
	fw   *Forward
	// owner is the connection that opened the forward. It is recorded for the
	// audit trail and for forward_list, but a disconnect does not stop the
	// forward: the entry outlives the connection that made it.
	owner string
}

// forwardStore keeps the live forwards of this server, in the order they were
// opened.
type forwardStore struct {
	mu    sync.Mutex
	items map[string]*forwardEntry
	order []string
}

func newForwardStore() *forwardStore {
	return &forwardStore{items: map[string]*forwardEntry{}}
}

func (st *forwardStore) add(e *forwardEntry) {
	st.mu.Lock()
	if _, dup := st.items[e.info.ID]; !dup {
		st.order = append(st.order, e.info.ID)
	}
	st.items[e.info.ID] = e
	st.mu.Unlock()
}

func (st *forwardStore) get(id string) *forwardEntry {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.items[id]
}

func (st *forwardStore) remove(id string) {
	st.mu.Lock()
	delete(st.items, id)
	for i, x := range st.order {
		if x == id {
			st.order = append(st.order[:i], st.order[i+1:]...)
			break
		}
	}
	st.mu.Unlock()
}

// list answers forward_list: the live forwards, oldest first.
func (st *forwardStore) list() []proto.ForwardInfo {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]proto.ForwardInfo, 0, len(st.order))
	for _, id := range st.order {
		if e := st.items[id]; e != nil {
			out = append(out, e.info)
		}
	}
	return out
}

// snapshot lists the entries themselves.
func (st *forwardStore) snapshot() []*forwardEntry {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]*forwardEntry, 0, len(st.order))
	for _, id := range st.order {
		if e := st.items[id]; e != nil {
			out = append(out, e)
		}
	}
	return out
}

// openForward opens one tunnel for forward_start; nil means the real
// StartForward. A test replaces it with a fake so the forward ops can be
// driven without an SSH host.
func (s *Server) openForward(ctx context.Context, host, kind, listen, target string) (*Forward, error) {
	if s.forwardOpen != nil {
		return s.forwardOpen(ctx, host, kind, listen, target)
	}
	return s.StartForward(ctx, host, kind, listen, target)
}

// publishForward sends one forwards-topic event (design #274): the payload is
// {type, forward_id, host, kind, listen, target, error?}; seq and epoch are
// added by the bus.
func (s *Server) publishForward(typ string, info proto.ForwardInfo, errMsg string) {
	if s.bus == nil {
		return
	}
	ev := map[string]any{
		"type": typ, "forward_id": info.ID, "host": info.Host,
		"kind": info.Kind, "listen": info.Listen, "target": info.Target,
	}
	if errMsg != "" {
		ev["error"] = errMsg
	}
	s.bus.publish(wire.TopicForwards, ev)
}

// closeAllForwards stops every forward. The server is going away, so its
// listeners are; each one is announced on the forwards topic.
func (s *Server) closeAllForwards() {
	for _, e := range s.forwards.snapshot() {
		if e.fw != nil {
			_ = e.fw.Close()
		}
		s.forwards.remove(e.info.ID)
		stopped := e.info
		stopped.State = forwardStopped
		s.publishForward("forward.stopped", stopped, "")
	}
}

// forwardAuditDetail is the audit Detail of a forward request: which tunnel
// (id, host, rule) was started or stopped, so the row says what changed rather
// than only that forward_start happened (W8-I6). A list, a refusal or a stop
// of an unknown id has nothing to name and leaves Detail empty.
func forwardAuditDetail(op string, resp proto.Response) string {
	if !resp.OK || len(resp.Forwards) == 0 {
		return ""
	}
	info := resp.Forwards[0]
	switch op {
	case "forward_start":
		return fmt.Sprintf("forward %s started: %s %s → %s on %s", info.ID, info.Kind, info.Listen, info.Target, info.Host)
	case "forward_stop":
		return fmt.Sprintf("forward %s stopped: %s %s on %s", info.ID, info.Kind, info.Listen, info.Host)
	}
	return ""
}

// handleForwardOp answers forward_start, forward_stop and forward_list on the
// mux path. The capability gate has already run (opcap: start and stop are
// human-only and need the forward capability, list needs forward).
func (s *Server) handleForwardOp(ctx context.Context, mc *muxConn, req proto.Request, raw json.RawMessage) proto.Response {
	switch req.Op {
	case "forward_start":
		var a struct {
			Host   string `json:"host"`
			Kind   string `json:"kind"`
			Listen string `json:"listen"`
			Target string `json:"target"`
		}
		if err := json.Unmarshal(opArgs(raw), &a); err != nil {
			return fail(proto.ErrUsage, "forward_start: the arguments are not a JSON object", req.Host)
		}
		a.Host = strings.TrimSpace(a.Host)
		a.Kind = strings.TrimSpace(a.Kind)
		a.Listen = strings.TrimSpace(a.Listen)
		a.Target = strings.TrimSpace(a.Target)
		if a.Host == "" || a.Listen == "" {
			return fail(proto.ErrUsage, "forward_start needs host and listen (and target for a local or remote forward)", req.Host)
		}
		if a.Kind == "" {
			a.Kind = ForwardLocal
		}
		fw, err := s.openForward(ctx, a.Host, a.Kind, a.Listen, a.Target)
		if err != nil {
			code, msg := codeOf(err)
			s.publishForward("forward.error", proto.ForwardInfo{
				Host: a.Host, Kind: a.Kind, Listen: a.Listen, Target: a.Target, State: "error",
			}, msg)
			resp := fail(code, msg, a.Host)
			if resp.Error != nil {
				resp.Error.HostKey = hostKeyDetail(err)
			}
			return resp
		}
		id := "fw-" + newID()[:8]
		owner := ""
		if mc != nil {
			owner = mc.id
		}
		e := &forwardEntry{fw: fw, owner: owner, info: proto.ForwardInfo{
			ID: id, Host: a.Host, Kind: fw.Kind(), Listen: fw.Listen(), Target: fw.Target(),
			State: forwardStarted, Started: time.Now().UTC(),
		}}
		s.forwards.add(e)
		s.publishForward("forward.started", e.info, "")
		return proto.Response{OK: true, Host: a.Host, ForwardID: id, Forwards: []proto.ForwardInfo{e.info}}
	case "forward_stop":
		var a struct {
			ID        string `json:"id"`
			ForwardID string `json:"forward_id"`
		}
		_ = json.Unmarshal(opArgs(raw), &a)
		id := strings.TrimSpace(a.ID)
		if id == "" {
			id = strings.TrimSpace(a.ForwardID)
		}
		if id == "" {
			return fail(proto.ErrUsage, "forward_stop needs the forward id", req.Host)
		}
		e := s.forwards.get(id)
		// Unknown or already stopped: stopping is idempotent and succeeds, so
		// a client that stops twice (or after a server restart) is not
		// punished for it (design #443).
		if e == nil {
			return proto.Response{OK: true, ForwardID: id}
		}
		if e.fw != nil {
			_ = e.fw.Close()
		}
		s.forwards.remove(id)
		stopped := e.info
		stopped.State = forwardStopped
		s.publishForward("forward.stopped", stopped, "")
		return proto.Response{OK: true, Host: e.info.Host, ForwardID: id, Forwards: []proto.ForwardInfo{stopped}}
	case "forward_list":
		return proto.Response{OK: true, Forwards: s.forwards.list()}
	}
	return fail(proto.ErrUnsupported, "unknown forward op", req.Host)
}
