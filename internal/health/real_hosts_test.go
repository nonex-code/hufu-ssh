package health

import (
	"strings"
	"testing"
	"time"
)

// The fixtures below are the blocks the WSL acceptance run recorded (issue #17,
// report §B.3 and §B.1): real bytes from an openEuler 24.03 host and from a
// debian 12 container. They pin the three parser defects the run turned up.

// wslHostOutput is the wslhost round: drvfs mounts with a junk inode row,
// docker overlay2 merged directories, and a services block whose stray
// "unknown" line came from `|| echo unknown` running after `is-active` exited 3.
const wslHostOutput = `## hufu:os
Linux
## hufu:df
Filesystem     1024-blocks      Used Available Capacity Mounted on
none               4032812         0   4032812       0% /usr/lib/modules/6.18.40.1-microsoft-standard-WSL2
drivers          394572764 241923320 152649444      62% /usr/lib/wsl/drivers
/dev/sdd        1055762868  13780052 988279344       2% /
none               4032812         0   4032812       0% /usr/lib/wsl/lib
rootfs             4028380      3352   4025028       1% /init
C:\              394572764 241923320 152649444      62% /mnt/c
E:\                 622588    535716     86872      87% /mnt/e
overlay         1055762868  13780052 988279344       2% /var/lib/docker/overlay2/3d7af97892050841fb66bcc1a1cbef5b70b737b465c868bf27f4f74aad630793/merged
overlay         1055762868  13780052 988279344       2% /var/lib/docker/overlay2/00f31f5a6cc7e0bf070e1a5f577130947df577500558170b87b2f071ff9f35eb/merged
overlay         1055762868  13780052 988279344       2% /var/lib/docker/overlay2/70d592efd83c8446a41aee9e6dc6b460da5697fe43818704eac9fd2c8e05c8d8/merged
overlay         1055762868  13780052 988279344       2% /var/lib/docker/overlay2/a454bd8073357f43bc34fd2d672b908d720243834d90143ff7515ee2aead4892/merged
## hufu:dfi
Filesystem       Inodes   IUsed    IFree IUse% Mounted on
none            1008203       5  1008198    1% /usr/lib/modules/6.18.40.1-microsoft-standard-WSL2
drivers             999 -999001  1000000     - /usr/lib/wsl/drivers
/dev/sdd       67108864  400518 66708346    1% /
none            1008203       7  1008196    1% /usr/lib/wsl/lib
rootfs          1007095      12  1007083    1% /init
C:\                 999 -999001  1000000     - /mnt/c
E:\                 999 -999001  1000000     - /mnt/e
overlay        67108864  400518 66708346    1% /var/lib/docker/overlay2/3d7af97892050841fb66bcc1a1cbef5b70b737b465c868bf27f4f74aad630793/merged
overlay        67108864  400518 66708346    1% /var/lib/docker/overlay2/00f31f5a6cc7e0bf070e1a5f577130947df577500558170b87b2f071ff9f35eb/merged
overlay        67108864  400518 66708346    1% /var/lib/docker/overlay2/70d592efd83c8446a41aee9e6dc6b460da5697fe43818704eac9fd2c8e05c8d8/merged
overlay        67108864  400518 66708346    1% /var/lib/docker/overlay2/a454bd8073357f43bc34fd2d672b908d720243834d90143ff7515ee2aead4892/merged
## hufu:services
sshd=active
ssh=inactive
## hufu:users
1
## hufu:end
`

// containerOutput is the t-debian/t-ubuntu round: the docker bind mount of
// /etc/hosts shows up as a second disk, and /proc/net/tcp holds nothing but its
// two header lines while ss is not installed.
const containerOutput = `## hufu:os
Linux
## hufu:df
Filesystem     1024-blocks     Used Available Capacity Mounted on
overlay         1055762868 13780016 988279380       2% /
/dev/sdd        1055762868 13780016 988279380       2% /etc/hosts
## hufu:dfi
Filesystem       Inodes  IUsed    IFree IUse% Mounted on
overlay        67108864 400517 66708347    1% /
/dev/sdd       67108864 400517 66708347    1% /etc/hosts
## hufu:services
sshd=unknown
ssh=unknown
## hufu:tcp
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
## hufu:users
0
## hufu:end
`

func diskByMount(t *testing.T, s Sample, mount string) Disk {
	t.Helper()
	for _, d := range s.Disks {
		if d.Mount == mount {
			return d
		}
	}
	t.Fatalf("mount %q missing from disks %+v", mount, s.Disks)
	return Disk{}
}

// D-3: df -iP on a drvfs/9p mount prints `999 -999001 1000000 -`. The mount
// keeps its byte counters and reports no inode data, never a negative count.
func TestParseDFIDropsJunkInodeRows(t *testing.T) {
	s := Parse(wslHostOutput, time.Unix(1700000000, 0)).Sample
	for _, d := range s.Disks {
		if d.Inodes < 0 || d.InodesUsed < 0 || d.InodePct < 0 {
			t.Fatalf("negative inode numbers survived: %+v", d)
		}
	}
	for _, mount := range []string{"/mnt/c", "/mnt/e", "/usr/lib/wsl/drivers"} {
		d := diskByMount(t, s, mount)
		if d.Inodes != 0 || d.InodesUsed != 0 || d.InodePct != 0 {
			t.Fatalf("%s must report no inode data: %+v", mount, d)
		}
		if d.Pct == 0 || d.TotalKB == 0 {
			t.Fatalf("%s lost its byte counters: %+v", mount, d)
		}
	}
	// The real filesystem next to them still answers: 400518/67108864 = 0.6%.
	root := diskByMount(t, s, "/")
	if root.Inodes != 67108864 || root.InodesUsed != 400518 || root.InodePct != 0.6 {
		t.Fatalf("root inodes = %+v", root)
	}
	if s.InodePct != 0.6 {
		t.Fatalf("busiest inode pct = %v, want 0.6", s.InodePct)
	}
}

