// Package facts turns one round trip to a remote host into a stable snapshot
// of operational facts: OS, sshd version/effective configuration/config test,
// package versions, reboot state, accounts, authorized keys, audit services,
// listening sockets and firewall rules. The CLI sends CollectCommand over an
// ordinary proto.OpExec and hands the output to Parse, then caches the result
// under ~/.hufu-ssh/facts/<host>.json.
//
// It has no SSH dependency and no dependency on internal/health: the health
// sampler owns the "## hufu:" markers and periodic state; facts owns
// "## hufu-facts:" and a one-shot snapshot (plan-3 §3.4).
package facts

import "time"

// SchemaVersion is bumped whenever the Facts JSON shape changes in a way a
// check pack or a cached file could notice.
//
// 2: users.empty_password and users.sudo_nopasswd are always
// written when the collector could read the file (an empty array, so a clean
// host gets a PASS), and left absent when it could not (a SKIP); packages is
// always written when the pkg block answered, so an uninstalled package is a
// FAIL instead of an empty snapshot. (#17 D-7, D-13)
//
// 3: net.unfirewalled and net.ssh_unfirewalled are derived by the parser from
// the listen and firewall blocks (issue #41). A snapshot cached before this
// has no such arrays, so the net-firewall checks stay SKIP rather than pass.
//
// 4: installed lists every package the host's package manager reported and
// cve.vulnerable is derived from it against the built-in/imported CVE list
// (issue #43 phase 3). A snapshot cached before this has neither field, so
// cve.open-vulnerabilities stays SKIP rather than pass.
const SchemaVersion = 4

// Facts is one parsed snapshot. Every top-level field is present on every
// distribution; differences land in Unsupported with a reason instead.
type Facts struct {
	SchemaVersion int       `json:"schema_version"`
	CollectedAt   time.Time `json:"collected_at"`
	Host          string    `json:"host,omitempty"`

	OS       OSFact    `json:"os"`
	SSHd     SSHdFact  `json:"sshd"`
	Packages []Package `json:"packages"`
	// Installed is every package the host's package manager listed, from the
	// installed block (dpkg-query or rpm -qa). nil when the host could not
	// report it: no package manager, an unreadable database or a list cut at
	// the capture limit. The CVE derivation stays undecided then instead of
	// guessing (issue #43 phase 3).
	Installed   []Package  `json:"installed,omitempty"`
	Reboot      RebootFact `json:"reboot"`
	Users       UsersFact  `json:"users"`
	Keys        []KeyFact  `json:"keys,omitempty"`
	Audit       AuditFact  `json:"audit"`
	Net         NetFact    `json:"net"`
	CVE         CVEFact    `json:"cve"`
	Unsupported []string   `json:"unsupported,omitempty"`
}

// OSFact is what /etc/os-release and uname said.
type OSFact struct {
	ID        string `json:"id,omitempty"`
	VersionID string `json:"version_id,omitempty"`
	Kernel    string `json:"kernel,omitempty"`
	Arch      string `json:"arch,omitempty"`
}

// SSHdFact is the sshd view: the binary version, `sshd -T` (minus hostkey and
// listenaddress) as a lower-cased key/value map, the file permissions and the
// exit status of `sshd -t`.
type SSHdFact struct {
	Version   string            `json:"version,omitempty"`
	Effective map[string]string `json:"effective,omitempty"`
	Files     []FileFact        `json:"files,omitempty"`
	// ConfigTestRC is `sshd -t`'s exit status; -1 means the host did not
	// report one.
	ConfigTestRC int `json:"config_test_rc"`
}

// FileFact is one stat line: octal mode, owner and path.
type FileFact struct {
	Path  string `json:"path"`
	Mode  string `json:"mode,omitempty"`
	Owner string `json:"owner,omitempty"`
}

// Package is one queried package and the version the host reported. Installed
// reuses it for the full package list (one entry per installed package).
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// RebootFact answers "would a reboot be needed to finish pending updates".
type RebootFact struct {
	Required bool `json:"required"`
	// Marker is true when /var/run/reboot-required exists.
	Marker bool `json:"marker,omitempty"`
	// NeedsRestartingRC is `needs-restarting -r`'s exit status; -1 when the
	// command was not available.
	NeedsRestartingRC int `json:"needs_restarting_rc"`
}

// UsersFact is the two account checks a compliance pack asks about.
//
// Neither array is omitempty: the pack checks `<path>.count == 0`, and a
// missing array can only ever resolve to SKIP, so a clean host would never
// reach PASS. When the collector read the file the array is present (possibly
// empty); when it could not, the array stays null (SKIP, never a false PASS).
// (issue #17 D-7)
type UsersFact struct {
	EmptyPassword []string `json:"empty_password"`
	SudoNopasswd  []string `json:"sudo_nopasswd"`
}

// KeyFact is one authorized_keys entry (path, key type, comment).
type KeyFact struct {
	Path    string `json:"path"`
	Type    string `json:"type,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// AuditFact is the audit/NTP subsystem state.
type AuditFact struct {
	Services        map[string]string `json:"services,omitempty"`
	NTPSynchronized *bool             `json:"ntp_synchronized,omitempty"`
}

// NetFact is what is listening and which firewall answered.
//
// Unfirewalled and SSHUnfirewalled are derived in Go from the two blocks by
// the parser (netderive.go), not printed by the collector. Neither is
// omitempty, the same rule UsersFact follows: when the parser could
// cross-check the host the array is present (possibly empty, so a compliant
// host reaches PASS on `.count == 0`); when it could not, the array stays
// null and the check is SKIP -- never a false PASS.
type NetFact struct {
	Listening []string `json:"listening,omitempty"`
	Firewall  []string `json:"firewall,omitempty"`
	// Unfirewalled is every TCP port listening on a non-loopback address
	// that no firewall rule allows, as "22/tcp".
	Unfirewalled []string `json:"unfirewalled"`
	// SSHUnfirewalled is every port sshd is configured to use that no
	// firewall rule allows, as "22/tcp".
	SSHUnfirewalled []string `json:"ssh_unfirewalled"`
}
