package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// Safe wrappers are a plan-first layer over ssh_exec. A tool never changes the
// remote host unless the caller sets confirm=true and dry_run=false; otherwise
// it returns the exact script it would run. The daemon's shell policy and
// approval still apply to the real run.
func init() {
	registerSafeTools()
	RegisterToolProvider(safeToolProvider)
}

func safeToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{
		&safeToolCallable{ep: ep, name: "ssh_safe_rm"},
		&safeToolCallable{ep: ep, name: "ssh_safe_write"},
		&safeToolCallable{ep: ep, name: "ssh_safe_rsync"},
		&safeToolCallable{ep: ep, name: "ssh_safe_dd"},
		&safeToolCallable{ep: ep, name: "ssh_safe_mkfs"},
		&safeToolCallable{ep: ep, name: "ssh_safe_mount"},
		&safeToolCallable{ep: ep, name: "ssh_safe_chmod"},
		&safeToolCallable{ep: ep, name: "ssh_safe_chown"},
		&safeToolCallable{ep: ep, name: "ssh_safe_kill"},
		&safeToolCallable{ep: ep, name: "ssh_safe_service"},
		&safeToolCallable{ep: ep, name: "ssh_safe_firewall"},
		&safeToolCallable{ep: ep, name: "ssh_safe_system"},
		&safeToolCallable{ep: ep, name: "ssh_safe_account"},
		&safeToolCallable{ep: ep, name: "ssh_safe_package"},
		&safeToolCallable{ep: ep, name: "ssh_safe_cron"},
	}
}

// registerSafeTools fills the shared registry the MCP server reads. Each entry
// is the single source of a tool's description, schema and argument builder.
func registerSafeTools() {
	registerSafeTool("ssh_safe_rm", "安全删除：移动到同文件系统回收站，不跟随通配符。", safeRMSchema(), buildSafeRM)
	registerSafeTool("ssh_safe_write", "安全写文件：备份原文件、原子替换、保留权限。", safeWriteSchema(), buildSafeWrite)
	registerSafeTool("ssh_safe_rsync", "安全 rsync：--delete 先 dry-run 并备份被删文件。", safeRsyncSchema(), buildSafeRsync)
	registerSafeTool("ssh_safe_dd", "安全 dd：拒绝块设备，默认 dry-run。", safeDDSchema(), buildSafeDD)
	registerSafeTool("ssh_safe_mkfs", "安全 mkfs：确认未挂载、二次确认、记录设备。", safeMkfsSchema(), buildSafeMkfs)
	registerSafeTool("ssh_safe_mount", "安全 mount/umount：检查挂载点并记录回滚。", safeMountSchema(), buildSafeMount)
	registerSafeTool("ssh_safe_chmod", "安全 chmod：保护系统路径并记录原权限。", safeChmodSchema(), buildSafeChmod)
	registerSafeTool("ssh_safe_chown", "安全 chown：保护系统路径并记录原属主。", safeChownSchema(), buildSafeChown)
	registerSafeTool("ssh_safe_kill", "安全 kill：PID/进程名匹配，拒绝关键进程。", safeKillSchema(), buildSafeKill)
	registerSafeTool("ssh_safe_service", "安全服务操作：保护 sshd/systemd/network 并做健康检查。", safeServiceSchema(), buildSafeService)
	registerSafeTool("ssh_safe_firewall", "安全防火墙：先备份规则，再执行命令。", safeFirewallSchema(), buildSafeFirewall)
	registerSafeTool("ssh_safe_system", "安全系统操作：reboot/shutdown/sysctl，检查维护标记。", safeSystemSchema(), buildSafeSystem)
	registerSafeTool("ssh_safe_account", "安全账户操作：备份 passwd/shadow/sudoers/sshd_config 并校验。", safeAccountSchema(), buildSafeAccount)
	registerSafeTool("ssh_safe_package", "安全包操作：拒绝关键包，卸载前 dry-run 依赖。", safePackageSchema(), buildSafePackage)
	registerSafeTool("ssh_safe_cron", "安全 crontab：修改前备份并展示 diff。", safeCronSchema(), buildSafeCron)
}

type safeBuild func(raw json.RawMessage) (safeSpec, error)

type safeSpec struct {
	Tool    string
	Host    string
	Confirm bool
	DryRun  bool
	Plan    []string
	Dry     string
	// Guard is the read-only prefix of Real: symlink resolution, file-type
	// checks, space estimates. Dry-run executes Guard on the host, so the
	// caller sees the guards' actual verdicts instead of a bare plan echo.
	// Empty Guard means the plan echo only.
	Guard    string
	Real     string
	Backup   string
	Rollback string
}

type safeToolCallable struct {
	ep   ipc.Endpoint
	name string
}

func (c *safeToolCallable) Name() string { return c.name }
func (c *safeToolCallable) Description() string {
	if b, ok := safeBuilders[c.name]; ok {
		return b.desc + " 默认 dry-run；真正执行必须 confirm=true 且 dry_run=false，并走审批与审计。"
	}
	return c.name
}
func (c *safeToolCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *safeToolCallable) Schema() map[string]any {
	if b, ok := safeBuilders[c.name]; ok {
		return b.schema
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (c *safeToolCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	spec, err := safeBuilders[c.name].build(json.RawMessage(argsJSON))
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	spec.Tool = c.name
	if spec.Host == "" {
		return "", fmt.Errorf("%s: host is required", c.name)
	}
	execute := spec.Confirm && !spec.DryRun
	script := spec.Dry
	if execute {
		script = safeLinuxGuard + spec.Real
	} else if spec.Guard != "" {
		// Dry-run executes the read-only guard so the caller sees the guards'
		// actual verdicts (symlink resolution, device checks, availability)
		// instead of a bare plan echo. The builders put every destructive
		// step in Real, never in Guard, so this cannot change the host.
		script = safeLinuxGuard + spec.Guard
	}
	run, err := runSSHCommandMeta(ctx, c.ep, c.name, spec.Host, script, execute, runSessionID(env))
	if err != nil {
		return "", err
	}
	res := map[string]any{
		"tool":              c.name,
		"dry_run":           !execute,
		"plan":              spec.Plan,
		"output":            run.Out,
		"backup":            spec.Backup,
		"rollback":          spec.Rollback,
		"exit_code":         run.ExitCode,
		"truncated":         run.Truncated,
		"duration_ms":       run.DurationMs,
		"approval_required": execute,
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	return string(b), nil
}

// ── shared parsing and safety ──────────────────────────────────────────────

type safeCommon struct {
	Host    string `json:"host"`
	Confirm bool   `json:"confirm"`
	DryRun  *bool  `json:"dry_run"`
}

func parseCommon(raw json.RawMessage) (safeCommon, error) {
	var c safeCommon
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	return c, nil
}

func applyCommon(c safeCommon, s *safeSpec) {
	s.Host = c.Host
	s.Confirm = c.Confirm
	s.DryRun = c.DryRun == nil || *c.DryRun
}

func safeBaseSchema(extra map[string]any, required ...string) map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"confirm": map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划"},
		"dry_run": map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才执行"},
	}
	for k, v := range extra {
		props[k] = v
	}
	return map[string]any{"type": "object", "properties": props, "required": append([]string{"host"}, required...)}
}

func rejectPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("path is required")
	}
	if strings.ContainsAny(p, "*?[") {
		return fmt.Errorf("wildcards are not accepted: %s", p)
	}
	clean := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	bad := map[string]bool{"/": true, "/etc": true, "/usr": true, "/bin": true, "/sbin": true, "/lib": true, "/lib64": true, "/boot": true, "/var": true, "/root": true, "/home": true}
	if bad[clean] {
		return fmt.Errorf("refusing critical path: %s", p)
	}
	return nil
}

