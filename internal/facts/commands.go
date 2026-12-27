package facts

import "strings"

// Marker prefixes every section header the collection script prints. It is
// deliberately different from internal/health's section prefix (health uses
// the short plain form with no "-facts"): both collectors can run on the same
// host and neither parser may ever read the other's output (plan-3 §3.4).
const Marker = "## hufu-facts:"

// Options selects the package names the collection script asks about. Every
// name is single-quoted before it reaches the shell, so a name can never
// inject a second command (the same rule internal/health/commands.go follows).
type Options struct {
	Packages []string
}

// defaultPackages is what a baseline host is asked about when the caller did
// not name any package.
var defaultPackages = []string{"openssh-server"}

// CollectCommand is the one round trip the facts collector sends. Every
// section starts with a marker line, so the parser never has to guess a
// locale or a format beyond the block it asked for. Key=value lines are used
// wherever a value could be empty, because blank lines are dropped by the
// section splitter.
//
// The script never uses sudo: reading /etc/shadow is a privilege question the
// daemon owns (proto.Request.Elevate), so an unreadable file is reported as
// UNSUPPORTED and skipped instead of guessed.
//
// That readability report is what makes the two account checks decidable
// (issue #17 D-7): the users block prints UNSUPPORTED: only when /etc/shadow or
// /etc/sudoers cannot be read, so the parser can tell "read and found nothing"
// (an empty array -> PASS) from "could not read" (no array -> SKIP).
//
// Two blocks report their own limits (issue #17 D-12/D-13): sshd -V is only
// asked when the binary exists (OpenSSH prints the banner to stderr, so stderr
// is captured, but a shell's "command not found" must never become
// sshd.version), and the pkg block says `not-installed` / `unknown` instead of
// a bare version-less line, so an uninstalled package cannot pass
// pkg.openssh-server-installed.
//
// The installed block (issue #43 phase 3) lists every installed package for the
// CVE baseline: `dpkg-query -W` on Debian/Ubuntu, `rpm -qa` on the RHEL family,
// whichever exists, still without sudo and still read-only. rpm prints one
// "<name> <version>" line per package; dpkg-query is asked for the three status
// words too ("<selection> <flag> <status> <name> <version>"), because `-W`
// also lists a package that was removed but kept its configuration files
// ("deinstall ok config-files") with its old version -- reporting that as
// installed would invent a hit for a CVE the host already got rid of. Both
// shapes are parsed in Go (parseInstalled), so the script needs no distribution
// switch. The list is capped at 2000 lines; a list that reaches the cap may
// have lost the package a CVE names, so the parser derives nothing from it.
// An empty block (no package manager, unreadable database) is not an empty
// host: it leaves the field nil and the CVE check SKIP.
const CollectCommand = `printf '## hufu-facts:os\n'; . /etc/os-release 2>/dev/null; printf 'id=%s\n' "$ID"; printf 'version_id=%s\n' "$VERSION_ID"; printf 'kernel=%s\n' "$(uname -r 2>/dev/null)"; printf 'arch=%s\n' "$(uname -m 2>/dev/null)"
printf '## hufu-facts:sshd-ver\n'; command -v sshd >/dev/null 2>&1 && sshd -V 2>&1 | head -1
printf '## hufu-facts:sshd-conf\n'; sshd -T 2>/dev/null | grep -Ev '^(hostkey|listenaddress)'
printf '## hufu-facts:sshd-files\n'; stat -c '%a %U %n' /etc/ssh/sshd_config /etc/ssh/sshd_config.d/* 2>/dev/null; sshd -t >/dev/null 2>&1; echo "rc=$?"
printf '## hufu-facts:pkg\n'; for p in 'openssh-server'; do v=$(rpm -q --qf '%{VERSION}-%{RELEASE}\n' "$p" 2>/dev/null) && [ -n "$v" ] || v=$(dpkg-query -W -f='${Version}\n' "$p" 2>/dev/null) || v=; if [ -n "$v" ]; then printf '%s %s\n' "$p" "$v"; elif command -v rpm >/dev/null 2>&1 || command -v dpkg-query >/dev/null 2>&1; then printf '%s not-installed\n' "$p"; else printf '%s unknown\n' "$p"; fi; done
printf '## hufu-facts:installed\n'; if command -v dpkg-query >/dev/null 2>&1; then dpkg-query -W -f='${Status} ${Package} ${Version}\n' 2>/dev/null | head -2000; elif command -v rpm >/dev/null 2>&1; then rpm -qa --qf '%{NAME} %{VERSION}-%{RELEASE}\n' 2>/dev/null | head -2000; fi
printf '## hufu-facts:reboot\n'; ls /var/run/reboot-required 2>/dev/null; (needs-restarting -r >/dev/null 2>&1; echo "rc=$?"); true
printf '## hufu-facts:users\n'; if [ -r /etc/shadow ]; then awk -F: '$2==""{print "empty:"$1}' /etc/shadow 2>/dev/null | head -20; else echo 'UNSUPPORTED: /etc/shadow is not readable'; fi; if [ -r /etc/sudoers ]; then grep -hE '^[^#].*NOPASSWD' /etc/sudoers /etc/sudoers.d/* 2>/dev/null | head -20; else echo 'UNSUPPORTED: /etc/sudoers is not readable'; fi
printf '## hufu-facts:keys\n'; for f in /root/.ssh/authorized_keys /home/*/.ssh/authorized_keys; do [ -f "$f" ] || continue; awk -v F="$f" 'NF>=2 && $1 !~ /^#/ {print F" "$1" "$2}' "$f"; done | head -50
printf '## hufu-facts:audit\n'; for s in auditd rsyslog systemd-journald; do st=unknown; load=$(systemctl show -p LoadState "$s" 2>/dev/null); load=${load#LoadState=}; case "$load" in ""|not-found) ;; *) st=$(systemctl is-active "$s" 2>/dev/null); [ -n "$st" ] || st=unknown ;; esac; printf '%s=%s\n' "$s" "$st"; done; timedatectl show -p NTPSynchronized 2>/dev/null
printf '## hufu-facts:listen\n'; ss -lntup 2>/dev/null | head -50
printf '## hufu-facts:firewall\n'; (nft list ruleset 2>/dev/null || iptables -S 2>/dev/null || firewall-cmd --list-all 2>/dev/null) | head -50
printf '## hufu-facts:end\n'
`

// CollectCommandFor returns the collection script asking about the caller's
// packages instead of the default openssh-server. Package names are
// single-quoted, so a name cannot inject a second command.
func CollectCommandFor(opts Options) string {
	names := make([]string, 0, len(opts.Packages))
	for _, p := range opts.Packages {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		names = append(names, "'"+strings.ReplaceAll(p, "'", `'\''`)+"'")
	}
	if len(names) == 0 {
		return CollectCommand
	}
	return strings.Replace(CollectCommand, "for p in "+quoteAll(defaultPackages)+"; do", "for p in "+strings.Join(names, " ")+"; do", 1)
}

func quoteAll(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, "'"+strings.ReplaceAll(n, "'", `'\''`)+"'")
	}
	return strings.Join(out, " ")
}
