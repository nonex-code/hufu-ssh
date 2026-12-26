package safeops

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ssh_safe_config_set edits one key (or one line) of a configuration file that
// has a validator on the host: sshd_config, sudoers and sysctl. Each edit is
// backed up, validated and restored on a failed validation, which is the only
// thing that makes an automatic rollback meaningful; a generic INI editor has
// no such check and is deliberately not offered (plan-3 §4.1).

var (
	sshdKeyRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
	sysctlKeyRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	sysctlValRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	sudoersKeyRe = regexp.MustCompile(`^[A-Za-z0-9_%#@.,-]+$`)
)

// configKind reports which validator owns path, and whether the path is on
// the whitelist at all.
func configKind(p string) (string, bool) {
	clean := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if clean != p {
		return "", false
	}
	switch clean {
	case "/etc/ssh/sshd_config":
		return "sshd", true
	case "/etc/sudoers":
		return "sudoers", true
	case "/etc/sysctl.conf":
		return "sysctl", true
	}
	for _, d := range []struct{ prefix, suffix, kind string }{
		{"/etc/ssh/sshd_config.d/", ".conf", "sshd"},
		{"/etc/sysctl.d/", ".conf", "sysctl"},
		{"/etc/sudoers.d/", "", "sudoers"},
	} {
		if strings.HasPrefix(clean, d.prefix) && strings.HasSuffix(clean, d.suffix) {
			name := strings.TrimSuffix(strings.TrimPrefix(clean, d.prefix), d.suffix)
			if name == "" || strings.Contains(name, "/") || strings.HasPrefix(name, ".") {
				return "", false
			}
			return d.kind, true
		}
	}
	return "", false
}

func printableValue(v string) error {
	if v == "" {
		return fmt.Errorf("value is required")
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("value must not contain control characters or newlines")
		}
	}
	return nil
}

func safeConfigSetSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"path":  map[string]any{"type": "string", "description": "白名单内的配置文件：/etc/ssh/sshd_config(.d/*.conf)、/etc/sudoers(.d/*)、/etc/sysctl.conf、/etc/sysctl.d/*.conf"},
		"key":   map[string]any{"type": "string", "description": "键名（sshd 选项名 / sysctl 键）；sudoers 为空或行首前缀"},
		"value": map[string]any{"type": "string", "description": "新值；sudoers 是整行内容"},
	}, "path", "value")
}

