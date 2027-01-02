package daemon

import "github.com/nonex-code/hufu-ssh/internal/serverauth"

// requiredCaps answers "what does this op need?" for a connection that is not
// the local IPC socket: which of the seven device capabilities
// (internal/serverauth) the caller's device must hold, and whether the op is
// human-only (refused to a machine device, kind mcp or ai).
//
// The shared table is internal/opcap (opcap.Required, landing in parallel);
// this local table has the same shape and covers the operations the mux path
// serves today. Switching over is one line:
//
//	var requiredCaps = opcap.Required
//
// Until then an op that is not listed is refused on the mux path (fail-closed)
// — the legacy local path still serves every op as before.
var requiredCaps = localRequiredCaps

func localRequiredCaps(op string) (caps []string, humanOnly bool, known bool) {
	switch op {
	case "server_info":
		return []string{string(serverauth.CapRead)}, false, true
	case "unlock", "vault_lock":
		return []string{string(serverauth.CapAdmin)}, true, true
	case "exec", "upload", "download":
		return []string{string(serverauth.CapExec)}, false, true
	case "hosts", "ping", "health", "monitor_history", "alerts_query", "facts_get":
		return []string{string(serverauth.CapRead)}, false, true
	default:
		return nil, false, false
	}
}

// deviceHasCap reports whether caps (the device's ledger entry, filtered by
// serverauth on the way in) contains need.
func deviceHasCap(caps []string, need string) bool {
	for _, c := range caps {
		if c == need {
			return true
		}
	}
	return false
}
