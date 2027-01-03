package daemon

// The temporary-connection ops (temp_host_*): the five things the window used
// to do through the in-process agent (RegisterTempHost, TempHostSpec,
// ForgetTempHost, SetTempHostPassword, TrustTempHostKey) now that the window
// is a mux client of the daemon.
//
// A temporary connection lives in the daemon's memory only (internal/daemon
// temp.go): it is never written to the catalogue or the vault, and the last
// session that used it forgets it. The ops carry the session capability and
// are human-only: a machine device that could register a temporary host could
// dial a machine the catalogue hides from it.
//
// A host spec leaving the daemon follows the config_get rule: a literal
// password (or key passphrase, or elevate password) comes back as "" with
// "<key>_set": true, a env:/file: reference as written.

import (
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// tempHostArgs are the arguments of the temp_host_* ops (Request.Args).
type tempHostArgs struct {
	Alias       string          `json:"alias"`
	Host        json.RawMessage `json:"host"`
	Passphrase  string          `json:"password"`
	Fingerprint string          `json:"fingerprint"`
}

// handleTempHostOp answers temp_host_save, temp_host_get, temp_host_forget,
// temp_host_set_password and temp_host_trust. The capability gate has already
// run on the mux path (opcap: session, human-only).
func (s *Server) handleTempHostOp(req proto.Request) proto.Response {
	var a tempHostArgs
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, req.Op+": the arguments are not a JSON object", req.Host)
		}
	}
	a.Alias = strings.TrimSpace(a.Alias)

	switch req.Op {
	case proto.OpTempHostSave:
		if a.Alias == "" {
			return fail(proto.ErrUsage, "temp_host_save needs alias (the name the human typed)", req.Host)
		}
		if len(a.Host) == 0 || strings.TrimSpace(string(a.Host)) == "null" {
			return fail(proto.ErrUsage, "temp_host_save needs host (the connection spec)", req.Host)
		}
		var h config.Host
		if err := json.Unmarshal(a.Host, &h); err != nil {
			return fail(proto.ErrUsage, "temp_host_save: host is not a connection spec: "+err.Error(), req.Host)
		}
		name, err := s.RegisterTempHost(a.Alias, &h)
		if err != nil {
			return fail(proto.ErrConfig, err.Error(), req.Host)
		}
		return tempHostResp(req, name, s.tempHost(name), "")

	case proto.OpTempHostGet:
		if a.Alias == "" {
			return fail(proto.ErrUsage, "temp_host_get needs alias", req.Host)
		}
		if h := s.tempHost(a.Alias); h != nil {
			return tempHostResp(req, a.Alias, h, "")
		}
		// A missing temporary connection is an answer, not an error: the
		// window asks to know whether the name is taken before saving a
		// catalogue host under it.
		data := map[string]any{"alias": a.Alias, "exists": false, "host": nil}
		raw, _ := json.Marshal(data)
		return proto.Response{OK: true, Host: req.Host, Data: raw}

	case proto.OpTempHostForget:
		if a.Alias == "" {
			return fail(proto.ErrUsage, "temp_host_forget needs alias", req.Host)
		}
		// Forgetting is idempotent: a connection already gone is the state
		// the caller asked for.
		s.ForgetTempHost(a.Alias)
		return proto.Response{OK: true, Host: req.Host}

	case proto.OpTempHostSetPassword:
		if a.Alias == "" {
			return fail(proto.ErrUsage, "temp_host_set_password needs alias", req.Host)
		}
		if a.Passphrase == "" {
			return fail(proto.ErrUsage, "temp_host_set_password needs password", req.Host)
		}
		h, err := s.SetTempHostPassword(a.Alias, a.Passphrase)
		if err != nil {
			return fail(proto.ErrUnknownHost, err.Error(), req.Host)
		}
		return tempHostResp(req, a.Alias, h, "")

	case proto.OpTempHostTrust:
		if a.Alias == "" || strings.TrimSpace(a.Fingerprint) == "" {
			return fail(proto.ErrUsage, "temp_host_trust needs alias and fingerprint", req.Host)
		}
		if err := s.TrustTempHostKey(a.Alias, strings.TrimSpace(a.Fingerprint)); err != nil {
			return fail(proto.ErrUnknownHost, err.Error(), req.Host)
		}
		return tempHostResp(req, a.Alias, s.tempHost(a.Alias), "")
	}
	return fail(proto.ErrUnsupported, "unknown temp_host op", req.Host)
}

// tempHostResp renders one temporary host as the answer of a temp_host_*
// op: the alias the record lives under and the sanitized spec.
func tempHostResp(req proto.Request, alias string, h *config.Host, _ string) proto.Response {
	if h == nil {
		return fail(proto.ErrUnknownHost, "temporary connection "+alias+" is not registered", req.Host)
	}
	view, err := sanitizedHost(alias, h)
	if err != nil {
		return fail(proto.ErrInternal, "temp_host: "+err.Error(), req.Host)
	}
	raw, err := json.Marshal(map[string]any{"alias": alias, "exists": true, "host": view})
	if err != nil {
		return fail(proto.ErrInternal, "temp_host: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: raw}
}
