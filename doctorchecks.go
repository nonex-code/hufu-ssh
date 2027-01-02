package main

// W7-B: the health surface of "hufu-ssh server doctor" (#47/#76/#154/#390).
//
// The report is append-only: every key the doctor already wrote keeps its name
// and its type, and the new facts live in new keys (audit, log, webhook,
// vault_info, server_json, unit, checks). Doctor never unlocks the vault, so
// anything sealed inside it — the webhook target — is reported as unknown
// rather than guessed.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
)

// diagAudit is the state of the audit trail: whether it is there, whether the
// daemon could append to it right now, how big it is, when it last recorded
// anything and how many rotated archives sit beside it.
type diagAudit struct {
	Exists        bool   `json:"exists"`
	Writable      bool   `json:"writable"`
	Size          int64  `json:"size"`
	LastTS        string `json:"last_ts,omitempty"`
	Archives      int    `json:"archives"`
	RotateHours   int    `json:"rotate_hours"`
	RetentionDays int    `json:"retention_days"`
}

// diagLog is the operator log target. Path is "stderr" when HUFU_LOG_FILE is
// unset, and Writable is then null: there is no file to write.
type diagLog struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	Writable    *bool  `json:"writable"`
	Level       string `json:"level,omitempty"`
	MaxBytes    int64  `json:"max_bytes,omitempty"`
	RotateHours int    `json:"rotate_hours,omitempty"`
}

// diagVaultInfo is the vault file's permission check. It is a separate key
// because "vault" is already the path string. PermOK is null when the answer
// cannot be known: the file is missing, or the OS cannot express a mode
// (Windows).
type diagVaultInfo struct {
	Path   string `json:"path"`
	Mode   string `json:"mode,omitempty"`
	PermOK *bool  `json:"perm_ok"`
}

// diagServerJSON is server.json as the daemon would load it: the same call
// (servconf.LoadServer) decides trust, so doctor and serve cannot disagree.
type diagServerJSON struct {
	Exists  bool   `json:"exists"`
	PermOK  *bool  `json:"perm_ok"`
	Warning string `json:"warning,omitempty"`
}

// diagCheck is one line of the health summary. Exactly one of OK, Warn and
// Fail is true; Message says what was found in words.
type diagCheck struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Warn    bool   `json:"warn"`
	Fail    bool   `json:"fail"`
	Message string `json:"message"`
}

// collectHealth fills the W7-B sections of the report: audit trail, log file,
// vault and server.json permissions, the service unit, the webhook switch and
// the checks[] summary. It never unlocks the vault and never writes anything
// except the transient probe files pathWritable removes again.
func collectHealth(rep diagReport) diagReport {
	rep.Audit = auditState(rep.AuditLog)
	rep.Log = logState(rep.LogPath)
	rep.VaultInfo = vaultState(rep.Vault)
	rep.ServerJSON = serverJSONState(filepath.Dir(rep.Vault))
	rep.Unit = unitInstalled(runtime.GOOS, homeDir())
	rep.Webhook = webhookState()
	rep.Checks = buildChecks(rep)
	return rep
}

// webhookState is "on", "off" or "unknown". The notify block is sealed inside
// the vault (config.Notify) and doctor never unlocks it, so the switch cannot
// be read from disk: the answer is unknown, and doctor says so instead of
// guessing. The URL is never printed either way.
func webhookState() string { return "unknown" }

// auditState inspects the audit trail: existence, writability, size, the
// timestamp of the last record and the archives beside it.
func auditState(path string) diagAudit {
	rotateHours, retentionDays := daemon.AuditRotation()
	out := diagAudit{RotateHours: rotateHours, RetentionDays: retentionDays}
	if path == "" {
		return out
	}
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		out.Exists = true
		out.Size = fi.Size()
		out.LastTS = lastAuditTS(path)
	}
	out.Writable = pathWritable(path)
	dir := filepath.Dir(path)
	base := filepath.Base(path) + "."
	if entries, err := os.ReadDir(dir); err == nil {
		for _, de := range entries {
			if !de.IsDir() && strings.HasPrefix(de.Name(), base) {
				out.Archives++
			}
		}
	}
	return out
}

