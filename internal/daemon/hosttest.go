package daemon

// host_test is the connection form's 「测试连接」 button on the mux path: the
// equivalent of the daemon's TestHost method, which dials a host that is not
// (or not yet) in the catalogue and reports what failed (TCP, host key,
// authentication).
//
// It is NOT `ping`: ping needs a saved alias (hostFor), runs `true` over a
// session channel of a pooled connection and is a read operation. host_test
// takes the draft host spec itself, resolves it through the same parser a save
// would (config.Parse: env:/file: references resolved, paths expanded), dials
// it and answers with the protocol error code of the failure — host_key for a
// first-use or mismatched key, connect/auth otherwise. It is human-only
// (session capability): it dials a connection with whatever the human typed.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// handleHostTest answers host_test.
func (s *Server) handleHostTest(ctx context.Context, req proto.Request) proto.Response {
	var a struct {
		Alias string          `json:"alias"`
		Host  json.RawMessage `json:"host"`
	}
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, "host_test: the arguments are not a JSON object", req.Host)
		}
	}
	if len(a.Host) == 0 || strings.TrimSpace(string(a.Host)) == "null" {
		return fail(proto.ErrUsage, "host_test needs host (the draft connection spec)", req.Host)
	}
	alias := strings.TrimSpace(a.Alias)
	if alias == "" {
		alias = "draft"
	}
	payload, err := json.Marshal(map[string]any{"hosts": map[string]json.RawMessage{alias: a.Host}})
	if err != nil {
		return fail(proto.ErrUsage, "host_test: "+err.Error(), req.Host)
	}
	dir := s.config().Dir
	if dir == "" {
		dir = filepath.Dir(s.vaultPath)
	}
	cfg, err := config.Parse(payload, dir)
	if err != nil {
		return fail(proto.ErrUsage, "host_test: "+err.Error(), req.Host)
	}
	h := cfg.Hosts[alias]
	if h == nil {
		return fail(proto.ErrUsage, "host_test: the host spec has no address", req.Host)
	}
	if strings.TrimSpace(h.Addr) == "" {
		return fail(proto.ErrUsage, "host_test: host.addr is required", req.Host)
	}
	if err := s.TestHost(ctx, h); err != nil {
		code, msg := codeOf(err)
		if code == "" || code == proto.ErrInternal {
			code = proto.ErrConnect
		}
		resp := fail(code, msg, req.Host)
		if resp.Error != nil {
			resp.Error.HostKey = hostKeyDetail(err)
		}
		return resp
	}
	return proto.Response{OK: true, Host: req.Host}
}
