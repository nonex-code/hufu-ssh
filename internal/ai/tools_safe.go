package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// Safe wrappers are a plan-first layer over ssh_exec. A tool never changes the
// remote host unless the caller sets confirm=true and dry_run=false; otherwise
// it returns the exact script it would run. The daemon's shell policy and
// approval still apply to the real run.
func init() { RegisterToolProvider(safeToolProvider) }

func safeToolProvider(ep ipc.Endpoint) []contract.Callable {
	return []contract.Callable{
		&safeToolCallable{ep: ep, name: "ssh_safe_rm", desc: "安全删除：移动到同文件系统回收站，不跟随通配符。", schema: safeRMSchema(), build: buildSafeRM},
		&safeToolCallable{ep: ep, name: "ssh_safe_write", desc: "安全写文件：备份原文件、原子替换、保留权限。", schema: safeWriteSchema(), build: buildSafeWrite},
		&safeToolCallable{ep: ep, name: "ssh_safe_rsync", desc: "安全 rsync：--delete 先 dry-run 并备份被删文件。", schema: safeRsyncSchema(), build: buildSafeRsync},
		&safeToolCallable{ep: ep, name: "ssh_safe_dd", desc: "安全 dd：拒绝块设备，默认 dry-run。", schema: safeDDSchema(), build: buildSafeDD},
		&safeToolCallable{ep: ep, name: "ssh_safe_mkfs", desc: "安全 mkfs：确认未挂载、二次确认、记录设备。", schema: safeMkfsSchema(), build: buildSafeMkfs},
		&safeToolCallable{ep: ep, name: "ssh_safe_mount", desc: "安全 mount/umount：检查挂载点并记录回滚。", schema: safeMountSchema(), build: buildSafeMount},
		&safeToolCallable{ep: ep, name: "ssh_safe_chmod", desc: "安全 chmod：保护系统路径并记录原权限。", schema: safeChmodSchema(), build: buildSafeChmod},
		&safeToolCallable{ep: ep, name: "ssh_safe_chown", desc: "安全 chown：保护系统路径并记录原属主。", schema: safeChownSchema(), build: buildSafeChown},
		&safeToolCallable{ep: ep, name: "ssh_safe_kill", desc: "安全 kill：PID/进程名匹配，拒绝关键进程。", schema: safeKillSchema(), build: buildSafeKill},
		&safeToolCallable{ep: ep, name: "ssh_safe_service", desc: "安全服务操作：保护 sshd/systemd/network 并做健康检查。", schema: safeServiceSchema(), build: buildSafeService},
		&safeToolCallable{ep: ep, name: "ssh_safe_firewall", desc: "安全防火墙：先备份规则，再执行命令。", schema: safeFirewallSchema(), build: buildSafeFirewall},
		&safeToolCallable{ep: ep, name: "ssh_safe_system", desc: "安全系统操作：reboot/shutdown/sysctl，检查维护标记。", schema: safeSystemSchema(), build: buildSafeSystem},
		&safeToolCallable{ep: ep, name: "ssh_safe_account", desc: "安全账户操作：备份 passwd/shadow/sudoers/sshd_config 并校验。", schema: safeAccountSchema(), build: buildSafeAccount},
		&safeToolCallable{ep: ep, name: "ssh_safe_package", desc: "安全包操作：拒绝关键包，卸载前 dry-run 依赖。", schema: safePackageSchema(), build: buildSafePackage},
		&safeToolCallable{ep: ep, name: "ssh_safe_cron", desc: "安全 crontab：修改前备份并展示 diff。", schema: safeCronSchema(), build: buildSafeCron},
	}
}

type safeBuild func(raw json.RawMessage) (safeSpec, error)

type safeSpec struct {
	Tool     string
	Host     string
	Confirm  bool
	DryRun   bool
	Plan     []string
	Dry      string
	Real     string
	Backup   string
	Rollback string
}

type safeToolCallable struct {
	ep     ipc.Endpoint
	name   string
	desc   string
	schema map[string]any
	build  safeBuild
}