func buildSafeConfigSet(raw json.RawMessage) (Spec, error) {
	var s struct {
		safeCommon
		Path  string `json:"path"`
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return Spec{}, err
	}
	kind, ok := configKind(s.Path)
	if !ok {
		return Spec{}, fmt.Errorf("path is not on the config whitelist: %s", s.Path)
	}
	if err := printableValue(s.Value); err != nil {
		return Spec{}, err
	}
	key := strings.TrimSpace(s.Key)
	switch kind {
	case "sshd":
		if !sshdKeyRe.MatchString(key) {
			return Spec{}, fmt.Errorf("sshd key %q must be letters and digits only", s.Key)
		}
	case "sysctl":
		if !sysctlKeyRe.MatchString(key) {
			return Spec{}, fmt.Errorf("sysctl key %q is not a key name", s.Key)
		}
		if !sysctlValRe.MatchString(s.Value) {
			return Spec{}, fmt.Errorf("sysctl value %q must be a single token", s.Value)
		}
	case "sudoers":
		if key != "" && !sudoersKeyRe.MatchString(key) {
			return Spec{}, fmt.Errorf("sudoers prefix %q is not a line prefix", s.Key)
		}
	}
	p := s.Path
	q := shellQuote(p)
	base := path.Base(p)
	qv := shellQuote(s.Value)

	var (
		planLine  string
		show      string
		awkEdit   string
		validate  string
		afterEdit string
	)
	switch kind {
	case "sshd":
		planLine = "修改 " + p + " 的 " + key + " = " + s.Value + "（sshd 选项名不区分大小写，替换已有行否则追加）"
		show = "grep -inE " + shellQuote("^[[:space:]]*"+key+"[[:space:]=]") + " " + q + " | head -20 || true; " +
			"sshd -T 2>/dev/null | grep -i " + shellQuote("^"+key+" ") + " | head -1 || true"
		qk := shellQuote(key)
		awkEdit = "awk -v k=" + qk + " -v v=" + qv + ` 'BEGIN{low=tolower(k); done=0} ` +
			`{ t=tolower($0); if (t ~ ("^[ \t]*" low "[ \t=]")) { if (!done) { print k " " v; done=1 }; next } print } ` +
			`END{ if (!done) print k " " v }'`
		validate = "sshd -t"
		// reload, never restart: a restart drops the SSH session this runs over.
		afterEdit = "systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null || echo 'sshd reload skipped: no sshd/ssh unit answered'"
	case "sysctl":
		planLine = "修改 " + p + " 的 " + key + " = " + s.Value + "，并用 sysctl -p 生效"
		esc := strings.ReplaceAll(key, ".", `\.`)
		show = "grep -nE " + shellQuote("^[[:space:]]*"+esc+"[[:space:]]*=") + " " + q + " | head -20 || true; " +
			"sysctl -n " + shellQuote(key) + " 2>/dev/null || echo '(sysctl does not know " + key + ")'"
		qk := shellQuote(key)
		awkEdit = "awk -v k=" + qk + " -v v=" + qv + " -v re=" + shellQuote("^[ \t]*"+esc+"[ \t]*=") + ` 'BEGIN{done=0} ` +
			`{ if ($0 ~ re) { if (!done) { print k " = " v; done=1 }; next } print } ` +
			`END{ if (!done) print k " = " v }'`
		validate = `sysctl -p "$F" >/dev/null`
		afterEdit = ""
	case "sudoers":
		if key == "" {
			planLine = "向 " + p + " 追加一行：" + s.Value
		} else {
			planLine = "修改 " + p + " 中以 " + key + " 开头的行为：" + s.Value
		}
		show = "head -20 " + q + " 2>/dev/null || true"
		qk := shellQuote(key)
		awkEdit = "awk -v k=" + qk + " -v v=" + qv + ` 'BEGIN{done=0} ` +
			`{ if (k != "" && index($0, k) == 1) { if (!done) { print v; done=1 }; next } print } ` +
			`END{ if (!done) print v }'`
		validate = `visudo -c -f "$F" >/dev/null`
		afterEdit = ""
	}

	plan := []string{
		planLine,
		"备份到 /var/backups/hufu-ssh/" + base + ".<timestamp>",
		"校验：" + validate + "，失败则 cp -a 备份还原",
	}
	if afterEdit != "" {
		plan = append(plan, "校验通过后 "+afterEdit)
	}
	// Guard is read-only and is what the dry run executes: it proves the file
	// exists and shows the current value/line before anyone confirms.
	guard := `set -e; ` + realPathGuard(p) + `F="$P"; [ -f "$F" ] || { echo 'config file does not exist: ` + p + `'; exit 1; }; ` +
		`echo '--- current ---'; ` + show + `; echo '--- proposed ---'; echo ` + shellQuote(planLine) + `; `
	real := `set -e; ` + realPathGuard(p) + `F="$P"; [ -f "$F" ] || { echo 'config file does not exist: ` + p + `'; exit 1; }; ` +
		`TS=$(date +%Y%m%d-%H%M%S); BAK=/var/backups/hufu-ssh/` + base + `.$TS; mkdir -p /var/backups/hufu-ssh; ` +
		`cp -a -- "$F" "$BAK"; ` +
		`TMP=$(mktemp "$F.hufu-tmp.XXXXXX"); ` +
		awkEdit + ` "$F" > "$TMP"; ` +
		`chmod --reference="$F" "$TMP"; chown --reference="$F" "$TMP"; mv -f -- "$TMP" "$F"; ` +
		`if ! ` + validate + `; then cp -a -- "$BAK" "$F"; echo '` + validate + ` failed; restored the backup'; exit 1; fi; `
	if afterEdit != "" {
		real += afterEdit + `; `
	}
	real += `echo "$BAK"`

	spec := Spec{
		Plan:     plan,
		Dry:      planScript(plan...),
		Guard:    guard,
		Real:     real,
		Backup:   "/var/backups/hufu-ssh/" + base + ".<timestamp>",
		Rollback: "cp -a /var/backups/hufu-ssh/" + base + ".<timestamp> " + p,
	}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}
