package facts

import (
	"strconv"
	"strings"
	"time"
)

// Parse turns the collector's output into a Facts snapshot. now stamps the
// snapshot; the parser itself never looks at the clock.
func Parse(out string, now time.Time) Facts {
	sections := splitSections(out)
	f := Facts{SchemaVersion: SchemaVersion, CollectedAt: now}

	parseOS(sections["os"], &f)
	parseSSHd(sections, &f)
	parsePackages(sections, &f)
	parseReboot(sections["reboot"], &f)
	parseUsers(sections, &f)
	parseKeys(sections["keys"], &f)
	parseAudit(sections["audit"], &f)
	parseNet(sections, &f)
	return f
}

// parseNet reads the two network blocks. Both are named in Unsupported when
// the host did not answer, the same way every other block is (issue #17
// D-11): an empty block is a gap to report, not an empty result.
func parseNet(sections map[string][]string, f *Facts) {
	lines, present := sections["listen"]
	switch {
	case len(lines) > 0:
		// ss prints its header whenever it answers, even with nothing
		// listening; the header is not a socket. (issue #17 D-5)
		if rows := dropSSHeader(lines); len(rows) > 0 {
			f.Net.Listening = rows
		}
	case present || len(sections) > 0:
		f.Unsupported = append(f.Unsupported, "net: `ss -lntup` returned nothing")
	}
	if lines := sections["firewall"]; len(lines) > 0 {
		f.Net.Firewall = append([]string(nil), lines...)
	} else if len(sections) > 0 {
		f.Unsupported = append(f.Unsupported, "net: neither nft, iptables nor firewall-cmd printed anything")
	}
	deriveNetPorts(f)
}

// dropSSHeader removes the `ss -lntup` header row. It is the first field of
// the row ("Netid ...") that identifies it, so a host whose ss adds columns
// still loses only the header.
func dropSSHeader(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "Netid" {
			continue
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// splitSections cuts the output at the "## hufu-facts:<name>" headers. It is
// an independent implementation of the same idea as internal/health's
// splitSections (which is unexported and belongs to issue #5): the prefix is
// different, so neither parser can read the other's blocks.
func splitSections(out string) map[string][]string {
	m := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, Marker) {
			cur = strings.TrimSpace(line[len(Marker):])
			if _, ok := m[cur]; !ok {
				m[cur] = nil
			}
			continue
		}
		if cur == "" || strings.TrimSpace(line) == "" {
			continue
		}
		m[cur] = append(m[cur], line)
	}
	return m
}

func parseOS(lines []string, f *Facts) {
	if len(lines) == 0 {
		f.Unsupported = append(f.Unsupported, "os: /etc/os-release did not answer")
		return
	}
	for _, line := range lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "id":
			// /etc/os-release says ID is lower case, but openEuler ships
			// `ID=openEuler` and check packs match this value against a
			// distribution pattern; normalising here keeps that pattern a
			// plain lower-case list. (issue #17 D-2)
			f.OS.ID = strings.ToLower(strings.TrimSpace(v))
		case "version_id":
			f.OS.VersionID = strings.TrimSpace(v)
		case "kernel":
			f.OS.Kernel = strings.TrimSpace(v)
		case "arch":
			f.OS.Arch = strings.TrimSpace(v)
		}
	}
}

func parseSSHd(sections map[string][]string, f *Facts) {
	if lines := sections["sshd-ver"]; len(lines) > 0 {
		for _, line := range lines {
			// `sshd -V` writes its banner to stderr, so the collector has
			// to capture stderr; on a host without sshd that stderr is the
			// shell's "command not found" message. Only a version banner
			// may become sshd.version. (issue #17 D-12)
			if strings.Contains(line, "OpenSSH_") {
				f.SSHd.Version = strings.TrimSpace(line)
				break
			}
		}
	}
	if lines := sections["sshd-conf"]; len(lines) > 0 {
		eff := map[string]string{}
		for _, line := range lines {
			key, val, _ := strings.Cut(strings.TrimSpace(line), " ")
			key = strings.ToLower(strings.TrimSpace(key))
			val = strings.TrimSpace(val)
			if key == "" {
				continue
			}
			if old, ok := eff[key]; ok && old != "" && val != "" {
				eff[key] = old + ", " + val
				continue
			}
			eff[key] = val
		}
		if len(eff) > 0 {
			f.SSHd.Effective = eff
		}
	}
	f.SSHd.ConfigTestRC = -1
	if lines := sections["sshd-files"]; len(lines) > 0 {
		for _, line := range lines {
			if rc, ok := strings.CutPrefix(strings.TrimSpace(line), "rc="); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(rc)); err == nil {
					f.SSHd.ConfigTestRC = n
				}
				continue
			}
			parts := strings.Fields(line)
			switch len(parts) {
			case 0:
				continue
			case 1:
				f.SSHd.Files = append(f.SSHd.Files, FileFact{Path: parts[0]})
			case 2:
				f.SSHd.Files = append(f.SSHd.Files, FileFact{Mode: parts[0], Path: parts[1]})
			default:
				rest := strings.Join(parts[2:], " ")
				f.SSHd.Files = append(f.SSHd.Files, FileFact{Mode: parts[0], Owner: parts[1], Path: rest})
			}
		}
	}
	if len(sections) > 0 {
		if f.SSHd.Version == "" {
			f.Unsupported = append(f.Unsupported, "sshd: `sshd -V` printed nothing (sshd not installed?)")
		} else if len(f.SSHd.Effective) == 0 {
			f.Unsupported = append(f.Unsupported, "sshd: `sshd -T` returned nothing (configuration unreadable?)")
		}
	}
}

