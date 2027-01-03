package daemon

// vault_passwd: change the vault's master passphrase through the daemon that
// holds the vault (the `serve` form: OwnVault + VaultPath + VaultKey). The
// window used to call agent.ChangePassword in-process; now that the window is
// a mux client the same action is an op.
//
// Capability: admin, human-only (the capability gate checked). Neither the old
// nor the new passphrase is ever logged, audited, echoed in an error or kept
// anywhere but in memory: they arrive in Request.Args, which the audit row
// never records (auditFromRequest reads only op/host/command/local/remote/tool/
// session), and the response body is just {ok:true}.
//
// No approval gate: the human asking for the change is the one who typed the
// old passphrase, the same way unlock is not gated.

import (
	"encoding/json"
	"errors"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/vault"
)

// handleVaultPasswd answers vault_passwd: re-seal the vault under a new master
// passphrase. The old passphrase must open the vault AND match the key this
// daemon is holding (a daemon that opened the vault with another key could
// otherwise be told to re-seal it with a passphrase it never proved).
func (s *Server) handleVaultPasswd(req proto.Request) proto.Response {
	var body struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := json.Unmarshal(req.Args, &body); err != nil {
		return fail(proto.ErrUsage, "vault_passwd: the arguments are not a JSON object", req.Host)
	}
	if body.Old == "" || body.New == "" {
		return fail(proto.ErrUsage, "vault_passwd needs old and new (the current and the new master passphrase)", req.Host)
	}

	s.vaultSaveMu.Lock()
	defer s.vaultSaveMu.Unlock()
	s.vaultMu.Lock()
	key, path := s.vaultKey, s.vaultPath
	s.vaultMu.Unlock()
	if !s.ownsVault || path == "" || key == "" {
		return fail(proto.ErrUnsupported,
			"this daemon does not hold the vault itself (a window-started agent keeps the key in its own process); change the master passphrase from that window", req.Host)
	}
	if body.Old != key {
		return fail(proto.ErrAuth, "wrong current master passphrase", req.Host)
	}
	if err := vault.ChangePassword(path, body.Old, body.New); err != nil {
		code := proto.ErrConfig
		switch {
		case errors.Is(err, vault.ErrSamePassword):
			code = proto.ErrUsage
		case errors.Is(err, vault.ErrWrongPassword):
			code = proto.ErrAuth
		}
		return fail(code, err.Error(), req.Host)
	}
	s.vaultMu.Lock()
	s.vaultKey = body.New
	s.vaultMu.Unlock()
	s.serverLogEvent(logInfo, "daemon", "", "vault master passphrase changed")
	return proto.Response{OK: true, Host: req.Host}
}
