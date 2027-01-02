package wire

import "strings"

// LegacyAllowed reports whether a transport may serve the legacy path at all.
//
// The rule, written out because two packages have to agree on it: when
// PathFor returns (PathLegacy, 1), the server may accept the connection ONLY
// on a local IPC transport — the unix socket (`unix`) or the Windows named
// pipe (`pipe`), whose permissions (0700/0600 and the pipe SDDL) are the
// authentication. A network connection must begin with a hello frame; if none
// arrives within three seconds the server closes it, and the legacy path is
// never served over the network. The accept loop is the one that enforces
// this; call this predicate there so the two sides cannot drift apart.
//
// network is the transport name as internal/ipc spells it (`unix`, `pipe`);
// anything else — `tls`, `tcp`, an empty string — is a network transport and
// does not allow the legacy path.
func LegacyAllowed(network string) bool {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case `unix`, `pipe`:
		return true
	default:
		return false
	}
}
