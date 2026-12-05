package health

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
  printf '## hufu:services\n'
  for s in sshd ssh; do printf '%s=%s\n' "$s" "$(systemctl is-active "$s" 2>/dev/null || echo unknown)"; done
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