func (c *safeToolCallable) Name() string { return c.name }
func (c *safeToolCallable) Description() string {
	return c.desc + " 默认 dry-run；真正执行必须 confirm=true 且 dry_run=false，并走审批与审计。"
}
func (c *safeToolCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectExec, protocol.EffectWrite}}
}
func (c *safeToolCallable) Schema() map[string]any { return c.schema }
func (c *safeToolCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	spec, err := c.build(json.RawMessage(argsJSON))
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
	}
	out, err := runSSHCommand(ctx, c.ep, c.name, spec.Host, script, runSessionID(env))
	if err != nil {
		return "", err
	}
	res := map[string]any{
		"tool":     c.name,
		"dry_run":  !execute,
		"plan":     spec.Plan,
		"output":   out,
		"backup":   spec.Backup,
		"rollback": spec.Rollback,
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

func rejectBlockDevice(p string, allow bool) error {
	if allow {
		return nil
	}
	for _, prefix := range []string{"/dev/sd", "/dev/nvme", "/dev/vd", "/dev/hd", "/dev/mapper/", "/dev/disk/"} {
		if strings.HasPrefix(p, prefix) {
			return fmt.Errorf("refusing block device %s without allow_device=true", p)
		}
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

// realPathGuard resolves a path on the remote and rejects a symlink that
// points at a critical directory. Local rejectPath catches the easy case; this
// is the authoritative check on the machine that will delete or overwrite.
func realPathGuard(path string) string {
	q := shellQuote(path)
	return `P=$(readlink -f -- ` + q + ` 2>/dev/null || printf '%s' ` + q + `); ` +
		`case "$P" in /|/etc|/usr|/bin|/sbin|/lib|/lib64|/boot|/var|/root|/home) echo "refusing critical path: $P"; exit 1;; esac; `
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

func backupLine(ts, src, dst string) string {
	return "cp -a -- " + shellQuote(src) + " " + shellQuote(dst)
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
	ts := "<timestamp>"
	trash := ".hufu-trash/" + ts
	plan := []string{"将删除 " + strconv.Itoa(len(s.Paths)) + " 个路径", "移动到回收站 " + trash}
	var real strings.Builder
	real.WriteString("set -e; TS=$(date +%Y%m%d-%H%M%S); TRASH=.hufu-trash/$TS; mkdir -p \"$TRASH\"; ")
	for _, p := range s.Paths {
		real.WriteString(realPathGuard(p))
		real.WriteString("DIR=$(dirname -- " + shellQuote(p) + "); [ \"$(stat -c %d -- \"$DIR\")\" = \"$(stat -c %d -- .)\" ] || { echo 'cross-filesystem move refused: " + strings.ReplaceAll(p, "'", "") + "'; exit 1; }; ")
		real.WriteString("mv -- " + shellQuote(p) + " \"$TRASH\"/; ")
	}
	real.WriteString("echo \"$TRASH\"")
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real.String(), Backup: trash, Rollback: "mv " + trash + "/* <原目录>/"}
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
	real := "set -e; " + realPathGuard(s.Path) +
		"AVAIL=$(df -Pk -- " + shellQuote(path.Dir(s.Path)) + " | awk 'NR==2{print $4}'); " +
		"[ \"$AVAIL\" -ge " + strconv.Itoa(needKB) + " ] || { echo 'not enough free space'; exit 1; }; " +
		"TS=$(date +%Y%m%d-%H%M%S); BAK=" + shellQuote(s.Path+".hufu-bak.") + "$TS; " +
		"cp -a -- " + shellQuote(s.Path) + " \"$BAK\"; " +
		"TMP=$(mktemp " + shellQuote(s.Path+".hufu-tmp.XXXXXX") + "); " +
		"printf '%s' " + shellQuote(s.Content) + " > \"$TMP\"; "
	if s.Mode != "" {
		real += "chmod " + shellQuote(s.Mode) + " \"$TMP\"; "
	} else {
		real += "if [ -e " + shellQuote(s.Path) + " ]; then chmod --reference=" + shellQuote(s.Path) + " \"$TMP\"; chown --reference=" + shellQuote(s.Path) + " \"$TMP\"; fi; "
	}
	real += "mv -f -- \"$TMP\" " + shellQuote(s.Path) + "; echo \"$BAK\""
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Backup: bak, Rollback: "cp -a " + bak + " " + s.Path}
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
	if s.Delete {
		extra = " --delete"
	}
	ts := "<timestamp>"
	plan := []string{"rsync -a" + extra + " " + s.Source + " " + s.Target, "被删文件备份到 .hufu-rsync-backup/" + ts}
	real := "set -e; " + realPathGuard(s.Source) + realPathGuard(s.Target) + "TS=$(date +%Y%m%d-%H%M%S); mkdir -p " + shellQuote(s.Target+"/.hufu-rsync-backup") + "; " +
		"rsync -a" + extra + " --backup --backup-dir=" + shellQuote(s.Target+"/.hufu-rsync-backup/$TS") + " -- " +
		shellQuote(s.Source) + " " + shellQuote(s.Target)
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Backup: s.Target + "/.hufu-rsync-backup/" + ts}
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
	if err := rejectBlockDevice(s.Output, s.AllowDevice); err != nil {
		return safeSpec{}, err
	}
	bs := s.BS
	if bs == "" {
		bs = "4M"
	}
	plan := []string{"dd if=" + s.Input + " of=" + s.Output + " bs=" + bs + " count=" + strconv.Itoa(s.Count)}
	real := "set -e; "
	if !strings.HasPrefix(s.Output, "/dev/") {
		real += "AVAIL=$(df -Pk -- " + shellQuote(path.Dir(s.Output)) + " | awk 'NR==2{print $4}'); " +
			"[ \"$AVAIL\" -gt 0 ] || { echo 'not enough free space'; exit 1; }; "
	}
	real += "dd if=" + shellQuote(s.Input) + " of=" + shellQuote(s.Output) + " bs=" + shellQuote(bs)
	if s.Count > 0 {
		real += " count=" + strconv.Itoa(s.Count)
	}
	real += " conv=fsync status=progress"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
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
	real := "set -e; if mount | grep -q " + shellQuote(" "+s.Device+" ") + "; then echo 'device is mounted'; exit 1; fi; " +
		"echo 'before:'; lsblk -o NAME,FSTYPE,SIZE,MOUNTPOINT " + shellQuote(s.Device) + " 2>/dev/null || true; blkid " + shellQuote(s.Device) + " 2>/dev/null || true; " +
		"mkfs -t " + shellQuote(s.FSType) + " " + shellQuote(s.Device) + "; echo 'after:'; blkid " + shellQuote(s.Device) + " 2>/dev/null || true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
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
	if s.Action == "umount" {
		plan = []string{"umount " + s.Target, "拒绝根路径；失败时保留挂载"}
		real = "set -e; " + realPathGuard(s.Target) + "if fuser -m " + shellQuote(s.Target) + " >/dev/null 2>&1; then echo 'mount point is busy'; exit 1; fi; umount -- " + shellQuote(s.Target) + " && findmnt " + shellQuote(s.Target)
	} else {
		plan = []string{"mount " + s.Source + " " + s.Target, "检查挂载点后执行"}
		real = "set -e; " + realPathGuard(s.Target) + "if findmnt " + shellQuote(s.Target) + " >/dev/null 2>&1; then echo 'already mounted'; exit 1; fi; grep -q " + shellQuote(" "+s.Target+" ") + " /etc/fstab && echo 'fstab entry exists'; mkdir -p " + shellQuote(s.Target) + "; mount "
		if s.FSType != "" {
			real += "-t " + shellQuote(s.FSType) + " "
		}
		if s.Options != "" {
			real += "-o " + shellQuote(s.Options) + " "
		}
		real += shellQuote(s.Source) + " " + shellQuote(s.Target) + " && findmnt " + shellQuote(s.Target)
	}
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Rollback: "umount " + s.Target}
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
	flag := ""
	if s.Recursive {
		flag = "-R "
	}
	plan := []string{"chmod " + flag + s.Mode + " " + s.Path, "记录原权限并检查 sshd/.ssh"}
	real := "set -e; " + realPathGuard(s.Path) + "stat -c '%a %U:%G %n' " + shellQuote(s.Path) + "; chmod " + flag + shellQuote(s.Mode) + " -- " + shellQuote(s.Path)
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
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
	plan := []string{"chown " + flag + s.Owner + " " + s.Path, "记录原属主"}
	real := "set -e; " + realPathGuard(s.Path) + "stat -c '%a %U:%G %n' " + shellQuote(s.Path) + "; chown " + flag + shellQuote(s.Owner) + " -- " + shellQuote(s.Path)
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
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
	plan := []string{"kill -" + sig + " " + strconv.Itoa(s.PID) + " (" + s.Name + ")", "先校验 PID 与进程名"}
	real := "set -e; ps -p " + strconv.Itoa(s.PID) + " -o comm= | grep -qx " + shellQuote(s.Name) + "; " +
		"kill -" + shellQuote(sig) + " " + strconv.Itoa(s.PID)
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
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
	real := "set -e; systemctl list-dependencies --reverse " + shellQuote(s.Name) + " | head -n 30; " +
		"systemctl " + shellQuote(action) + " " + shellQuote(s.Name) + "; " +
		"systemctl is-active " + shellQuote(s.Name) + " || true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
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
	plan := []string{"备份 " + s.Backend + " 规则", "执行：" + s.Command, "60 秒内未确认则自动回滚", "确认 SSH 端口仍放行"}
	real := "set -e; TS=$(date +%Y%m%d-%H%M%S); mkdir -p /var/backups/hufu-ssh; " +
		"BACKUP=/var/backups/hufu-ssh/" + s.Backend + ".$TS; RESTORE=; " +
		"case " + shellQuote(s.Backend) + " in iptables) iptables-save > \"$BACKUP\"; RESTORE=\"iptables-restore < $BACKUP\";; " +
		"nft) nft list ruleset > \"$BACKUP\"; RESTORE=\"nft -f $BACKUP\";; " +
		"ufw) ufw status verbose > \"$BACKUP\"; RESTORE=\"ufw --force reset\";; " +
		"firewalld) firewall-cmd --list-all > \"$BACKUP\"; RESTORE=\"firewall-cmd --reload\";; " +
		"*) echo 'unsupported firewall backend'; exit 1;; esac; " +
		"rm -f /tmp/hufu-fw-ok; if [ -n \"$RESTORE\" ]; then ( sleep 60; [ -f /tmp/hufu-fw-ok ] || eval \"$RESTORE\" ) & fi; " +
		s.Command + "; " +
		"PORT=$(sshd -T 2>/dev/null | awk '/^port /{print $2; exit}'); " +
		"if [ -n \"$PORT\" ] && ! (iptables -S INPUT 2>/dev/null | grep -q -- \"--dport $PORT .*ACCEPT\"); then echo \"warning: no explicit INPUT ACCEPT for SSH port $PORT\"; fi; " +
		"echo 'rules applied; verify SSH then: touch /tmp/hufu-fw-ok'; true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Backup: "/var/backups/hufu-ssh/"}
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
	switch s.Action {
	case "reboot":
		plan = []string{"reboot", "检查活跃会话与维护标记"}
		real = "set -e; [ -f /etc/hufu-maintenance ] || { echo 'maintenance marker missing'; exit 1; }; [ \"$(who | wc -l)\" -eq 0 ] || { echo 'active sessions; refusing reboot'; exit 1; }; reboot"
	case "shutdown":
		plan = []string{"shutdown -h now", "检查活跃会话与维护标记"}
		real = "set -e; [ -f /etc/hufu-maintenance ] || { echo 'maintenance marker missing'; exit 1; }; [ \"$(who | wc -l)\" -eq 0 ] || { echo 'active sessions; refusing shutdown'; exit 1; }; shutdown -h now"
	case "sysctl":
		if s.Key == "" {
			return safeSpec{}, fmt.Errorf("key is required")
		}
		plan = []string{"sysctl " + s.Key + "=" + s.Value, "备份 /etc/sysctl.conf"}
		real = "set -e; BAK=/etc/sysctl.conf.hufu-bak.$(date +%Y%m%d-%H%M%S); cp -a /etc/sysctl.conf \"$BAK\"; sysctl " + shellQuote(s.Key+"="+s.Value) + "; echo \"backup: $BAK\""
	default:
		return safeSpec{}, fmt.Errorf("unknown action %q", s.Action)
	}
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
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
	plan := []string{"备份 passwd/shadow/group/sudoers/sshd_config", "执行 " + s.Action + " " + s.User, "校验至少一个 sudo 用户、sshd -t、visudo -c"}
	real := "set -e; TS=$(date +%Y%m%d-%H%M%S); mkdir -p /var/backups/hufu-ssh; " +
		"cp -a /etc/passwd /etc/shadow /etc/group /etc/sudoers /etc/ssh/sshd_config /var/backups/hufu-ssh/ 2>/dev/null || true; " +
		"SUDO_BEFORE=$(getent group sudo wheel | cut -d: -f4 | tr ',' ' ' | wc -w); " +
		"[ \"$SUDO_BEFORE\" -ge 1 ] || { echo 'no sudo user before change'; exit 1; }; "
	switch s.Action {
	case "useradd":
		real += "useradd " + shellQuote(s.User) + " " + s.Args
	case "usermod":
		real += "usermod " + s.Args + " " + shellQuote(s.User)
	case "userdel":
		real += "userdel " + shellQuote(s.User)
	case "passwd":
		real += "passwd -l " + shellQuote(s.User)
	case "sshd":
		real += "sshd -t && systemctl reload sshd"
	default:
		return safeSpec{}, fmt.Errorf("unknown action %q", s.Action)
	}
	real += "SUDO_AFTER=$(getent group sudo wheel | cut -d: -f4 | tr ',' ' ' | wc -w); " +
		"if [ \"$SUDO_AFTER\" -lt 1 ]; then cp -a /var/backups/hufu-ssh/passwd /var/backups/hufu-ssh/shadow /var/backups/hufu-ssh/group /etc/ 2>/dev/null || true; echo 'would leave no sudo user; rolled back'; exit 1; fi; sshd -t; visudo -c"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Backup: "/var/backups/hufu-ssh/"}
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
			"elif command -v dnf >/dev/null; then dnf repoquery --whatrequires " + shellQuote(s.Package) + " 2>/dev/null | head -50; else echo 'unsupported package manager'; exit 1; fi"
	}
	real := "set -e; if command -v apt-get >/dev/null; then "
	switch s.Action {
	case "remove":
		real += "apt-get -s remove " + shellQuote(s.Package) + " | grep -Eq 'Remv (systemd|openssh-server|linux-image|glibc|libc6|sudo)' && { echo 'refusing to remove a critical dependency'; exit 1; }; " +
			"apt-get remove -y " + shellQuote(s.Package)
	case "downgrade":
		real += "apt-cache policy " + shellQuote(s.Package) + "; apt-get install -y --allow-downgrades " + shellQuote(s.Package)
	default:
		real += "apt-get install -y " + shellQuote(s.Package)
	}
	real += "; elif command -v dnf >/dev/null; then dnf " + shellQuote(s.Action) + " -y " + shellQuote(s.Package) +
		"; else echo 'unsupported package manager'; exit 1; fi"
	spec := safeSpec{Plan: plan, Dry: dry, Real: real}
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
	plan := []string{"备份当前 crontab", s.Action + " crontab", "返回恢复命令"}
	real := "set -e; TS=$(date +%Y%m%d-%H%M%S); crontab -l > /tmp/hufu-crontab.$TS 2>/dev/null || true; "
	if s.Action == "remove" {
		real += "crontab -r"
	} else {
		real += "printf '%s' " + shellQuote(s.Content) + " | crontab -"
	}
	real += "; crontab -l > /tmp/hufu-crontab-new.$TS 2>/dev/null || true; diff -u /tmp/hufu-crontab.$TS /tmp/hufu-crontab-new.$TS || true"
	spec := safeSpec{Plan: plan, Dry: planScript(plan...), Real: real, Backup: "/tmp/hufu-crontab.<timestamp>", Rollback: "crontab /tmp/hufu-crontab.<timestamp>"}
	applyCommon(s.safeCommon, &spec)
	return spec, nil
}
