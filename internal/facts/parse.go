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
	parsePackages(sections["pkg"], &f)
	parseReboot(sections["reboot"], &f)
	parseUsers(sections["users"], &f)
	parseKeys(sections["keys"], &f)
	parseAudit(sections["audit"], &f)
	if lines := sections["listen"]; len(lines) > 0 {
		f.Net.Listening = append([]string(nil), lines...)
	} else if len(sections) > 0 {
		f.Unsupported = append(f.Unsupported, "net: `ss -lntup` returned nothing")
	}
	if lines := sections["firewall"]; len(lines) > 0 {
		f.Net.Firewall = append([]string(nil), lines...)
	}
	return f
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
			f.OS.ID = strings.TrimSpace(v)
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
		f.SSHd.Version = strings.TrimSpace(lines[0])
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

func parsePackages(lines []string, f *Facts) {
	for _, line := range lines {
		name, ver, _ := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		ver = strings.TrimSpace(ver)
		if ver == "unknown" {
			ver = ""
			f.Unsupported = append(f.Unsupported, "pkg: "+name+" version not reported (no rpm/dpkg-query?)")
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

func parseUsers(lines []string, f *Facts) {
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if reason, ok := strings.CutPrefix(t, "UNSUPPORTED:"); ok {
			f.Unsupported = append(f.Unsupported, "users: "+strings.TrimSpace(reason))
			continue
		}
		if name, ok := strings.CutPrefix(t, "empty:"); ok {
			f.Users.EmptyPassword = append(f.Users.EmptyPassword, strings.TrimSpace(name))
			continue
		}
		f.Users.SudoNopasswd = append(f.Users.SudoNopasswd, t)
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
		if f.Audit.Services == nil {
			f.Audit.Services = map[string]string{}
		}
		f.Audit.Services[k] = v
	}
}
