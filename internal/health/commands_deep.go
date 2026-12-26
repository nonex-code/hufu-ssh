package health

// DeepCommand is the second, optional round trip of the monitor: the top
// processes by CPU and by memory, the raw /proc/diskstats counters (the Go
// side subtracts two rounds to get throughput) and the open file handle count.
//
// It is only sent when monitor.deep_interval is set; the marker line keeps it
// identifiable in an audit trail and the blocks use the same `## hufu:` prefix
// as the heartbeat script (block names deep:*), so the parser is shared.
const DeepCommand = `# ` + Marker + `
os=$(uname -s 2>/dev/null)
case "$os" in
Linux)
  printf '## hufu:deep:ps\n'
  ps -eo pid,comm,pcpu,pmem --sort=-pcpu 2>/dev/null | head -n 11 || ps -eo pid,comm,pcpu,pmem 2>/dev/null | sort -k3 -nr | head -n 11
  printf '## hufu:deep:mem\n'
  ps -eo pid,comm,pcpu,pmem --sort=-pmem 2>/dev/null | head -n 11 || ps -eo pid,comm,pcpu,pmem 2>/dev/null | sort -k4 -nr | head -n 11
  printf '## hufu:deep:diskstats\n'
  cat /proc/diskstats 2>/dev/null
  printf '## hufu:deep:file\n'
  cat /proc/sys/fs/file-nr 2>/dev/null
  ;;
*)
  printf '## hufu:deep:unsupported\n'
  printf '%s\n' "$os"
  ;;
esac
printf '## hufu:deep:end\n'
`