func criticalService(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "sshd", "ssh", "systemd", "systemd-logind", "network", "networking", "NetworkManager", "dbus":
		return true
	}
	return false
}

func criticalPackage(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, p := range []string{"systemd", "kernel", "linux-image", "linux-headers", "openssh-server", "openssh", "sshd", "glibc", "libc6", "sudo"} {
		if n == p || strings.HasPrefix(n, p+"-") {
			return true
		}
	}
	return false
}

const safeLinuxGuard = `if [ "$(uname -s 2>/dev/null)" != "Linux" ]; then echo "safe wrappers need Linux; nothing changed"; exit 1; fi; `

const systemdGuard = `if ! command -v systemctl >/dev/null 2>&1; then echo "this host does not use systemd: unsupported"; exit 1; fi; if [ "$(ps -p 1 -o comm= 2>/dev/null)" != "systemd" ]; then echo "systemd is not PID 1 on this host: unsupported"; exit 1; fi; `

// realPathGuard resolves a path on the remote and rejects a symlink that points
// at a critical directory or a home-directory root. Local rejectPath catches
// the easy case; this is the authoritative check on the machine that will
// delete or overwrite, and it leaves the resolved value in $P.
func realPathGuard(path string) string {
	q := shellQuote(path)
	return `P=$(readlink -f -- ` + q + ` 2>/dev/null || printf '%s' ` + q + `); ` +
		`case "$P" in /|/etc|/usr|/bin|/sbin|/lib|/lib64|/boot|/var|/root|/home) echo "refusing critical path: $P"; exit 1;; esac; ` +
		`[ "$P" != "$HOME" ] || { echo "refusing the login user home directory: $P"; exit 1; }; ` +
		`case "$P" in /home/*/*) ;; /home/*) echo "refusing a home directory root: $P"; exit 1;; esac; `
}

func planScript(lines ...string) string {
	if len(lines) == 0 {
		return "true"
	}
	var b strings.Builder
	b.WriteString("printf '%s\\n' ")
	for i, line := range lines {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(shellQuote(line))
	}
	return b.String()
}

// ── tools ──────────────────────────────────────────────────────────────────

func safeRMSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "显式路径列表；不接受通配符"},
	}, "paths")
}

func buildSafeRM(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if len(s.Paths) == 0 {
		return safeSpec{}, fmt.Errorf("paths is required")
	}
	for _, p := range s.Paths {
		if err := rejectPath(p); err != nil {
			return safeSpec{}, err
		}
	}
	plan := []string{"将删除 " + strconv.Itoa(len(s.Paths)) + " 个路径", "移动到回收站 .hufu-trash/<timestamp>"}
	// Guard: the read-only checks of Real — symlink resolution, critical and
	// home-root refusal, same-filesystem check, target listing. Dry-run runs
	// this so the caller sees the guards' actual verdicts.
	var guard strings.Builder
	for _, p := range s.Paths {
		guard.WriteString(realPathGuard(p))
		guard.WriteString("DIR=$(dirname -- \"$P\"); [ \"$(stat -c %d -- \"$DIR\")\" = \"$(stat -c %d -- .)\" ] || { echo 'cross-filesystem move refused: " + strings.ReplaceAll(p, "'", "") + "'; exit 1; }; ")
		guard.WriteString("[ -e \"$P\" ] && echo \"will move: $P\"; ")
		guard.WriteString("find " + shellQuote(p) + " -maxdepth 3 2>/dev/null | head -n 50; ")
	}
	// Recursion targets: a directory delete must show what goes with it (F4.3.10).
	listCmd := "printf '%s\\n' '--- 将被移动的内容 ---'; "
	for _, p := range s.Paths {
		listCmd += "find " + shellQuote(p) + " -maxdepth 3 2>/dev/null | head -n 50; "
	}
	var real strings.Builder
	real.WriteString("set -e; TS=$(date +%Y%m%d-%H%M%S); TRASH=$(pwd)/.hufu-trash/$TS; mkdir -p \"$TRASH\"; ")
	for _, p := range s.Paths {
		real.WriteString(realPathGuard(p))
		real.WriteString("DIR=$(dirname -- \"$P\"); [ \"$(stat -c %d -- \"$DIR\")\" = \"$(stat -c %d -- .)\" ] || { echo 'cross-filesystem move refused: " + strings.ReplaceAll(p, "'", "") + "'; exit 1; }; ")
		real.WriteString("mv -- \"$P\" \"$TRASH\"/; ")
		// Post-check: the source must be gone, or the move silently failed.
		real.WriteString("[ ! -e \"$P\" ] || { echo 'move failed: " + strings.ReplaceAll(p, "'", "") + " still exists'; exit 1; }; ")
	}
	// Report the real absolute trash path so the rollback command is usable.
	real.WriteString("echo \"trash: $(cd \"$TRASH\" && pwd)\"")
	spec := safeSpec{
		Plan:     plan,
		Dry:      listCmd + planScript(plan...),
		Guard:    guard.String(),
		Real:     real.String(),
		Backup:   ".hufu-trash/<timestamp>",
		Rollback: "mv <trash>/<原目录>/ 内容 回原位置",
	}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeWriteSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"path":    map[string]any{"type": "string", "description": "远端普通文件"},
		"content": map[string]any{"type": "string", "description": "新内容，最多 64 KB"},
		"mode":    map[string]any{"type": "string", "description": "可选，八进制权限，例如 0644"},
	}, "path", "content")
}

