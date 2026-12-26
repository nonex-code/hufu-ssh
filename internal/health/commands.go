package health

import "strings"

// Marker is a comment the collection script carries, so tests (and anyone
// reading an audit trail) can tell a health sample from an ordinary command.
// It is a shell comment: harmless on every remote.
const Marker = "__hufu_health__"

// CollectCommand is the one round trip the sampler sends. It prints a marker
// line before each block, so the parser needs no locale or format guessing
// beyond the block it asked for. Linux gets /proc, Darwin gets sysctl/vm_stat;
// anything else gets the portable subset (df, who) and a clear unsupported
// status.
//
// The CPU block reads /proc/stat twice, 200ms apart: one sample is enough for
// a percentage, and 200ms is negligible at the 15s interval.
const CollectCommand = `# ` + Marker + `
os=$(uname -s 2>/dev/null)
printf '## hufu:os\n%s\n' "$os"
case "$os" in
Linux)
  printf '## hufu:uptime\n'; cat /proc/uptime 2>/dev/null
  printf '## hufu:load\n'; cat /proc/loadavg 2>/dev/null
  printf '## hufu:cores\n'; nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null
  printf '## hufu:cpu\n'; grep '^cpu ' /proc/stat 2>/dev/null
  sleep 0.2
  printf '## hufu:cpu2\n'; grep '^cpu ' /proc/stat 2>/dev/null
  printf '## hufu:meminfo\n'; cat /proc/meminfo 2>/dev/null
  printf '## hufu:df\n'; df -kP -x tmpfs -x devtmpfs 2>/dev/null
  printf '## hufu:dfi\n'; df -iP -x tmpfs -x devtmpfs 2>/dev/null
  # systemctl is-active prints "inactive" (exit 3) for a unit that does not
  # exist at all, which is how a healthy openEuler host reported "ssh is not
  # running" and a Debian host "sshd is not running" (issue #21). LoadState
  # tells "no such unit" (not-found) from a real inactive, so an absent unit
  # reports unknown instead. The "<name>.socket" unit is probed as well:
  # systemd socket activation runs the SSH daemon without <name>.service ever
  # being active. Without systemd (or without systemctl) both probes stay
  # empty and every name reports unknown, exactly as before.
  printf '## hufu:services\n'
  for s in sshd ssh; do
    found=0
    for u in "$s" "$s.socket"; do
      load=$(systemctl show -p LoadState "$u" 2>/dev/null)
      load=${load#LoadState=}
      case "$load" in ""|not-found) continue;; esac
      found=1
      st=$(systemctl is-active "$u" 2>/dev/null)
      printf '%s=%s\n' "$u" "${st:-unknown}"
    done
    [ "$found" = 1 ] || printf '%s=unknown\n' "$s"
  done
  printf '## hufu:netdev\n'
  for d in /sys/class/net/*; do
    [ -d "$d" ] || continue
    n=${d##*/}
    printf '%s %s %s %s %s %s %s\n' "$n" "$(cat "$d/statistics/rx_bytes" 2>/dev/null)" "$(cat "$d/statistics/tx_bytes" 2>/dev/null)" "$(cat "$d/statistics/rx_errors" 2>/dev/null)" "$(cat "$d/statistics/tx_errors" 2>/dev/null)" "$(cat "$d/statistics/rx_dropped" 2>/dev/null)" "$(cat "$d/statistics/tx_dropped" 2>/dev/null)"
  done
  printf '## hufu:tcp\n'
  ss -s 2>/dev/null
  cat /proc/net/tcp /proc/net/tcp6 2>/dev/null
  printf '## hufu:procs\n'
  ls -d /proc/[0-9]* 2>/dev/null | wc -l
  printf '## hufu:failedunits\n'
  if command -v systemctl >/dev/null 2>&1; then systemctl --failed --no-legend --no-pager 2>/dev/null | wc -l; else printf 'unsupported\n'; fi
  printf '## hufu:vmstat\n'
  grep '^oom_kill ' /proc/vmstat 2>/dev/null
  ;;
Darwin)
  printf '## hufu:uptime\n'; sysctl -n kern.boottime 2>/dev/null
  printf '## hufu:load\n'; sysctl -n vm.loadavg 2>/dev/null
  printf '## hufu:cores\n'; sysctl -n hw.ncpu 2>/dev/null
  printf '## hufu:cpu\n'; top -l 2 -n 0 -s 1 2>/dev/null | grep 'CPU usage' | tail -1
  printf '## hufu:meminfo\n'; sysctl -n hw.memsize 2>/dev/null; vm_stat 2>/dev/null
  printf '## hufu:swapinfo\n'; sysctl -n vm.swapusage 2>/dev/null
  printf '## hufu:df\n'; df -kP 2>/dev/null
  printf '## hufu:dfi\n'; df -iP 2>/dev/null
  ;;
*)
  printf '## hufu:uptime\n'; uptime 2>/dev/null
  printf '## hufu:df\n'; df -kP 2>/dev/null
  printf '## hufu:dfi\n'; df -iP 2>/dev/null
  ;;
esac
printf '## hufu:users\n'; who 2>/dev/null | wc -l
printf '## hufu:end\n'
`

// CollectCommandFor returns the Linux collection script with the user's
// critical services instead of the hard-coded sshd/ssh pair. Service names are
// single-quoted, so a name cannot inject a second command.
func CollectCommandFor(services []string) string {
	if len(services) == 0 {
		return CollectCommand
	}
	quoted := make([]string, 0, len(services))
	for _, svc := range services {
		svc = strings.TrimSpace(svc)
		if svc == "" {
			continue
		}
		quoted = append(quoted, "'"+strings.ReplaceAll(svc, "'", `'\''`)+"'")
	}
	if len(quoted) == 0 {
		return CollectCommand
	}
	return strings.Replace(CollectCommand, "for s in sshd ssh; do", "for s in "+strings.Join(quoted, " ")+"; do", 1)
}