// parsePackages reads the pkg block. A package that is not installed is not a
// package: the collector prints `<name> not-installed` (a package manager
// answered and does not know the package) or `<name> unknown` (no rpm and no
// dpkg-query on this host, so the name cannot be looked up at all), and neither
// line becomes a Package entry. Recording `{name, version:""}` made
// pkg.openssh-server-installed (`packages[?name=='openssh-server'].count == 1`)
// pass on a host without openssh-server. (issue #17 D-13)
//
// When the block did answer, Packages is written as an empty array, so
// `...count == 1` is a FAIL (the package really is not installed) instead of
// disappearing into a SKIP; when the block is absent the field stays null and
// the checks stay SKIP, the same rule the account checks follow.
func parsePackages(sections map[string][]string, f *Facts) {
	lines, present := sections["pkg"]
	if !present {
		return
	}
	f.Packages = []Package{}
	for _, line := range lines {
		name, ver, _ := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		ver = strings.TrimSpace(ver)
		switch ver {
		case "":
			f.Unsupported = append(f.Unsupported, "pkg: "+name+" version not reported (no rpm/dpkg-query?)")
			continue
		case "not-installed":
			f.Unsupported = append(f.Unsupported, "pkg: "+name+" is not installed")
			continue
		case "unknown":
			f.Unsupported = append(f.Unsupported, "pkg: "+name+" presence unknown (neither rpm nor dpkg-query on this host)")
			continue
		}
		f.Packages = append(f.Packages, Package{Name: name, Version: ver})
	}
}

func parseReboot(lines []string, f *Facts) {
	f.Reboot.NeedsRestartingRC = -1
	for _, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case t == "/var/run/reboot-required":
			f.Reboot.Marker = true
		case strings.HasPrefix(t, "rc="):
			if n, err := strconv.Atoi(strings.TrimPrefix(t, "rc=")); err == nil {
				f.Reboot.NeedsRestartingRC = n
			}
		}
	}
	// needs-restarting -r exits 1 when a reboot is needed; 127 means the
	// command is not installed and must not be read as "reboot needed".
	f.Reboot.Required = f.Reboot.Marker || f.Reboot.NeedsRestartingRC == 1
}

// parseUsers reads the users block. Both account checks a pack asks about
// (`users.empty_password.count == 0` and
// `users.sudo_nopasswd.count == 0`) are array lengths, so an array that is
// merely *missing* can only ever be SKIP -- a clean host would never get a
// PASS. The collector therefore reports readability: it prints UNSUPPORTED:
// when /etc/shadow or /etc/sudoers cannot be read, and says nothing when it
// read them and found nothing. An empty array is written when the file was
// read, and stays absent (SKIP) when it was not: an unreadable host never
// looks compliant. (issue #17 D-7)
func parseUsers(sections map[string][]string, f *Facts) {
	lines, present := sections["users"]
	if !present {
		return // no block at all: nothing was asked, so nothing is claimed
	}
	shadowRead, sudoRead := true, true
	var emptyPw, nopass []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if reason, ok := strings.CutPrefix(t, "UNSUPPORTED:"); ok {
			reason = strings.TrimSpace(reason)
			f.Unsupported = append(f.Unsupported, "users: "+reason)
			switch {
			case strings.Contains(reason, "/etc/shadow"):
				shadowRead = false
			case strings.Contains(reason, "sudoers"):
				sudoRead = false
			}
			continue
		}
		if name, ok := strings.CutPrefix(t, "empty:"); ok {
			emptyPw = append(emptyPw, strings.TrimSpace(name))
			continue
		}
		nopass = append(nopass, t)
	}
	if shadowRead {
		f.Users.EmptyPassword = append(make([]string, 0, len(emptyPw)), emptyPw...)
	}
	if sudoRead {
		f.Users.SudoNopasswd = append(make([]string, 0, len(nopass)), nopass...)
	}
}

func parseKeys(lines []string, f *Facts) {
	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		key := KeyFact{Path: parts[0], Type: parts[1]}
		if len(parts) > 2 {
			key.Comment = strings.Join(parts[2:], " ")
		}
		f.Keys = append(f.Keys, key)
	}
}

func parseAudit(lines []string, f *Facts) {
	var missing []string
	reported := 0
	for _, line := range lines {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "NTPSynchronized" {
			switch v {
			case "yes":
				b := true
				f.Audit.NTPSynchronized = &b
			case "no":
				b := false
				f.Audit.NTPSynchronized = &b
			}
			continue
		}
		if k == "" {
			continue
		}
		// Neither an empty state nor "unknown" is a service state:
		//   - empty: the host has no systemctl, or systemctl could not answer;
		//   - unknown: systemd answered that the host has no such unit
		//     (LoadState not-found), or there is no systemd at all.
		// `systemctl is-active` prints "inactive" (exit 3) for a unit that
		// does not exist, so trusting it made a host that never installed
		// auditd/rsyslog FAIL a check for a service it does not have
		// (issue #28, the same rule as the health collector's issue #21).
		// The entry is left out so a check on it is SKIP instead of FAIL.
		if v == "" || v == "unknown" {
			missing = append(missing, k)
			continue
		}
		if f.Audit.Services == nil {
			f.Audit.Services = map[string]string{}
		}
		f.Audit.Services[k] = v
		reported++
	}
	switch {
	case len(missing) == 0:
	case reported == 0:
		f.Unsupported = append(f.Unsupported, "audit: systemctl did not report a service state (no systemd on this host?)")
	default:
		f.Unsupported = append(f.Unsupported, "audit: no state for "+strings.Join(missing, ", ")+" (unit not installed, or systemctl cannot tell)")
	}
}