func buildSafeWrite(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Path    string `json:"path"`
		Content string `json:"content"`
		Mode    string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Path); err != nil {
		return safeSpec{}, err
	}
	if len(s.Content) > 64<<10 {
		return safeSpec{}, fmt.Errorf("content exceeds 64 KB")
	}
	ts := "<timestamp>"
	bak := s.Path + ".hufu-bak." + ts
	plan := []string{"写入 " + s.Path, "备份到 " + bak, "原子替换并保留权限"}
	needKB := len(s.Content)/1024 + 1024
	guard := realPathGuard(s.Path) +
		"AVAIL=$(df -Pk -- " + shellQuote(path.Dir(s.Path)) + " | awk 'NR==2{print $4}'); " +
		"[ \"$AVAIL\" -ge " + strconv.Itoa(needKB) + " ] || { echo 'not enough free space'; exit 1; }; " +
		"echo \"target: $P (free ${AVAIL}KB, need " + strconv.Itoa(needKB) + "KB)\"; "
	real := "set -e; " + guard +
		"TS=$(date +%Y%m%d-%H%M%S); BAK=" + shellQuote(s.Path+".hufu-bak.") + "$TS; " +
		"cp -a -- " + shellQuote(s.Path) + " \"$BAK\"; " +
		"TMP=$(mktemp " + shellQuote(s.Path+".hufu-tmp.XXXXXX") + "); " +
		"printf '%s' " + shellQuote(s.Content) + " > \"$TMP\"; "
	if s.Mode != "" {
		real += "chmod " + shellQuote(s.Mode) + " \"$TMP\"; "
	} else {
		real += "if [ -e " + shellQuote(s.Path) + " ]; then chmod --reference=" + shellQuote(s.Path) + " \"$TMP\"; chown --reference=" + shellQuote(s.Path) + " \"$TMP\"; fi; "
	}
	real += "mv -f -- \"$TMP\" " + shellQuote(s.Path) + "; "
	// A write that breaks sshd or sudoers locks the operator out on the next
	// connection, so these files get a syntax check with rollback on failure.
	switch {
	case strings.HasSuffix(s.Path, "/etc/ssh/sshd_config") || strings.HasSuffix(s.Path, "/etc/ssh/sshd_config.d/"):
		real += `if command -v sshd >/dev/null 2>&1 && ! sshd -t; then cp -a -- "$BAK" ` + shellQuote(s.Path) + `; echo 'sshd -t failed; restored the backup'; exit 1; fi; `
	case strings.HasPrefix(path.Clean(s.Path), "/etc/sudoers"):
		real += `if command -v visudo >/dev/null 2>&1 && ! visudo -c >/dev/null 2>&1; then cp -a -- "$BAK" ` + shellQuote(s.Path) + `; echo 'visudo -c failed; restored the backup'; exit 1; fi; `
	}
	real += "echo \"$BAK\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real, Backup: bak, Rollback: "cp -a " + bak + " " + s.Path}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeRsyncSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"source": map[string]any{"type": "string", "description": "源目录/文件"},
		"target": map[string]any{"type": "string", "description": "目标目录"},
		"delete": map[string]any{"type": "boolean", "description": "是否 --delete"},
	}, "source", "target")
}