// D-8: docker's overlay2 merged directories repeat the host numbers and the
// single-file bind mounts are not disks.
func TestParseSkipsDockerMounts(t *testing.T) {
	host := Parse(wslHostOutput, time.Unix(1700000000, 0)).Sample
	mounts := map[string]bool{}
	for _, d := range host.Disks {
		if strings.HasPrefix(d.Mount, "/var/lib/docker/") {
			t.Fatalf("overlay2 merged directory kept as a disk: %+v", d)
		}
		mounts[d.Mount] = true
	}
	// The real filesystems of that host all stay, including the WSL mounts.
	for _, want := range []string{"/", "/init", "/mnt/c", "/mnt/e", "/usr/lib/wsl/drivers"} {
		if !mounts[want] {
			t.Fatalf("real mount %q dropped: %+v", want, host.Disks)
		}
	}
	if host.DiskPct != 86 {
		t.Fatalf("busiest disk = %v, want 86 (/mnt/e)", host.DiskPct)
	}

	box := Parse(containerOutput, time.Unix(1700000000, 0)).Sample
	if len(box.Disks) != 1 || box.Disks[0].Mount != "/" {
		t.Fatalf("container disks = %+v, want only /", box.Disks)
	}
	if box.DiskPct != 1.3 {
		t.Fatalf("container disk pct = %v", box.DiskPct)
	}
	// A mount that only looks like docker's data root is still a disk.
	if skipMount("/dev/sdb1", "/var/lib/docker") {
		t.Fatal("/var/lib/docker itself may be a real mount")
	}
	if !skipMount("overlay", "/var/lib/docker/overlay2/abc/merged") {
		t.Fatal("overlay2 merged directory must be skipped")
	}
}

// D-4: /proc/net/tcp answered with a header and no rows. That is zero
// connections, not "this host cannot be sampled".
func TestParseTCPHeaderOnlyIsZeroNotUnsupported(t *testing.T) {
	res := Parse(containerOutput, time.Unix(1700000000, 0))
	s := res.Sample
	if s.TCP == nil {
		t.Fatalf("tcp block must be a zero count, not nil (unsupported=%v)", s.Unsupported)
	}
	if *s.TCP != (TCPCounts{}) {
		t.Fatalf("tcp = %+v, want zero", *s.TCP)
	}
	if !s.Supports("tcp") {
		t.Fatalf("tcp must not be listed as unsupported: %v", s.Unsupported)
	}
	// An empty block (no ss, unreadable /proc) is still unsupported, and so is
	// a tcp block that carries neither rows nor a header.
	if c, ok := parseTCP(nil); ok {
		t.Fatalf("empty block must stay unsupported: %+v", c)
	}
	if c, ok := parseTCP([]string{"  sl  local_address rem_address   st"}); !ok || c != (TCPCounts{}) {
		t.Fatalf("header-only block = %+v ok=%v, want zero/true", c, ok)
	}
}

// D-6: the services block must not grow a line that is not a name=state pair.
// #21: the status must come from a probe that can tell "no such unit" from a
// real inactive, so a name the host does not ship reports unknown.
func TestCollectCommandServicesLineNoStrayUnknown(t *testing.T) {
	if !strings.Contains(CollectCommand, `load=$(systemctl show -p LoadState "$u" 2>/dev/null)`) {
		t.Fatal("the collector must ask systemd for LoadState before trusting is-active (issue #21)")
	}
	if strings.Contains(CollectCommand, `st=$(systemctl is-active "$s"`) {
		t.Fatal("a bare is-active reports \"inactive\" for a unit that does not exist")
	}
	if !strings.Contains(CollectCommand, `st=$(systemctl is-active "$u" 2>/dev/null)`) {
		t.Fatal("the collector must capture is-active's status instead of chaining a second echo")
	}
	if strings.Contains(CollectCommand, "|| echo unknown") {
		t.Fatal("`|| echo unknown` fires on exit 3 (inactive) and prints a stray unknown line")
	}
	if !strings.Contains(CollectCommand, `printf '%s=%s\n' "$u" "${st:-unknown}"`) {
		t.Fatal("an empty status must still be reported as unknown")
	}
	if !strings.Contains(CollectCommand, `printf '%s=unknown\n' "$s"`) {
		t.Fatal("a unit the host does not have must report unknown")
	}
	// Whatever the collector prints, a line without '=' is dropped rather than
	// turned into a service (that is what hid the stray line).
	for _, svc := range parseServices([]string{"sshd=active", "ssh=inactive", "unknown"}) {
		if svc.Name == "unknown" {
			t.Fatalf("stray line became a service: %+v", svc)
		}
	}
	s := Parse(wslHostOutput, time.Unix(1700000000, 0)).Sample
	if st, ok := s.ServiceState("sshd"); !ok || st != "active" {
		t.Fatalf("sshd = %q ok=%v", st, ok)
	}
	if st, ok := s.ServiceState("ssh"); !ok || st != "inactive" {
		t.Fatalf("ssh = %q ok=%v", st, ok)
	}
	if len(s.Services) != 2 {
		t.Fatalf("services = %+v", s.Services)
	}
}