// lastAuditTS reads the timestamp of the newest record without loading a large
// trail into memory: only the tail of the file is read, and the last line that
// parses as JSON wins.
func lastAuditTS(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return ""
	}
	const tail = 4096
	off := fi.Size() - tail
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\r\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var rec struct {
			TS string `json:"ts"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.TS != "" {
			return rec.TS
		}
	}
	return ""
}

// pathWritable reports whether the daemon could append to path right now: an
// existing file is opened for appending, and a missing one is probed by
// creating and removing a file in the nearest directory that already exists
// (the daemon creates the rest with MkdirAll before its first append). A path
// that is a directory, or whose ancestor is a plain file, is not writable.
func pathWritable(path string) bool {
	if fi, err := os.Stat(path); err == nil {
		if fi.IsDir() {
			return false
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	}
	dir := filepath.Dir(path)
	for {
		f, err := os.CreateTemp(dir, ".hufu-doctor-probe-*")
		if err == nil {
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return true
		}
		if _, serr := os.Stat(dir); serr == nil {
			// The directory exists and still refused a new file.
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// logState describes the operator log target and the level and rotation in
// force, read from the same place the daemon reads them.
func logState(path string) diagLog {
	level, maxBytes, rotateHours, _ := daemon.LogSettings()
	out := diagLog{Level: level, MaxBytes: maxBytes, RotateHours: rotateHours}
	path = strings.TrimSpace(path)
	if path == "" || path == "stderr" {
		// Without HUFU_LOG_FILE the daemon logs to stderr: nothing to measure.
		out.Path = "stderr"
		return out
	}
	out.Path = path
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		out.Size = fi.Size()
	}
	w := pathWritable(path)
	out.Writable = &w
	return out
}

// vaultState checks the vault file and its mode. A missing vault is not an
// error: it is what a machine looks like before the first "hufu-ssh init".
func vaultState(path string) diagVaultInfo {
	out := diagVaultInfo{Path: path}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return out
	}
	out.Mode = formatMode(fi.Mode())
	out.PermOK = permStrict(fi.Mode(), runtime.GOOS)
	return out
}

// permStrict reports whether a secret file's mode is 0600. On Windows Go
// cannot express that (os.FileMode reports 0666 for any writable file), so the
// answer there is "cannot tell" (nil) rather than a made-up true or false.
func permStrict(mode os.FileMode, goos string) *bool {
	if goos == "windows" {
		return nil
	}
	ok := mode.Perm()&0o077 == 0 && mode.Perm()&0o400 != 0
	return &ok
}

// formatMode prints a file mode the way an operator thinks of it: 0600.
func formatMode(mode os.FileMode) string {
	const digits = "01234567"
	p := mode.Perm()
	b := []byte{'0', digits[(p>>6)&7], digits[(p>>3)&7], digits[p&7]}
	return string(b)
}

// serverJSONState reports server.json as serve would load it. The same
// servconf call decides trust, so doctor and the server cannot disagree about
// whether the device ledger is honoured.
func serverJSONState(dir string) diagServerJSON {
	out := diagServerJSON{}
	load, err := servconf.LoadServer(dir)
	if err != nil {
		out.Warning = err.Error()
		return out
	}
	out.Exists = load.Exists
	if load.Exists {
		ok := load.PermOK
		out.PermOK = &ok
		out.Warning = load.Warning
	}
	return out
}

// unitInstalled reports whether the service definition for "hufu-ssh serve" is
// on this machine. Each template in unitcmd.go names one install path, so the
// check is a stat of that path. Windows installs a scheduled task, which cannot
// be read from the filesystem: the answer there is "cannot tell" (nil).
func unitInstalled(goos, home string) *bool {
	var paths []string
	switch goos {
	case "linux":
		paths = []string{
			filepath.Join(home, ".config", "systemd", "user", "hufu-ssh.service"),
			"/etc/systemd/system/hufu-ssh.service",
		}
	case "darwin":
		paths = []string{
			filepath.Join(home, "Library", "LaunchAgents", "dev.hufu-ssh.serve.plist"),
		}
	default:
		return nil
	}
	if home == "" && goos == "darwin" {
		return nil
	}
	ok := false
	for _, p := range paths {
		if home == "" && strings.HasPrefix(p, string(os.PathSeparator)+".config") {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			ok = true
			break
		}
	}
	return &ok
}

// homeDir is the account's home directory, or "" when it cannot be found.
func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// buildChecks is the health summary: one entry per thing an operator has to
// look at, in a fixed order so two runs are comparable. Exactly one of ok,
// warn and fail is true on every entry.
func buildChecks(r diagReport) []diagCheck {
	var out []diagCheck
	add := func(id string, ok, warn, fail bool, msg string) {
		out = append(out, diagCheck{ID: id, OK: ok, Warn: warn, Fail: fail, Message: msg})
	}

	// The vault: missing is normal before the first init, a bad mode is not.
	switch {
	case r.VaultInfo.PermOK == nil && r.VaultInfo.Mode == "":
		add("vault", false, true, false, "no vault at "+r.Vault)
	case r.VaultInfo.PermOK == nil:
		add("vault", true, false, false, "vault "+r.Vault+" is mode "+r.VaultInfo.Mode+" (not verifiable on this platform)")
	case *r.VaultInfo.PermOK:
		add("vault", true, false, false, "vault "+r.Vault+" is mode "+r.VaultInfo.Mode)
	default:
		add("vault", false, false, true,
			"vault "+r.Vault+" is mode "+r.VaultInfo.Mode+": it must not be readable by other accounts (chmod 600)")
	}

	// The audit trail.
	switch {
	case r.AuditLog == "":
		add("audit", false, true, false, "no audit log path could be determined")
	case !r.Audit.Writable:
		add("audit", false, false, true, "audit trail "+r.AuditLog+" is not writable: actions would go unrecorded")
	case r.Audit.Exists:
		add("audit", true, false, false, "audit trail "+r.AuditLog+" is writable ("+
			itoa(r.Audit.Size)+" bytes, "+itoa(int64(r.Audit.Archives))+" archives)")
	default:
		add("audit", true, false, false, "audit trail "+r.AuditLog+" is created on the first append")
	}

	// The operator log.
	switch {
	case r.Log.Path == "stderr" || r.Log.Path == "":
		add("log", true, false, false, "log goes to stderr (set HUFU_LOG_FILE to keep a file)")
	case r.Log.Writable != nil && !*r.Log.Writable:
		add("log", false, false, true, "log file "+r.Log.Path+" is not writable")
	default:
		add("log", true, false, false, "log file "+r.Log.Path+" is writable")
	}

	// The daemon itself: not running is normal on a workstation, so it warns.
	switch {
	case r.Daemon == "running":
		add("daemon", true, false, false, "daemon answers on "+r.Endpoint+" ("+itoa(int64(r.Hosts))+" hosts)")
	case r.Error != "":
		add("daemon", false, false, true, "daemon call failed: "+r.Error)
	default:
		add("daemon", false, true, false, "no daemon answers on "+r.Endpoint)
	}

	// server.json: the device ledger and the remote-unlock switch. A mode that
	// could not be verified is a warning; a mode that is wrong is a failure,
	// because the ledger is then silently ignored.
	switch {
	case r.ServerJSON.PermOK != nil && !*r.ServerJSON.PermOK:
		add("server_json", false, false, true, "server.json: "+r.ServerJSON.Warning)
	case r.ServerJSON.Warning != "":
		add("server_json", false, true, false, "server.json: "+r.ServerJSON.Warning)
	case !r.ServerJSON.Exists:
		add("server_json", false, true, false, "server.json is not created yet (normal before the first serve)")
	default:
		add("server_json", true, false, false, "server.json is present and its mode is trusted")
	}

	// The webhook switch lives inside the sealed vault.
	add("webhook", false, true, false,
		"webhook state is sealed in the vault and doctor never unlocks it; check notify.webhook in the config")

	// The service unit, when this platform lets us look.
	if r.Unit != nil {
		if *r.Unit {
			add("unit", true, false, false, "the hufu-ssh serve unit is installed")
		} else {
			add("unit", false, true, false, "no hufu-ssh serve unit installed (hufu-ssh server --print-unit systemd|launchd)")
		}
	}
	return out
}

// diagFailed reports whether any check failed. Doctor exits non-zero only with
// --strict and only when this is true: a warn (a daemon that is simply not
// running, say) never changes the exit code.
func diagFailed(checks []diagCheck) bool {
	for _, c := range checks {
		if c.Fail {
			return true
		}
	}
	return false
}

// doctorExit is the exit code of "server doctor": 0 unless --strict was asked
// for and a check failed. Without --strict the command keeps the 0 it has
// always returned.
func doctorExit(strict bool, checks []diagCheck) int {
	if strict && diagFailed(checks) {
		return 1
	}
	return 0
}

// diagHealthText renders the W7-B sections of the text report.
func diagHealthText(r diagReport) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("audit: exists=%s writable=%s size=%d archives=%d rotate=%dh retention=%dd\n",
		yesNo(r.Audit.Exists), yesNo(r.Audit.Writable), r.Audit.Size, r.Audit.Archives,
		r.Audit.RotateHours, r.Audit.RetentionDays))
	if r.Audit.LastTS != "" {
		b.WriteString(fmt.Sprintf("audit last record: %s\n", r.Audit.LastTS))
	}
	if r.Log.Level != "" {
		b.WriteString(fmt.Sprintf("log level: %s\n", r.Log.Level))
	}
	if r.Log.Path != "" && r.Log.Path != "stderr" {
		w := "unknown"
		if r.Log.Writable != nil {
			w = yesNo(*r.Log.Writable)
		}
		b.WriteString(fmt.Sprintf("log file: %s (%d bytes, writable=%s, rotate at %d bytes / %dh)\n",
			r.Log.Path, r.Log.Size, w, r.Log.MaxBytes, r.Log.RotateHours))
	}
	hook := r.Webhook
	if hook == "" {
		hook = "unknown"
	}
	b.WriteString(fmt.Sprintf("webhook: %s\n", hook))
	if r.VaultInfo.Mode != "" {
		perm := "unknown"
		if r.VaultInfo.PermOK != nil {
			perm = yesNo(*r.VaultInfo.PermOK)
		}
		b.WriteString(fmt.Sprintf("vault mode: %s (perm ok: %s)\n", r.VaultInfo.Mode, perm))
	}
	if r.ServerJSON.Exists {
		perm := "unknown"
		if r.ServerJSON.PermOK != nil {
			perm = yesNo(*r.ServerJSON.PermOK)
		}
		b.WriteString(fmt.Sprintf("server.json: present (perm ok: %s)\n", perm))
	} else {
		b.WriteString("server.json: not created yet\n")
	}
	if r.ServerJSON.Warning != "" {
		b.WriteString(fmt.Sprintf("server.json warning: %s\n", r.ServerJSON.Warning))
	}
	switch {
	case r.Unit == nil:
		b.WriteString("unit: unknown (cannot be determined on this platform)\n")
	case *r.Unit:
		b.WriteString("unit: installed\n")
	default:
		b.WriteString("unit: not installed\n")
	}
	okN, warnN, failN := 0, 0, 0
	for _, c := range r.Checks {
		switch {
		case c.Fail:
			failN++
		case c.Warn:
			warnN++
		default:
			okN++
		}
	}
	b.WriteString(fmt.Sprintf("checks: %d ok, %d warn, %d fail\n", okN, warnN, failN))
	for _, c := range r.Checks {
		state := "ok"
		switch {
		case c.Fail:
			state = "FAIL"
		case c.Warn:
			state = "warn"
		}
		b.WriteString(fmt.Sprintf("  %-4s %-12s %s\n", state, c.ID, c.Message))
	}
	return b.String()
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// auditPathFor picks the audit trail to inspect: the file beside the vault when
// the server runs on a data directory of its own (the server form keeps its
// trail there), and the per-user default otherwise. Doctor cannot read
// defaults.audit_log out of the sealed vault, so an existing file is the only
// honest signal.
func auditPathFor(vaultPath string) string {
	if vaultPath != "" {
		p := filepath.Join(filepath.Dir(vaultPath), "audit.log")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if p, err := appdir.AuditLogPath(); err == nil {
		return p
	}
	return ""
}