func buildSafeRsync(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Source string `json:"source"`
		Target string `json:"target"`
		Delete bool   `json:"delete"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Source); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Target); err != nil {
		return safeSpec{}, err
	}
	extra := ""
	plan := []string{"rsync -a" + extra + " " + s.Source + " " + s.Target}
	dry := planScript(plan...)
	if s.Delete {
		// The dry run has to show what --delete would remove (F4.3.12): a bare
		// plan line hides the destructive part of the operation.
		extra = " --delete"
		plan = append(plan, "rsync --delete 将删除以下内容（dry-run 预览）")
		dry = "rsync -ain --delete --out-format='deleting %n' -- " + shellQuote(s.Source) + " " + shellQuote(s.Target) + " 2>&1 | head -n 200"
	}
	plan = append(plan, "被删文件备份到 .hufu-rsync-backup/<timestamp>")
	guard := realPathGuard(s.Source) + realPathGuard(s.Target)
	real := "set -e; " + guard + "TS=$(date +%Y%m%d-%H%M%S); mkdir -p " + shellQuote(s.Target+"/.hufu-rsync-backup") + "; " +
		"rsync -a" + extra + " --backup --backup-dir=" + shellQuote(s.Target+"/.hufu-rsync-backup/$TS") + " -- " +
		shellQuote(s.Source) + " " + shellQuote(s.Target)
	spec := safeSpec{Plan: plan, Dry: dry, Guard: guard, Real: real, Backup: s.Target + "/.hufu-rsync-backup/<timestamp>"}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeDDSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"input":        map[string]any{"type": "string", "description": "输入普通文件"},
		"output":       map[string]any{"type": "string", "description": "输出普通文件；块设备需 allow_device=true"},
		"bs":           map[string]any{"type": "string", "description": "块大小，例如 4M"},
		"count":        map[string]any{"type": "integer", "description": "块数，0 表示全部"},
		"allow_device": map[string]any{"type": "boolean", "description": "允许输出到块设备"},
	}, "input", "output")
}

func buildSafeDD(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Input       string `json:"input"`
		Output      string `json:"output"`
		BS          string `json:"bs"`
		Count       int    `json:"count"`
		AllowDevice bool   `json:"allow_device"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Input); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Output); err != nil {
		return safeSpec{}, err
	}
	bs := s.BS
	if bs == "" {
		bs = "4M"
	}
	// The authoritative block-device check runs on the host itself (F4.3.13):
	// a local prefix list cannot know about /dev/dm-*, /dev/loop*, /dev/md*.
	// Guard holds every read-only check; dry-run executes it so the caller sees
	// the actual verdict (input type, device refusal, space) before confirming.
	var guard strings.Builder
	var real strings.Builder
	real.WriteString("set -e; ")
	guard.WriteString("set -e; ")
	real.WriteString(realPathGuard(s.Input))
	guard.WriteString(realPathGuard(s.Input))
	real.WriteString("IN=\"$P\"; ")
	guard.WriteString("IN=\"$P\"; ")
	real.WriteString("[ -f \"$IN\" ] || { echo 'input must be a regular file'; exit 1; }; ")
	guard.WriteString("[ -f \"$IN\" ] || { echo 'input must be a regular file'; exit 1; }; ")
	if !s.AllowDevice {
		// Nothing under /dev may be written unless allow_device=true.
		real.WriteString("OUT=" + shellQuote(s.Output) + "; ")
		guard.WriteString("OUT=" + shellQuote(s.Output) + "; ")
		real.WriteString(`case "$OUT" in /dev/*) echo "refusing a device node without allow_device=true: $OUT"; exit 1;; esac; `)
		guard.WriteString(`case "$OUT" in /dev/*) echo "refusing a device node without allow_device=true: $OUT"; exit 1;; esac; `)
	} else {
		real.WriteString("OUT=" + shellQuote(s.Output) + "; ")
		guard.WriteString("OUT=" + shellQuote(s.Output) + "; ")
	}
	if !strings.HasPrefix(s.Output, "/dev/") {
		// Space check with the real numbers: input size (capped by count) versus
		// the free bytes on the output filesystem.
		real.WriteString("[ -f \"$OUT\" ] || [ ! -e \"$OUT\" ] || { echo 'output must be a regular file or not exist'; exit 1; }; ")
		guard.WriteString("[ -f \"$OUT\" ] || [ ! -e \"$OUT\" ] || { echo 'output must be a regular file or not exist'; exit 1; }; ")
		real.WriteString("OUTDIR=$(dirname -- \"$OUT\"); AVAILKB=$(df -Pk -- \"$OUTDIR\" | awk 'NR==2{print $4}'); ")
		guard.WriteString("OUTDIR=$(dirname -- \"$OUT\"); AVAILKB=$(df -Pk -- \"$OUTDIR\" | awk 'NR==2{print $4}'); ")
		real.WriteString("INSZ=$(stat -c %s -- \"$IN\" 2>/dev/null || echo 0); ")
		guard.WriteString("INSZ=$(stat -c %s -- \"$IN\" 2>/dev/null || echo 0); ")
		if s.Count > 0 {
			// Estimate needed bytes as count*bs; parse the bs suffix best effort.
			real.WriteString("NEED=" + strconv.Itoa(s.Count) + "*" + strconv.Itoa(bsBytes(bs)) + "; ")
			guard.WriteString("NEED=" + strconv.Itoa(s.Count) + "*" + strconv.Itoa(bsBytes(bs)) + "; ")
		} else {
			real.WriteString("NEED=$INSZ; ")
			guard.WriteString("NEED=$INSZ; ")
		}
		real.WriteString(`NEEDKB=$(( (NEED + 1023) / 1024 )); [ "$AVAILKB" -ge "$NEEDKB" ] || { echo "not enough space: need ${NEEDKB}KB, have ${AVAILKB}KB"; exit 1; }; `)
		guard.WriteString(`NEEDKB=$(( (NEED + 1023) / 1024 )); [ "$AVAILKB" -ge "$NEEDKB" ] || { echo "not enough space: need ${NEEDKB}KB, have ${AVAILKB}KB"; exit 1; }; `)
		guard.WriteString(`echo "input: $IN ($(stat -c %s -- "$IN" 2>/dev/null || echo 0) bytes); output: $OUT; free ${AVAILKB}KB"; `)
	}
	real.WriteString("dd if=\"$IN\" of=\"$OUT\" bs=" + shellQuote(bs))
	if s.Count > 0 {
		real.WriteString(" count=" + strconv.Itoa(s.Count))
	}
	real.WriteString(" conv=fsync status=progress")
	plan := []string{"dd if=" + s.Input + " of=" + s.Output + " bs=" + bs + " count=" + strconv.Itoa(s.Count), "远端校验文件类型与空间"}
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard.String(), Real: real.String()}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

// bsBytes parses a dd-style block size (4M, 512, 1G) into bytes for the space
// estimate. An unparsable value returns 0 and the check degrades to the input
// size rather than inventing a number.
func bsBytes(bs string) int {
	bs = strings.TrimSpace(strings.ToUpper(bs))
	if bs == "" {
		return 0
	}
	mult := 1
	switch bs[len(bs)-1] {
	case 'K':
		mult, bs = 1024, bs[:len(bs)-1]
	case 'M':
		mult, bs = 1024*1024, bs[:len(bs)-1]
	case 'G':
		mult, bs = 1024*1024*1024, bs[:len(bs)-1]
	}
	n, err := strconv.Atoi(bs)
	if err != nil || n <= 0 {
		return 0
	}
	return n * mult
}

func safeMkfsSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"device": map[string]any{"type": "string", "description": "块设备路径"},
		"fstype": map[string]any{"type": "string", "description": "文件系统类型，例如 ext4"},
	}, "device", "fstype")
}

