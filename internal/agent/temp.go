package agent

import (
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// A temporary connection is a host the window dials without saving it. The
// daemon keeps the record in its own memory; these three calls are the whole
// surface the window needs: name it, forget it, pin its host key.

// RegisterTempHost records an unsaved host under alias (user@host:port) and
// returns the name it ended up with — the same one, or a suffixed one when the
// catalogue already uses it. The host is prepared, so it carries the defaults a
// saved host would.
func (a *Agent) RegisterTempHost(alias string, h *config.Host) (string, error) {
	return a.srv.RegisterTempHost(alias, h)
}

// ForgetTempHost drops a temporary connection once no tab uses it.
func (a *Agent) ForgetTempHost(alias string) {
	a.srv.ForgetTempHost(alias)
}

// TrustTempHostKey pins a fingerprint on a temporary connection, in memory
// only: nothing is written to the vault or to known_hosts.
func (a *Agent) TrustTempHostKey(alias, fingerprint string) error {
	return a.srv.TrustTempHostKey(alias, fingerprint)
}

// TempHostSpec is the temporary record behind an alias, or nil. The window
// keeps its own copy for display; this is the daemon's, which is the one that
// dials — they are replaced, never mutated, so reading it is safe.
func (a *Agent) TempHostSpec(alias string) *config.Host {
	return a.srv.TempHostSpec(alias)
}

// SetTempHostPassword gives a temporary connection a password to authenticate
// with. It stays in the daemon's memory; the returned record is the one the
// window should hold from then on.
func (a *Agent) SetTempHostPassword(alias, pw string) (*config.Host, error) {
	return a.srv.SetTempHostPassword(alias, pw)
}