func buildSafeMkfs(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Device string `json:"device"`
		FSType string `json:"fstype"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if !strings.HasPrefix(s.Device, "/dev/") {
		return safeSpec{}, fmt.Errorf("device must be an explicit /dev path")
	}
	if s.FSType == "" {
		return safeSpec{}, fmt.Errorf("fstype is required")
	}
	plan := []string{"mkfs -t " + s.FSType + " " + s.Device, "执行前确认设备未挂载"}
	guard := "set -e; if mount | grep -q " + shellQuote(" "+s.Device+" ") + "; then echo 'device is mounted'; exit 1; fi; " +
		"echo 'before:'; lsblk -o NAME,FSTYPE,SIZE,MOUNTPOINT " + shellQuote(s.Device) + " 2>/dev/null || true; blkid " + shellQuote(s.Device) + " 2>/dev/null || true; " +
		"echo \"device " + s.Device + " is not mounted; recording state before mkfs\"; "
	real := guard +
		"mkfs -t " + shellQuote(s.FSType) + " " + shellQuote(s.Device) + "; echo 'after:'; blkid " + shellQuote(s.Device) + " 2>/dev/null || true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeMountSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"action":  map[string]any{"type": "string", "enum": []any{"mount", "umount"}, "description": "mount 或 umount"},
		"source":  map[string]any{"type": "string", "description": "mount 的源设备/网络路径"},
		"target":  map[string]any{"type": "string", "description": "挂载点"},
		"fstype":  map[string]any{"type": "string", "description": "可选文件系统类型"},
		"options": map[string]any{"type": "string", "description": "可选 mount -o 选项"},
	}, "action", "target")
}

func buildSafeMount(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Action  string `json:"action"`
		Source  string `json:"source"`
		Target  string `json:"target"`
		FSType  string `json:"fstype"`
		Options string `json:"options"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Target); err != nil {
		return safeSpec{}, err
	}
	var plan []string
	var real string
	var guard string
	if s.Action == "umount" {
		plan = []string{"umount " + s.Target, "拒绝根路径；失败时保留挂载"}
		guard = realPathGuard(s.Target) + "if fuser -m " + shellQuote(s.Target) + " >/dev/null 2>&1; then echo 'mount point is busy'; exit 1; fi; echo 'mount point not busy'; "
		real = "set -e; " + guard + "umount -- " + shellQuote(s.Target) + " && findmnt " + shellQuote(s.Target)
	} else {
		plan = []string{"mount " + s.Source + " " + s.Target, "检查挂载点后执行"}
		guard = realPathGuard(s.Target) + "if findmnt " + shellQuote(s.Target) + " >/dev/null 2>&1; then echo 'already mounted'; exit 1; fi; grep -q " + shellQuote(" "+s.Target+" ") + " /etc/fstab && echo 'fstab entry exists'; echo 'target not mounted yet'; "
		real = "set -e; " + guard + "mkdir -p " + shellQuote(s.Target) + "; mount "
		if s.FSType != "" {
			real += "-t " + shellQuote(s.FSType) + " "
		}
		if s.Options != "" {
			real += "-o " + shellQuote(s.Options) + " "
		}
		real += shellQuote(s.Source) + " " + shellQuote(s.Target) + " && findmnt " + shellQuote(s.Target)
	}
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real, Rollback: "umount " + s.Target}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeChmodSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"path":      map[string]any{"type": "string", "description": "目标路径"},
		"mode":      map[string]any{"type": "string", "description": "八进制权限"},
		"recursive": map[string]any{"type": "boolean", "description": "是否递归"},
	}, "path", "mode")
}

func buildSafeChmod(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Path      string `json:"path"`
		Mode      string `json:"mode"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Path); err != nil {
		return safeSpec{}, err
	}
	if err := rejectLooseMode(s.Path, s.Mode); err != nil {
		return safeSpec{}, err
	}
	flag := ""
	if s.Recursive {
		flag = "-R "
	}
	plan := []string{"chmod " + flag + s.Mode + " " + s.Path, "记录原权限；拒绝破坏 sshd/.ssh 权限"}
	guard := realPathGuard(s.Path) +
		"echo \"before: $(stat -c '%a %U:%G %n' \"$P\")\"; "
	real := "set -e; " + guard +
		"chmod " + flag + shellQuote(s.Mode) + " -- \"$P\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

// rejectLooseMode refuses a mode that would make an SSH path group- or world-
// accessible: sshd strictModes refuses the login when ~/.ssh or the private
// keys are too open, and /etc/ssh is host-critical. The check parses the octal
// digits in Go: a shell glob like *6?? would also match 600, which is exactly
// the mode private keys are supposed to have.
func rejectLooseMode(p, mode string) error {
	clean := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	inSSH := clean == "/etc/ssh" || strings.HasPrefix(clean, "/etc/ssh/") ||
		strings.HasSuffix(clean, "/.ssh") || strings.Contains(clean, "/.ssh/")
	if !inSSH {
		return nil
	}
	digits := strings.TrimLeft(strings.TrimSpace(mode), "0")
	if digits == "" {
		digits = "0"
	}
	for len(digits) < 3 {
		digits = "0" + digits
	}
	group := digits[len(digits)-2]
	world := digits[len(digits)-1]
	// Write bits for group/world (2,3,6,7) and world-read (4,5,6,7) all make
	// sshd refuse the login.
	loose := strings.ContainsRune("2367", rune(group)) || strings.ContainsRune("234567", rune(world))
	if loose {
		return fmt.Errorf("refusing: mode %s would make %s accessible to other users (ssh requires 0700/0600)", mode, p)
	}
	return nil
}

func safeChownSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"path":      map[string]any{"type": "string", "description": "目标路径"},
		"owner":     map[string]any{"type": "string", "description": "user[:group]"},
		"recursive": map[string]any{"type": "boolean", "description": "是否递归"},
	}, "path", "owner")
}

func buildSafeChown(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Path      string `json:"path"`
		Owner     string `json:"owner"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if err := rejectPath(s.Path); err != nil {
		return safeSpec{}, err
	}
	flag := ""
	if s.Recursive {
		flag = "-R "
	}
	plan := []string{"chown " + flag + s.Owner + " " + s.Path, "记录原属主；拒绝改变 sshd/.ssh 属主"}
	// .ssh and /etc/ssh must stay owned by the logging-in user (or root): a
	// chown to anyone else breaks pubkey auth and the strictModes check.
	sshGuard := `case "$P" in /etc/ssh|/etc/ssh/*|$HOME/.ssh|$HOME/.ssh/*) ` +
		`echo "refusing: $P must stay owned by the login user or root"; exit 1;; esac; `
	guard := realPathGuard(s.Path) + sshGuard +
		"echo \"before: $(stat -c '%a %U:%G %n' \"$P\")\"; "
	real := "set -e; " + guard +
		"chown " + flag + shellQuote(s.Owner) + " -- \"$P\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeKillSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"pid":    map[string]any{"type": "integer", "description": "进程 PID"},
		"name":   map[string]any{"type": "string", "description": "进程名，必须匹配"},
		"signal": map[string]any{"type": "string", "description": "信号，默认 TERM；KILL 需 force=true"},
		"force":  map[string]any{"type": "boolean", "description": "signal=KILL 时必须为 true"},
	}, "pid", "name")
}

func buildSafeKill(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		PID    int    `json:"pid"`
		Name   string `json:"name"`
		Signal string `json:"signal"`
		Force  bool   `json:"force"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if s.PID <= 1 {
		return safeSpec{}, fmt.Errorf("refusing PID %d", s.PID)
	}
	if strings.TrimSpace(s.Name) == "" {
		return safeSpec{}, fmt.Errorf("name is required")
	}
	sig := strings.ToUpper(s.Signal)
	if sig == "" {
		sig = "TERM"
	}
	if sig == "KILL" && !s.Force {
		return safeSpec{}, fmt.Errorf("signal KILL requires force=true")
	}
	plan := []string{"kill -" + sig + " " + strconv.Itoa(s.PID) + " (" + s.Name + ")", "先校验 PID 与进程名、拒关键进程"}
	// The PID must exist, its comm must match, it must not be a kernel thread
	// (ppid 2 or a bracketed comm) and its name must not be one of the services
	// that keep this very connection or the init system alive. All read-only,
	// so the dry run runs them and reports the verdict.
	guard := "COMM=$(ps -p " + strconv.Itoa(s.PID) + " -o comm= 2>/dev/null); [ -n \"$COMM\" ] || { echo 'no such process'; exit 1; }; " +
		"[ \"$COMM\" = " + shellQuote(s.Name) + " ] || { echo \"process name mismatch: $COMM != " + s.Name + "\"; exit 1; }; " +
		"case \"$COMM\" in \\[*\\]) echo 'refusing kernel thread'; exit 1;; esac; " +
		"PPID2=$(ps -p " + strconv.Itoa(s.PID) + " -o ppid= 2>/dev/null | tr -d ' '); [ \"$PPID2\" != \"2\" ] || { echo 'refusing a kernel thread'; exit 1; }; " +
		"case $(echo \"$COMM\" | tr 'A-Z' 'a-z') in sshd|ssh|systemd|systemd-logind|dbus-daemon|dbus|init) echo \"refusing critical process: $COMM\"; exit 1;; esac; " +
		"echo \"target: pid " + strconv.Itoa(s.PID) + " = $COMM; guards passed\"; "
	real := "set -e; " + guard +
		"kill -" + shellQuote(sig) + " " + strconv.Itoa(s.PID)
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeServiceSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"name":   map[string]any{"type": "string", "description": "服务名"},
		"action": map[string]any{"type": "string", "enum": []any{"start", "stop", "restart", "disable", "mask"}, "description": "服务动作"},
	}, "name", "action")
}

func buildSafeService(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if strings.TrimSpace(s.Name) == "" {
		return safeSpec{}, fmt.Errorf("name is required")
	}
	action := s.Action
	if action == "" {
		action = "status"
	}
	switch action {
	case "start", "stop", "restart", "disable", "mask", "status":
	default:
		return safeSpec{}, fmt.Errorf("unknown service action %q", action)
	}
	plan := []string{"systemctl " + action + " " + s.Name, "检查依赖与当前 SSH 会话"}
	if criticalService(s.Name) {
		plan = append(plan, "关键服务：需要审批")
	}
	guard := systemdGuard +
		"systemctl list-dependencies --reverse " + shellQuote(s.Name) + " | head -n 30; " +
		"echo \"before: $(systemctl is-active " + shellQuote(s.Name) + " 2>/dev/null || echo unknown)\"; "
	real := "set -e; " + guard +
		"systemctl " + shellQuote(action) + " " + shellQuote(s.Name) + "; " +
		"systemctl is-active " + shellQuote(s.Name) + " || true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeFirewallSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"backend": map[string]any{"type": "string", "enum": []any{"iptables", "nft", "ufw", "firewalld"}, "description": "防火墙后端"},
		"command": map[string]any{"type": "string", "description": "要执行的规则命令，例如 iptables -A INPUT ..."},
	}, "backend", "command")
}

func buildSafeFirewall(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Backend string `json:"backend"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if strings.TrimSpace(s.Command) == "" {
		return safeSpec{}, fmt.Errorf("command is required")
	}
	// Each backend gets: a availability check, its own save command, its own
	// restore command and its own check that the SSH port is still allowed.
	var check, save, restore, portCheck string
	switch s.Backend {
	case "iptables":
		check = "command -v iptables >/dev/null 2>&1 || { echo 'iptables not available: unsupported'; exit 1; }; "
		save = "iptables-save > \"$BACKUP\""
		restore = "iptables-restore < \"$BACKUP\""
		portCheck = `if [ -n "$PORT" ] && ! iptables -S INPUT 2>/dev/null | grep -q -- "--dport $PORT .*ACCEPT"; then echo "warning: no explicit INPUT ACCEPT for SSH port $PORT"; fi`
	case "nft":
		check = "command -v nft >/dev/null 2>&1 || { echo 'nft not available: unsupported'; exit 1; }; "
		save = "nft list ruleset > \"$BACKUP\""
		restore = "nft -f \"$BACKUP\""
		portCheck = `if [ -n "$PORT" ] && ! nft list ruleset 2>/dev/null | grep -q "dport $PORT"; then echo "warning: no nft rule mentions SSH port $PORT"; fi`
	case "ufw":
		check = "command -v ufw >/dev/null 2>&1 || { echo 'ufw not available: unsupported'; exit 1; }; "
		save = "ufw status verbose > \"$BACKUP\""
		restore = "ufw --force reset"
		portCheck = `if [ -n "$PORT" ] && ! ufw status 2>/dev/null | grep -qE "^$PORT|/$PORT"; then echo "warning: SSH port $PORT is not allowed in ufw"; fi`
	case "firewalld":
		check = "command -v firewall-cmd >/dev/null 2>&1 || { echo 'firewall-cmd not available: unsupported'; exit 1; }; "
		save = "firewall-cmd --list-all > \"$BACKUP\""
		restore = "firewall-cmd --reload"
		portCheck = `if [ -n "$PORT" ] && ! firewall-cmd --list-ports 2>/dev/null | grep -q "$PORT"; then echo "warning: SSH port $PORT is not open in firewalld"; fi`
	default:
		return safeSpec{}, fmt.Errorf("unsupported firewall backend %q", s.Backend)
	}
	plan := []string{
		"备份 " + s.Backend + " 规则",
		"执行：" + s.Command,
		"60 秒内未确认则自动回滚（独立进程组，不随会话退出）",
		"检查 SSH 端口仍放行",
	}
	// The rollback lives in its own session (setsid), so closing this SSH
	// connection does not SIGHUP the timer away — that was the failure mode of
	// the plain background job.
	// Guard: the backend availability check is read-only and is what the dry
	// run should report — an unsupported backend must fail before the user
	// confirms anything.
	guard := check
	real := "set -e; " + check +
		"TS=$(date +%Y%m%d-%H%M%S); mkdir -p /var/backups/hufu-ssh; " +
		"BACKUP=/var/backups/hufu-ssh/" + s.Backend + ".$TS; " +
		save + "; " +
		"rm -f /tmp/hufu-fw-ok; " +
		"setsid sh -c 'sleep 60; [ -f /tmp/hufu-fw-ok ] || " + restore + "' >/dev/null 2>&1 < /dev/null & " +
		s.Command + "; " +
		"PORT=$(sshd -T 2>/dev/null | awk '/^port /{print $2; exit}'); " +
		portCheck + "; " +
		"echo 'rules applied; verify SSH then: touch /tmp/hufu-fw-ok'"
	spec := safeSpec{
		Plan:     plan,
		Dry:      planScript(plan...),
		Guard:    guard,
		Real:     real,
		Backup:   "/var/backups/hufu-ssh/",
		Rollback: restore,
	}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeSystemSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"action": map[string]any{"type": "string", "enum": []any{"reboot", "shutdown", "sysctl"}, "description": "系统动作"},
		"key":    map[string]any{"type": "string", "description": "sysctl 键"},
		"value":  map[string]any{"type": "string", "description": "sysctl 值"},
	}, "action")
}

func buildSafeSystem(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Action string `json:"action"`
		Key    string `json:"key"`
		Value  string `json:"value"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	var plan []string
	var real string
	var guard string
	var rollback string
	switch s.Action {
	case "reboot", "shutdown":
		cmd := "reboot"
		if s.Action == "shutdown" {
			cmd = "shutdown -h now"
		}
		plan = []string{cmd, "检查维护标记与活跃会话（不含本次 SSH 连接）"}
		// `who` always lists this connection, so counting it rejected every
		// reboot forever. Only *other* users count now. All read-only: the dry
		// run reports the maintenance marker and other sessions.
		guard = "[ -f /etc/hufu-maintenance ] || { echo 'maintenance marker missing: touch /etc/hufu-maintenance first'; exit 1; }; " +
			`OTHERS=$(who | awk '$1 != "'"$USER"'"' | wc -l); ` +
			`[ "$OTHERS" -eq 0 ] || { echo "other users are logged in ($OTHERS sessions); refusing ` + s.Action + `"; exit 1; }; ` +
			`echo "maintenance marker ok; other sessions: $OTHERS"; `
		real = "set -e; " + guard + cmd
	case "sysctl":
		if s.Key == "" {
			return safeSpec{}, fmt.Errorf("key is required")
		}
		if criticalSysctl(s.Key) {
			plan = []string{"sysctl " + s.Key + "=" + s.Value, "关键内核参数：需要审批"}
		} else {
			plan = []string{"sysctl " + s.Key + "=" + s.Value}
		}
		// The file backup alone cannot undo a runtime change, so the current
		// value is read first and the exact rollback command is printed.
		guard = "OLD=$(sysctl -n " + shellQuote(s.Key) + " 2>/dev/null || echo 0); " +
			"echo \"current: " + s.Key + "=$OLD\"; "
		real = "set -e; " + guard +
			"BAK=/etc/sysctl.conf.hufu-bak.$(date +%Y%m%d-%H%M%S); cp -a /etc/sysctl.conf \"$BAK\" 2>/dev/null || true; " +
			"sysctl " + shellQuote(s.Key+"="+s.Value) + "; " +
			"echo \"backup: $BAK\"; echo \"rollback: sysctl -w " + s.Key + "=$OLD\""
		rollback = "sysctl -w " + s.Key + "=<原值>"
	default:
		return safeSpec{}, fmt.Errorf("unknown action %q", s.Action)
	}
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real, Rollback: rollback}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

// criticalSysctl flags kernel parameters whose wrong value breaks networking,
// address randomisation or file-system protections, so they deserve the
// approval gate instead of running silently.
func criticalSysctl(key string) bool {
	for _, p := range []string{"kernel.", "fs.protected_", "vm.overcommit", "vm.swappiness"} {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	for _, k := range []string{"net.ipv4.ip_forward", "net.ipv6.conf.all.forwarding", "net.ipv4.icmp_echo_ignore_all"} {
		if strings.EqualFold(key, k) {
			return true
		}
	}
	return false
}

func safeAccountSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"action": map[string]any{"type": "string", "enum": []any{"useradd", "usermod", "userdel", "passwd", "sshd"}, "description": "账户动作"},
		"user":   map[string]any{"type": "string", "description": "用户名；sshd 动作可空"},
		"args":   map[string]any{"type": "string", "description": "附加参数，可选"},
	}, "action")
}

func buildSafeAccount(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Action string `json:"action"`
		User   string `json:"user"`
		Args   string `json:"args"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	plan := []string{"备份 passwd/shadow/group/sudoers/sshd_config（0700 时间戳目录）", "执行 " + s.Action + " " + s.User, "校验至少一个 sudo 用户、sshd -t、visudo -c"}
	// A 0700 timestamped directory: the copies include shadow, which must not be
	// world readable, and a per-run folder keeps one change from clobbering
	// another's backup.
	guard := "echo \"sudo users before change: $(getent group sudo wheel 2>/dev/null | cut -d: -f4 | tr ',' ' ' | wc -w)\"; " +
		"echo \"target user exists: $(id -u " + shellQuote(s.User) + " 2>/dev/null || echo no)\"; "
	real := "set -e; " +
		"TS=$(date +%Y%m%d-%H%M%S); BK=/var/backups/hufu-ssh/$TS; mkdir -m 700 -p \"$BK\"; " +
		"cp -a /etc/passwd /etc/shadow /etc/group /etc/sudoers /etc/ssh/sshd_config \"$BK\"/ 2>/dev/null || true; " +
		"SUDO_BEFORE=$(getent group sudo wheel 2>/dev/null | cut -d: -f4 | tr ',' ' ' | wc -w); " +
		"[ \"$SUDO_BEFORE\" -ge 1 ] || { echo 'no sudo user before change'; exit 1; }; "
	switch s.Action {
	case "useradd":
		real += "useradd " + shellQuote(s.User) + " " + s.Args + "; "
	case "usermod":
		real += "usermod " + s.Args + " " + shellQuote(s.User) + "; "
	case "userdel":
		real += "userdel " + shellQuote(s.User) + "; "
	case "passwd":
		real += "passwd -l " + shellQuote(s.User) + "; "
	case "sshd":
		real += "sshd -t && systemctl reload sshd; "
	default:
		return safeSpec{}, fmt.Errorf("unknown action %q", s.Action)
	}
	real += "SUDO_AFTER=$(getent group sudo wheel 2>/dev/null | cut -d: -f4 | tr ',' ' ' | wc -w); " +
		// The rollback restores all five files, sudoers and sshd_config included:
		// a broken sudoers or sshd_config is exactly the lock-out this guard exists
		// to prevent, so leaving them broken while restoring the account files
		// would defeat the point.
		"if [ \"$SUDO_AFTER\" -lt 1 ]; then cp -a \"$BK\"/passwd \"$BK\"/shadow \"$BK\"/group /etc/ 2>/dev/null || true; " +
		"cp -a \"$BK\"/sudoers /etc/sudoers 2>/dev/null || true; " +
		"cp -a \"$BK\"/sshd_config /etc/ssh/sshd_config 2>/dev/null || true; " +
		"echo 'would leave no sudo user; restored from backup'; exit 1; fi; sshd -t; visudo -c; echo \"backup: $BK\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real, Backup: "/var/backups/hufu-ssh/<timestamp>/", Rollback: "cp -a /var/backups/hufu-ssh/<timestamp>/* 还原"}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safePackageSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"action":  map[string]any{"type": "string", "enum": []any{"remove", "downgrade", "install"}, "description": "包动作"},
		"package": map[string]any{"type": "string", "description": "包名"},
	}, "action", "package")
}

func buildSafePackage(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Action  string `json:"action"`
		Package string `json:"package"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if criticalPackage(s.Package) {
		return safeSpec{}, fmt.Errorf("refusing critical package %s", s.Package)
	}
	if s.Action != "remove" && s.Action != "downgrade" && s.Action != "install" {
		return safeSpec{}, fmt.Errorf("unknown package action %q", s.Action)
	}
	plan := []string{"检查依赖影响", s.Action + " " + s.Package, "记录可回滚版本"}
	dry := planScript(plan...)
	if s.Action == "remove" || s.Action == "downgrade" {
		dry = "set -e; if command -v apt-get >/dev/null; then apt-get -s " + map[string]string{"remove": "remove", "downgrade": "install --allow-downgrades"}[s.Action] + " " + shellQuote(s.Package) + " | sed -n '1,120p'; " +
			// dnf gets the same dependency preview the apt branch has.
			"elif command -v dnf >/dev/null; then dnf repoquery --whatrequires " + shellQuote(s.Package) + " 2>/dev/null | head -50; else echo 'unsupported package manager'; exit 1; fi"
	}
	// Guard: the read-only preview (version + dependency impact) — the dry run
	// executes it, so the caller sees the impact before confirming.
	guard := dry
	real := "set -e; "
	// The installed version is printed before the change so the operator can
	// reinstall exactly that build if the new one misbehaves.
	real += "if command -v apt-get >/dev/null; then dpkg-query -W -f='${Version}\n' " + shellQuote(s.Package) + " 2>/dev/null | head -n 1; "
	switch s.Action {
	case "remove":
		real += "apt-get -s remove " + shellQuote(s.Package) + " | grep -Eq 'Remv (systemd|openssh-server|linux-image|glibc|libc6|sudo)' && { echo 'refusing to remove a critical dependency'; exit 1; }; " +
			"apt-get remove -y " + shellQuote(s.Package)
	case "downgrade":
		real += "apt-cache policy " + shellQuote(s.Package) + "; apt-get install -y --allow-downgrades " + shellQuote(s.Package)
	default:
		real += "apt-get install -y " + shellQuote(s.Package)
	}
	real += "; elif command -v dnf >/dev/null; then rpm -q " + shellQuote(s.Package) + " 2>/dev/null | head -n 1; "
	switch s.Action {
	case "remove":
		real += "dnf repoquery --whatrequires " + shellQuote(s.Package) + " 2>/dev/null | grep -Eq '(^systemd-|^openssh-server-|^kernel-|^glibc-|^sudo-)' && { echo 'refusing to remove a critical dependency'; exit 1; }; " +
			"dnf remove -y " + shellQuote(s.Package)
	case "downgrade":
		real += "dnf downgrade -y " + shellQuote(s.Package)
	default:
		real += "dnf install -y " + shellQuote(s.Package)
	}
	real += "; else echo 'unsupported package manager'; exit 1; fi"
	spec := safeSpec{Plan: plan, Dry: dry, Guard: guard, Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}

func safeCronSchema() map[string]any {
	return safeBaseSchema(map[string]any{
		"action":  map[string]any{"type": "string", "enum": []any{"set", "remove"}, "description": "set 或 remove"},
		"content": map[string]any{"type": "string", "description": "set 时的完整 crontab 内容"},
	}, "action")
}

func buildSafeCron(raw json.RawMessage) (safeSpec, error) {
	var s struct {
		safeCommon
		Action  string `json:"action"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return safeSpec{}, err
	}
	if s.Action != "set" && s.Action != "remove" {
		return safeSpec{}, fmt.Errorf("unknown cron action %q", s.Action)
	}
	plan := []string{"备份当前 crontab 到 ~/.hufu-backup/（0700）", s.Action + " crontab", "返回恢复命令"}
	// Guard: show the current crontab so the caller sees what it is about to
	// replace (or delete) before confirming.
	guard := "echo '--- current crontab ---'; crontab -l 2>/dev/null || echo '(empty)'; " +
		"if crontab -l 2>/dev/null | grep -q .; then echo 'crontab is non-empty'; else echo 'crontab is empty'; fi; "
	// /tmp is world readable and predictable: a crontab copy belongs in a
	// 0700 directory of the user's own home.
	real := "set -e; TS=$(date +%Y%m%d-%H%M%S); BAK=$HOME/.hufu-backup/crontab.$TS; mkdir -m 700 -p \"$HOME/.hufu-backup\"; " +
		"crontab -l > \"$BAK\" 2>/dev/null || true; "
	if s.Action == "remove" {
		real += "crontab -r"
	} else {
		real += "printf '%s' " + shellQuote(s.Content) + " | crontab -"
	}
	real += "; crontab -l > \"$HOME/.hufu-backup/crontab-new.$TS\" 2>/dev/null || true; diff -u \"$BAK\" \"$HOME/.hufu-backup/crontab-new.$TS\" || true; echo \"backup: $BAK\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Guard: guard, Real: real, Backup: "$HOME/.hufu-backup/crontab.<timestamp>", Rollback: "crontab $HOME/.hufu-backup/crontab.<timestamp>"}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}
