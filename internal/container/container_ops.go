package container

// The per-container operations of the 容器 tab that are more than one verb:
// create (`run -d`), import, upgrade (inspect, then pull + stop + rm + run),
// edit (`update` / `rename`), commit and backup (`export`).
//
// Everything here is pure: it builds and validates the exact command, it never
// runs one. The GUI arms the confirmation strip with a builder from this file
// and only sends the command after the human confirms (plan-first, the same
// contract write.go and compose.go already follow).
//
// Two rules shape the file:
//
//   - A value never reaches the command unvalidated. Every field has a shape
//     check (length, no newline or NUL, a regexp allowlist) and is then wrapped
//     with Quote, so a name, a path or an environment value cannot end its own
//     quoting and start a second command.
//   - The rebuild of a container (upgrade) never guesses. `docker inspect` is
//     read back into RunSpec for everything `run` can replay exactly (ports,
//     environment, mounts with their :ro and propagation, restart policy,
//     entrypoint, user, workdir, command, stop signal and timeout, hostname,
//     domainname, labels); anything else the container carries makes the
//     rebuild refuse with a reason a human reads, instead of silently dropping
//     it. The field's location matters too: StopSignal, StopTimeout, Hostname,
//     Domainname and Healthcheck live in Config, not HostConfig, so a value
//     read from the wrong place would be an empty string on every real host
//     and the refusal would never fire.
//
// The refusal and plan lines are Chinese on purpose: like WritePlan and
// ComposePlan they are shown verbatim in the pane, in the CLI and in the AI
// tool, and the three front ends must not describe the same action
// differently. The validation errors are shown in the pane as they are, for
// the same reason.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Length limits of the operation fields. A name or a path is short; a value
// past these is a paste accident and is refused instead of sent.
const (
	maxOpsRefLen   = 255
	maxOpsPathLen  = 4096
	maxOpsValueLen = 4096
)

var (
	// imageRe is the shape of an image reference: a repository path, a tag and
	// optionally a digest. No blank and no shell metacharacter, and it cannot
	// start with '-' (that would parse as a flag).
	imageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)
	// envKeyRe is the name half of -e NAME=VALUE.
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// ipv4Re is the optional host address of a -p mapping.
	ipv4Re = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){3}$`)
	// portNumRe is one port of a -p mapping (a range is two of them).
	portNumRe = regexp.MustCompile(`^[0-9]{1,5}$`)
	// imageIDRe is an image *id* rather than a reference: rebuild cannot pull
	// one, so it is refused instead of guessed.
	imageIDRe = regexp.MustCompile(`^(sha256:)?[0-9a-f]{12,64}$`)
	// cpusRe is docker's --cpus value (1, 1.5, 0.25).
	cpusRe = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3})?$`)
	// memRe is docker's --memory value (512m, 2g, 1073741824).
	memRe = regexp.MustCompile(`^[0-9]{1,12}[bkmgBKMG]?$`)
	// userRe is a user or user:group for --user.
	userRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_.-]+)?$`)
	// labelKeyRe is the key half of a --label value.
	labelKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	// signalRe is a --stop-signal value: a signal name or its number.
	signalRe = regexp.MustCompile(`^[A-Za-z0-9+_][A-Za-z0-9+_-]{0,15}$`)
	// hostnameRe is a --hostname / --domainname value.
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
)

// mountModes are the -v options this package accepts (docker and podman share
// the common ones). Anything else is refused instead of passed through.
var mountModes = map[string]bool{
	"ro": true, "rw": true, "z": true, "copy": true, "nocopy": true,
	"cached": true, "delegated": true, "consistent": true,
	"shared": true, "rshared": true, "slave": true, "rslave": true,
}

// restartNames are the restart policies of `--restart`.
var restartNames = map[string]bool{"no": true, "always": true, "unless-stopped": true, "on-failure": true}

// ValidateImageRef checks an image reference (create, commit target, the image
// of a rebuild).
func ValidateImageRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("container: 需要一个镜像名（例如 nginx:1.25）")
	}
	if len(ref) > maxOpsRefLen {
		return fmt.Errorf("container: 镜像名超过 %d 个字符", maxOpsRefLen)
	}
	if strings.ContainsAny(ref, "\x00\r\n") {
		return fmt.Errorf("container: 镜像名不能包含换行或 NUL")
	}
	if !imageRe.MatchString(ref) {
		return fmt.Errorf("container: 拒绝镜像名 %q：只允许字母、数字和 . _ / : @ -", ref)
	}
	return nil
}

// ValidateEnvPair checks one -e value: NAME=VALUE.
func ValidateEnvPair(pair string) error {
	if len(pair) > maxOpsValueLen {
		return fmt.Errorf("container: 环境变量超过 %d 个字符", maxOpsValueLen)
	}
	if strings.ContainsAny(pair, "\x00\r\n") {
		return fmt.Errorf("container: 环境变量 %q 不能包含换行或 NUL", pair)
	}
	i := strings.Index(pair, "=")
	if i < 0 {
		return fmt.Errorf("container: 环境变量 %q 需要写成 名字=值", pair)
	}
	if !envKeyRe.MatchString(pair[:i]) {
		return fmt.Errorf("container: 环境变量名 %q 只允许字母、数字和 _，且不能以数字开头", pair[:i])
	}
	return nil
}

// ValidatePortMap checks one -p value: [hostIP:]hostPort:containerPort[/proto],
// or just containerPort. Port ranges (8000-8010) are allowed when both sides
// list the same number of ports.
func ValidatePortMap(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return fmt.Errorf("container: 端口映射不能为空")
	}
	if len(spec) > 128 {
		return fmt.Errorf("container: 端口映射 %q 太长", spec)
	}
	if strings.ContainsAny(spec, "\x00\r\n") {
		return fmt.Errorf("container: 端口映射 %q 不能包含换行或 NUL", spec)
	}
	body := spec
	if i := strings.Index(body, "/"); i >= 0 {
		switch strings.ToLower(body[i+1:]) {
		case "tcp", "udp", "sctp":
		default:
			return fmt.Errorf("container: 端口映射 %q 的协议只支持 tcp / udp / sctp", spec)
		}
		body = body[:i]
	}
	parts := strings.Split(body, ":")
	if len(parts) > 3 {
		if strings.Contains(body, "::") || strings.HasPrefix(body, "[") {
			return fmt.Errorf("container: 端口映射 %q 的主机地址要写 IPv4（IPv6 绑定请用运行时参数手工创建）", spec)
		}
		return fmt.Errorf("container: 端口映射 %q 最多三段 主机地址:主机端口:容器端口", spec)
	}
	container := parts[len(parts)-1]
	if err := validatePortRange(container); err != nil {
		return fmt.Errorf("container: 端口映射 %q 的容器端口不合法：%v", spec, err)
	}
	if len(parts) < 2 {
		return nil
	}
	host := parts[len(parts)-2]
	if err := validatePortRange(host); err != nil {
		return fmt.Errorf("container: 端口映射 %q 的主机端口不合法：%v", spec, err)
	}
	// docker requires a range on both sides to describe the same count.
	if a, b := portRangeCount(host), portRangeCount(container); a != b {
		return fmt.Errorf("container: 端口映射 %q 的两侧端口数量不同（%d 对 %d）", spec, a, b)
	}
	if len(parts) == 3 {
		ip := parts[0]
		if !ipv4Re.MatchString(ip) || !validIPv4(ip) {
			return fmt.Errorf("container: 端口映射 %q 的主机地址要写 IPv4（IPv6 绑定请用运行时参数手工创建）", spec)
		}
	}
	return nil
}

func validatePortRange(s string) error {
	if s == "" {
		return fmt.Errorf("空")
	}
	for _, part := range strings.Split(s, "-") {
		if !portNumRe.MatchString(part) {
			return fmt.Errorf("%q 不是端口号", part)
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%q 不在 1-65535 之间", part)
		}
	}
	if i := strings.Index(s, "-"); i >= 0 {
		lo, _ := strconv.Atoi(s[:i])
		hi, _ := strconv.Atoi(s[i+1:])
		if hi < lo {
			return fmt.Errorf("端口范围 %q 的结束小于开始", s)
		}
		if hi-lo > 1000 {
			return fmt.Errorf("端口范围 %q 太大（最多 1001 个端口）", s)
		}
	}
	return nil
}

func portRangeCount(s string) int {
	if i := strings.Index(s, "-"); i >= 0 {
		lo, _ := strconv.Atoi(s[:i])
		hi, _ := strconv.Atoi(s[i+1:])
		return hi - lo + 1
	}
	return 1
}

func validIPv4(ip string) bool {
	for _, part := range strings.Split(ip, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

// ValidateMount checks one -v value: source:target[:options]. The source is an
// absolute host path or a named volume; the target is an absolute path inside
// the container.
func ValidateMount(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return fmt.Errorf("container: 挂载不能为空")
	}
	if len(spec) > maxOpsPathLen {
		return fmt.Errorf("container: 挂载 %q 太长", spec)
	}
	if strings.ContainsAny(spec, "\x00\r\n") {
		return fmt.Errorf("container: 挂载 %q 不能包含换行或 NUL", spec)
	}
	parts := strings.Split(spec, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return fmt.Errorf("container: 挂载 %q 要写成 源:目标[:选项]", spec)
	}
	src, dst := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if src == "" || dst == "" {
		return fmt.Errorf("container: 挂载 %q 的源和目标都不能为空", spec)
	}
	if !strings.HasPrefix(dst, "/") {
		return fmt.Errorf("container: 挂载 %q 的容器内路径要以 / 开头", spec)
	}
	if strings.HasPrefix(src, "/") {
		if len(src) < 2 {
			return fmt.Errorf("container: 挂载 %q 的主机路径不能只有 /", spec)
		}
	} else if err := ValidateRef(src); err != nil {
		return fmt.Errorf("container: 挂载 %q 的源既不是绝对路径也不是合法的卷名", spec)
	}
	if len(parts) == 3 {
		for _, opt := range strings.Split(parts[2], ",") {
			if !mountModes[strings.ToLower(strings.TrimSpace(opt))] {
				return fmt.Errorf("container: 挂载 %q 的选项 %q 不认识（可用 ro rw z copy cached delegated consistent）", spec, opt)
			}
		}
	}
	return nil
}

// ValidateRestartPolicy checks a --restart value: empty (the runtime default),
// no, always, unless-stopped or on-failure[:N].
func ValidateRestartPolicy(policy string) error {
	policy = strings.TrimSpace(policy)
	if policy == "" {
		return nil
	}
	name := policy
	if i := strings.Index(policy, ":"); i >= 0 {
		name = policy[:i]
		count := policy[i+1:]
		if name != "on-failure" {
			return fmt.Errorf("container: 只有 on-failure 能带重试次数，收到 %q", policy)
		}
		if !portNumRe.MatchString(count) {
			return fmt.Errorf("container: 重启策略 %q 的重试次数不是数字", policy)
		}
	}
	if !restartNames[name] {
		return fmt.Errorf("container: 重启策略 %q 不认识（可用 no / always / unless-stopped / on-failure[:N]）", policy)
	}
	return nil
}

// ValidateHostPath checks a path on the target host (the tar of an import, the
// file of an export). It stays a path: an absolute one, no newline, no NUL.
func ValidateHostPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return fmt.Errorf("container: 需要主机上的文件路径")
	}
	if len(p) > maxOpsPathLen {
		return fmt.Errorf("container: 主机路径超过 %d 个字符", maxOpsPathLen)
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return fmt.Errorf("container: 主机路径不能包含换行或 NUL")
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("container: 主机路径 %q 要以 / 开头（这里是远程主机上的路径）", p)
	}
	return nil
}

// ValidateArg checks one argv element of a container command.
func ValidateArg(arg string) error {
	if len(arg) > maxOpsValueLen {
		return fmt.Errorf("container: 命令参数超过 %d 个字符", maxOpsValueLen)
	}
	if strings.ContainsAny(arg, "\x00\r\n") {
		return fmt.Errorf("container: 命令参数不能包含换行或 NUL")
	}
	return nil
}

// ValidateLabel checks one --label value: KEY=VALUE. The key is a dotted label
// name (com.example.app), the value is anything but a newline or NUL.
func ValidateLabel(pair string) error {
	if len(pair) > maxOpsValueLen {
		return fmt.Errorf("container: 标签超过 %d 个字符", maxOpsValueLen)
	}
	if strings.ContainsAny(pair, "\x00\r\n") {
		return fmt.Errorf("container: 标签 %q 不能包含换行或 NUL", pair)
	}
	i := strings.Index(pair, "=")
	if i < 0 {
		return fmt.Errorf("container: 标签 %q 要写成 名字=值", pair)
	}
	if !labelKeyRe.MatchString(pair[:i]) {
		return fmt.Errorf("container: 标签名 %q 只允许字母、数字和 . _ / -", pair[:i])
	}
	return nil
}

// ValidateSignal checks a --stop-signal value: a signal name (SIGQUIT, KILL) or
// its number. It cannot start with '-', so it can never read as a flag.
func ValidateSignal(sig string) error {
	if !signalRe.MatchString(sig) {
		return fmt.Errorf("container: 停止信号 %q 不是信号名或编号", sig)
	}
	return nil
}

// ValidateHostname checks a --hostname / --domainname value.
func ValidateHostname(h string) error {
	if len(h) > maxOpsRefLen || !hostnameRe.MatchString(h) {
		return fmt.Errorf("container: 主机名 %q 只允许字母、数字和 . -", h)
	}
	return nil
}

// ValidateCPUs checks a --cpus value.
func ValidateCPUs(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if !cpusRe.MatchString(v) {
		return fmt.Errorf("container: CPU 上限 %q 不是数字（例如 1 或 1.5）", v)
	}
	if f, err := strconv.ParseFloat(v, 64); err != nil || f <= 0 {
		return fmt.Errorf("container: CPU 上限 %q 要大于 0", v)
	}
	return nil
}

// ValidateMemory checks a --memory value (512m, 2g, 1073741824).
func ValidateMemory(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if !memRe.MatchString(v) {
		return fmt.Errorf("container: 内存上限 %q 不是大小（例如 512m 或 2g）", v)
	}
	if strings.TrimLeft(v, "0123456789") == v {
		return fmt.Errorf("container: 内存上限 %q 要给数字（例如 512m）", v)
	}
	return nil
}

// ParseLines splits a multi line form field into its items: one item per line,
// blank lines dropped. Each line stays untouched so a value may hold a space.
func ParseLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// SplitCommandArgs splits a command line typed in the pane into argv, honouring
// single and double quotes so `sh -c 'echo a && echo b'` stays three arguments.
// Each argument is later quoted again by RunCommand, so nothing typed here can
// reach the remote shell unquoted.
func SplitCommandArgs(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	var (
		out                []string
		cur                strings.Builder
		inSingle, inDouble bool
		escaped, started   bool
	)
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped, started = false, true
		case r == '\\' && !inSingle:
			escaped, started = true, true
		case r == '\'' && !inDouble:
			inSingle, started = !inSingle, true
		case r == '"' && !inSingle:
			inDouble, started = !inDouble, true
		case (r == ' ' || r == '\t') && !inSingle && !inDouble:
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if inSingle || inDouble {
		return nil, fmt.Errorf("container: 命令里的引号没有配对")
	}
	if escaped {
		cur.WriteByte('\\')
	}
	if started {
		out = append(out, cur.String())
	}
	return out, nil
}

// RunSpec is one `docker run -d`: the fields the pane's 创建容器 form fills in,
// and the fields a rebuild reads back from `docker inspect`. One builder builds
// both, so a create and an upgrade cannot disagree about where a flag goes.
// Every field beyond the form's own is here because a rebuild knows its value
// exactly and can replay it: what cannot be replayed is refused by RebuildSpec
// instead of being dropped.
type RunSpec struct {
	Image       string
	Name        string
	Hostname    string
	Domainname  string
	Ports       []string
	Env         []string
	Volumes     []string
	Labels      []string
	Restart     string
	Entrypoint  string
	User        string
	Workdir     string
	StopSignal  string
	StopTimeout int // 0: the runtime default
	Command     []string
}

// RunCommand builds `<runtime> run -d ...` and validates every field first: a
// refused field means no command at all, so a half filled form cannot arm the
// confirmation strip.
func RunCommand(b Backend, spec RunSpec) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(spec.Image); err != nil {
		return "", err
	}
	name := strings.TrimSpace(spec.Name)
	if name != "" {
		if err := ValidateRef(name); err != nil {
			return "", err
		}
	}
	if err := ValidateRestartPolicy(spec.Restart); err != nil {
		return "", err
	}
	if ep := strings.TrimSpace(spec.Entrypoint); ep != "" {
		if err := ValidateArg(ep); err != nil {
			return "", err
		}
	}
	if u := strings.TrimSpace(spec.User); u != "" && !userRe.MatchString(u) {
		return "", fmt.Errorf("container: 用户 %q 只允许字母、数字和 . _ - :", u)
	}
	if wd := strings.TrimSpace(spec.Workdir); wd != "" {
		if err := ValidateHostPath(wd); err != nil {
			return "", err
		}
	}
	if h := strings.TrimSpace(spec.Hostname); h != "" {
		if err := ValidateHostname(h); err != nil {
			return "", err
		}
	}
	if d := strings.TrimSpace(spec.Domainname); d != "" {
		if err := ValidateHostname(d); err != nil {
			return "", err
		}
	}
	if sig := strings.TrimSpace(spec.StopSignal); sig != "" {
		if err := ValidateSignal(sig); err != nil {
			return "", err
		}
	}
	if spec.StopTimeout < 0 || spec.StopTimeout > 3600 {
		return "", fmt.Errorf("container: 停止超时 %d 秒超出 0-3600", spec.StopTimeout)
	}

	args := []string{exe, "run", "-d"}
	if name != "" {
		args = append(args, "--name", Quote(name))
	}
	if h := strings.TrimSpace(spec.Hostname); h != "" {
		args = append(args, "--hostname", Quote(h))
	}
	if d := strings.TrimSpace(spec.Domainname); d != "" {
		args = append(args, "--domainname", Quote(d))
	}
	for _, p := range spec.Ports {
		mapping := strings.TrimSpace(p)
		if err := ValidatePortMap(mapping); err != nil {
			return "", err
		}
		args = append(args, "-p", Quote(mapping))
	}
	for _, e := range spec.Env {
		pair := strings.TrimSpace(e)
		if err := ValidateEnvPair(pair); err != nil {
			return "", err
		}
		args = append(args, "-e", Quote(pair))
	}
	for _, v := range spec.Volumes {
		m := strings.TrimSpace(v)
		if err := ValidateMount(m); err != nil {
			return "", err
		}
		args = append(args, "-v", Quote(m))
	}
	for _, l := range spec.Labels {
		pair := strings.TrimSpace(l)
		if err := ValidateLabel(pair); err != nil {
			return "", err
		}
		args = append(args, "--label", Quote(pair))
	}
	if r := strings.TrimSpace(spec.Restart); r != "" {
		args = append(args, "--restart", Quote(r))
	}
	if ep := strings.TrimSpace(spec.Entrypoint); ep != "" {
		args = append(args, "--entrypoint", Quote(ep))
	}
	if u := strings.TrimSpace(spec.User); u != "" {
		args = append(args, "--user", Quote(u))
	}
	if wd := strings.TrimSpace(spec.Workdir); wd != "" {
		args = append(args, "--workdir", Quote(wd))
	}
	if sig := strings.TrimSpace(spec.StopSignal); sig != "" {
		args = append(args, "--stop-signal", Quote(sig))
	}
	if spec.StopTimeout > 0 {
		args = append(args, "--stop-timeout", Quote(strconv.Itoa(spec.StopTimeout)))
	}
	args = append(args, Quote(strings.TrimSpace(spec.Image)))
	for _, c := range spec.Command {
		if err := ValidateArg(c); err != nil {
			return "", err
		}
		args = append(args, Quote(c))
	}
	return strings.Join(args, " "), nil
}

// ImportCommand builds `<runtime> import <tar> [name]`. The tar is a file on
// the target host: OpExec has no stdin, so the pane cannot stream a local one
// (see containerOpsBar's note).
func ImportCommand(b Backend, path, name string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateHostPath(path); err != nil {
		return "", err
	}
	cmd := exe + " import " + Quote(strings.TrimSpace(path))
	if name := strings.TrimSpace(name); name != "" {
		if err := ValidateRef(name); err != nil {
			return "", err
		}
		cmd += " " + Quote(name)
	}
	return cmd, nil
}

// CommitCommand builds `<runtime> commit <ref> <repo:tag>`: the container's
// filesystem becomes a new image.
func CommitCommand(b Backend, ref, repoTag string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	if err := ValidateImageRef(repoTag); err != nil {
		return "", err
	}
	return exe + " commit " + Quote(ref) + " " + Quote(strings.TrimSpace(repoTag)), nil
}

// ExportCommand builds `<runtime> export <ref> -o <host path>`: the container's
// filesystem as a tar on the target host.
func ExportCommand(b Backend, ref, path string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	if err := ValidateHostPath(path); err != nil {
		return "", err
	}
	return exe + " export " + Quote(ref) + " -o " + Quote(strings.TrimSpace(path)), nil
}

// UpdateSpec is what `docker update` can still change on a container that
// already exists. Ports, environment and mounts are deliberately absent: the
// runtime cannot change them, so the pane says so instead of offering them.
type UpdateSpec struct {
	Restart string
	CPUs    string
	Memory  string
}

// UpdateCommand builds `<runtime> update [--restart] [--cpus] [--memory] <ref>`.
// An empty spec is refused: `docker update` with no flag changes nothing, so
// the pane must not arm a confirmation that does nothing.
func UpdateCommand(b Backend, ref string, u UpdateSpec) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	if strings.TrimSpace(u.Restart) == "" && strings.TrimSpace(u.CPUs) == "" && strings.TrimSpace(u.Memory) == "" {
		return "", fmt.Errorf("container: docker update 至少要改一项（重启策略 / CPU / 内存）")
	}
	if err := ValidateRestartPolicy(u.Restart); err != nil {
		return "", err
	}
	if err := ValidateCPUs(u.CPUs); err != nil {
		return "", err
	}
	if err := ValidateMemory(u.Memory); err != nil {
		return "", err
	}
	cmd := exe + " update"
	if r := strings.TrimSpace(u.Restart); r != "" {
		cmd += " --restart " + Quote(r)
	}
	if c := strings.TrimSpace(u.CPUs); c != "" {
		cmd += " --cpus " + Quote(c)
	}
	if m := strings.TrimSpace(u.Memory); m != "" {
		cmd += " --memory " + Quote(m)
	}
	return cmd + " " + Quote(ref), nil
}

// RenameCommand builds `<runtime> rename <old> <new>`. The new name is checked
// with the same rule as any other container reference, so a rename can never
// introduce a name the rest of the pane would refuse to act on.
func RenameCommand(b Backend, ref, newName string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	newName = strings.TrimSpace(newName)
	if err := ValidateRef(newName); err != nil {
		return "", err
	}
	if newName == ref {
		return "", fmt.Errorf("container: 新名字和现在的名字一样（%s）", ref)
	}
	return exe + " rename " + Quote(ref) + " " + Quote(newName), nil
}

// InspectCommand reads one container's configuration back (read-only).
func InspectCommand(b Backend, ref string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	return exe + " inspect " + Quote(ref), nil
}

// InspectPortBinding is one published port of a container.
type InspectPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// InspectRestartPolicy is the restart policy of a container.
type InspectRestartPolicy struct {
	Name              string `json:"Name"`
	MaximumRetryCount int    `json:"MaximumRetryCount"`
}

// InspectMount is one mount of a container (docker and podman share the shape;
// HostConfig.Mounts spells the target "Target", the top level list
// "Destination", so only the top level list is read). Propagation is the
// :rshared / :rslave / :rprivate half of a bind mount.
type InspectMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
	Propagation string `json:"Propagation"`
}

// InspectHealthcheck is the Test half of a container's healthcheck: enough to
// tell a configured healthcheck (which a rebuild cannot replay) from none.
type InspectHealthcheck struct {
	Test []string `json:"Test"`
}

// InspectContainer is the part of `docker inspect` this package reads. Unknown
// fields are ignored by encoding/json, which is what makes a newer runtime's
// extra fields harmless here.
type InspectContainer struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Config struct {
		Image      string            `json:"Image"`
		Env        []string          `json:"Env"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		User       string            `json:"User"`
		WorkingDir string            `json:"WorkingDir"`
		Labels     map[string]string `json:"Labels"`
		// StopSignal, StopTimeout, Hostname, Domainname and Healthcheck live
		// in Config, not HostConfig (docker's API has no StopSignal there, so
		// reading it from HostConfig silently saw an empty value on every real
		// host).
		StopSignal  string              `json:"StopSignal"`
		StopTimeout *int                `json:"StopTimeout"`
		Hostname    string              `json:"Hostname"`
		Domainname  string              `json:"Domainname"`
		Healthcheck *InspectHealthcheck `json:"Healthcheck"`
	} `json:"Config"`
	HostConfig struct {
		PortBindings   map[string][]InspectPortBinding `json:"PortBindings"`
		RestartPolicy  InspectRestartPolicy            `json:"RestartPolicy"`
		Binds          []string                        `json:"Binds"`
		Mounts         []InspectMount                  `json:"Mounts"`
		NetworkMode    string                          `json:"NetworkMode"`
		Privileged     bool                            `json:"Privileged"`
		CapAdd         []string                        `json:"CapAdd"`
		CapDrop        []string                        `json:"CapDrop"`
		Devices        []json.RawMessage               `json:"Devices"`
		DeviceRequests []json.RawMessage               `json:"DeviceRequests"`
		SecurityOpt    []string                        `json:"SecurityOpt"`
		Sysctls        map[string]string               `json:"Sysctls"`
		Ulimits        []json.RawMessage               `json:"Ulimits"`
		Tmpfs          map[string]string               `json:"Tmpfs"`
		ExtraHosts     []string                        `json:"ExtraHosts"`
		DNS            []string                        `json:"Dns"`
		DNSSearch      []string                        `json:"DnsSearch"`
		DNSOptions     []string                        `json:"DnsOptions"`
		Links          []string                        `json:"Links"`
		VolumesFrom    []string                        `json:"VolumesFrom"`
		GroupAdd       []string                        `json:"GroupAdd"`
		PidMode        string                          `json:"PidMode"`
		IpcMode        string                          `json:"IpcMode"`
		UTSMode        string                          `json:"UTSMode"`
		UsernsMode     string                          `json:"UsernsMode"`
		CgroupParent   string                          `json:"CgroupParent"`
		Runtime        string                          `json:"Runtime"`
		ReadonlyRootfs bool                            `json:"ReadonlyRootfs"`
		AutoRemove     bool                            `json:"AutoRemove"`
		Init           *bool                           `json:"Init"`
		ShmSize        int64                           `json:"ShmSize"`
		LogConfig      struct {
			Type string `json:"Type"`
		} `json:"LogConfig"`
		Memory      int64  `json:"Memory"`
		MemorySwap  int64  `json:"MemorySwap"`
		NanoCPUs    int64  `json:"NanoCpus"`
		CPUShares   int64  `json:"CpuShares"`
		CPUQuota    int64  `json:"CpuQuota"`
		CPUPeriod   int64  `json:"CpuPeriod"`
		CpusetCpus  string `json:"CpusetCpus"`
		PidsLimit   *int64 `json:"PidsLimit"`
		BlkioWeight int64  `json:"BlkioWeight"`
	} `json:"HostConfig"`
	Mounts []InspectMount `json:"Mounts"`
}

// ParseInspect reads the answer of InspectCommand. docker prints a one element
// array, podman the same; a bare object is accepted too, so a runtime that
// changes the shape does not break the pane.
func ParseInspect(out string) (InspectContainer, error) {
	body := strings.TrimSpace(out)
	if body == "" {
		return InspectContainer{}, fmt.Errorf("container: inspect 没有输出")
	}
	if strings.HasPrefix(body, "[") {
		var list []InspectContainer
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			return InspectContainer{}, fmt.Errorf("container: 解析 inspect 失败：%v", err)
		}
		if len(list) == 0 {
			return InspectContainer{}, fmt.Errorf("container: inspect 没有返回这个容器")
		}
		return list[0], nil
	}
	var one InspectContainer
	if err := json.Unmarshal([]byte(body), &one); err != nil {
		return InspectContainer{}, fmt.Errorf("container: 解析 inspect 失败：%v", err)
	}
	if one.ID == "" && one.Name == "" {
		return InspectContainer{}, fmt.Errorf("container: inspect 的输出里没有容器")
	}
	return one, nil
}

// ContainerName is the name of the inspected container without the leading
// slash docker prints.
func (ins InspectContainer) ContainerName() string {
	return strings.TrimPrefix(strings.TrimSpace(ins.Name), "/")
}

// rebuildNetworkOK reports whether a network mode is the runtime default or one
// plain flag can restore it. A user defined network is refused: its aliases and
// static addresses live in NetworkSettings and would be lost.
func rebuildNetworkOK(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "default", "bridge", "host", "none", "slirp4netns", "pasta":
		return true
	}
	return false
}

// rebuildDefaultHostname reports whether a hostname is the one the runtime
// derived itself: the first 12 characters of the container id (or the id
// itself). Any other value was set by --hostname and has to be replayed.
func rebuildDefaultHostname(id, hostname string) bool {
	id = strings.TrimPrefix(strings.TrimSpace(id), "sha256:")
	hostname = strings.TrimSpace(hostname)
	if id == "" || hostname == "" {
		return hostname == ""
	}
	short := id
	if len(short) > 12 {
		short = short[:12]
	}
	return hostname == short || hostname == id
}

// rebuildLogOK reports whether a log driver is a runtime default. A container on
// an explicit driver (syslog, fluentd, gelf, ...) is refused instead of being
// silently moved back to the default.
func rebuildLogOK(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "", "json-file", "k8s-file", "journald":
		return true
	}
	return false
}

// RebuildSpec turns an inspected container back into the RunSpec that recreates
// it. It is the "no guessing" rule of the upgrade: what this package cannot
// reproduce exactly is a refusal with the reason, never a silently dropped
// flag.
func RebuildSpec(ins InspectContainer) (RunSpec, error) {
	spec := RunSpec{}
	var reasons []string
	add := func(format string, args ...any) {
		reasons = append(reasons, fmt.Sprintf(format, args...))
	}

	for _, key := range []string{"com.docker.compose.project", "io.podman.compose.project", "com.docker.compose.project.config_files"} {
		if project := strings.TrimSpace(ins.Config.Labels[key]); project != "" {
			add("这个容器由 compose 管理（项目 %s）：请在 Compose 页用 up -d 重建，--label 与 compose 网络不在这里猜", project)
			break
		}
	}

	image := strings.TrimSpace(ins.Config.Image)
	switch {
	case image == "":
		add("读不到镜像名")
	case imageIDRe.MatchString(image):
		add("按镜像 ID（%s）创建的容器无法按引用重新 pull", image)
	default:
		if err := ValidateImageRef(image); err != nil {
			add("%s", err.Error())
		}
	}
	spec.Image = image

	name := ins.ContainerName()
	if name == "" {
		add("读不到容器名")
	} else if err := ValidateRef(name); err != nil {
		add("%s", err.Error())
	}
	spec.Name = name

	// Anything the runtime carries that --flag on `run` cannot restore exactly.
	if ins.HostConfig.Privileged {
		add("特权容器（--privileged）")
	}
	if len(ins.HostConfig.CapAdd) > 0 || len(ins.HostConfig.CapDrop) > 0 {
		add("额外能力（--cap-add / --cap-drop）")
	}
	if len(ins.HostConfig.Devices) > 0 || len(ins.HostConfig.DeviceRequests) > 0 {
		add("设备映射（--device）")
	}
	if len(ins.HostConfig.SecurityOpt) > 0 {
		add("安全选项（--security-opt）")
	}
	if len(ins.HostConfig.Sysctls) > 0 {
		add("内核参数（--sysctl）")
	}
	if len(ins.HostConfig.Ulimits) > 0 {
		add("资源限制（--ulimit）")
	}
	if len(ins.HostConfig.Tmpfs) > 0 {
		add("tmpfs 挂载（--tmpfs）")
	}
	if len(ins.HostConfig.ExtraHosts) > 0 {
		add("主机名映射（--add-host）")
	}
	if len(ins.HostConfig.DNS) > 0 || len(ins.HostConfig.DNSSearch) > 0 || len(ins.HostConfig.DNSOptions) > 0 {
		add("DNS 设置（--dns）")
	}
	if len(ins.HostConfig.Links) > 0 {
		add("容器链接（--link）")
	}
	if len(ins.HostConfig.VolumesFrom) > 0 {
		add("卷继承（--volumes-from）")
	}
	if len(ins.HostConfig.GroupAdd) > 0 {
		add("附加组（--group-add）")
	}
	if mode := strings.TrimSpace(ins.HostConfig.PidMode); mode != "" {
		add("PID 命名空间（--pid %s）", mode)
	}
	if mode := strings.ToLower(strings.TrimSpace(ins.HostConfig.IpcMode)); mode != "" && mode != "private" {
		add("IPC 命名空间（--ipc %s）", mode)
	}
	if mode := strings.TrimSpace(ins.HostConfig.UTSMode); mode != "" {
		add("UTS 命名空间（--uts %s）", mode)
	}
	if mode := strings.TrimSpace(ins.HostConfig.UsernsMode); mode != "" {
		add("用户命名空间（--userns %s）", mode)
	}
	if parent := strings.TrimSpace(ins.HostConfig.CgroupParent); parent != "" {
		add("父 cgroup（--cgroup-parent %s）", parent)
	}
	if rt := strings.ToLower(strings.TrimSpace(ins.HostConfig.Runtime)); rt != "" && rt != "runc" && rt != "crun" {
		add("自定义运行时（--runtime %s）", rt)
	}
	if ins.HostConfig.ReadonlyRootfs {
		add("只读根文件系统（--read-only）")
	}
	if ins.HostConfig.AutoRemove {
		add("自动删除（--rm）")
	}
	if ins.HostConfig.Init != nil && *ins.HostConfig.Init {
		add("init 进程（--init）")
	}
	if ins.HostConfig.ShmSize != 0 && ins.HostConfig.ShmSize != 67108864 {
		add("共享内存大小（--shm-size）")
	}
	if !rebuildLogOK(ins.HostConfig.LogConfig.Type) {
		add("日志驱动（--log-driver %s）", ins.HostConfig.LogConfig.Type)
	}
	if ins.HostConfig.Memory != 0 || (ins.HostConfig.MemorySwap != 0 && ins.HostConfig.MemorySwap != -1) ||
		ins.HostConfig.NanoCPUs != 0 || ins.HostConfig.CPUShares != 0 || ins.HostConfig.CPUQuota != 0 ||
		ins.HostConfig.CPUPeriod != 0 || strings.TrimSpace(ins.HostConfig.CpusetCpus) != "" ||
		ins.HostConfig.BlkioWeight != 0 || (ins.HostConfig.PidsLimit != nil && *ins.HostConfig.PidsLimit > 0) {
		add("资源限额（--memory / --cpus 等）：重建不会猜这些值，先用『编辑』改，或手工重建")
	}
	if !rebuildNetworkOK(ins.HostConfig.NetworkMode) {
		add("自定义网络（--network %s）：网络别名与固定 IP 在 NetworkSettings 里，重建会丢", ins.HostConfig.NetworkMode)
	}

	// Restart policy.
	if policy := strings.TrimSpace(ins.HostConfig.RestartPolicy.Name); policy != "" {
		if policy == "on-failure" && ins.HostConfig.RestartPolicy.MaximumRetryCount > 0 {
			policy += ":" + strconv.Itoa(ins.HostConfig.RestartPolicy.MaximumRetryCount)
		}
		if err := ValidateRestartPolicy(policy); err != nil {
			add("%s", err.Error())
		}
		spec.Restart = policy
	}

	// Entrypoint: `--entrypoint` takes exactly one string, so an entrypoint of
	// several arguments cannot be restored exactly.
	switch len(ins.Config.Entrypoint) {
	case 0:
	case 1:
		spec.Entrypoint = ins.Config.Entrypoint[0]
	default:
		add("入口点由 %d 段组成（--entrypoint 只能给一段），无法精确还原", len(ins.Config.Entrypoint))
	}

	if u := strings.TrimSpace(ins.Config.User); u != "" {
		if !userRe.MatchString(u) {
			add("用户 %q 的写法不认识", u)
		}
		spec.User = u
	}
	if wd := strings.TrimSpace(ins.Config.WorkingDir); wd != "" {
		if err := ValidateHostPath(wd); err != nil {
			add("工作目录 %q 无法还原", wd)
		}
		spec.Workdir = wd
	}

	// StopSignal and StopTimeout live in Config (not HostConfig): docker's API
	// has no StopSignal there, so reading it from HostConfig saw an empty value
	// on every real host and silently rebuilt a container that stops on SIGTERM
	// with whatever signal it was created with. Both replay exactly.
	if sig := strings.TrimSpace(ins.Config.StopSignal); sig != "" {
		if err := ValidateSignal(sig); err != nil {
			add("停止信号 %q 无法还原：%s", sig, err.Error())
		} else {
			spec.StopSignal = sig
		}
	}
	if ins.Config.StopTimeout != nil && *ins.Config.StopTimeout > 0 {
		spec.StopTimeout = *ins.Config.StopTimeout
	}

	// Hostname: docker fills it with the first 12 characters of the container
	// id unless --hostname was given, and with the host's own name on
	// --network host (where --hostname is a conflicting option). Only a value
	// that is neither is replayed; there is nothing to guess.
	hostname := strings.TrimSpace(ins.Config.Hostname)
	if hostname != "" && !rebuildDefaultHostname(ins.ID, hostname) &&
		!strings.EqualFold(strings.TrimSpace(ins.HostConfig.NetworkMode), "host") {
		if err := ValidateHostname(hostname); err != nil {
			add("主机名 %q 无法还原：%s", hostname, err.Error())
		} else {
			spec.Hostname = hostname
		}
	}
	if domain := strings.TrimSpace(ins.Config.Domainname); domain != "" {
		if err := ValidateHostname(domain); err != nil {
			add("域名 %q 无法还原：%s", domain, err.Error())
		} else {
			spec.Domainname = domain
		}
	}

	// Labels replay as --label KEY=VALUE. They are sorted so one container
	// always yields one command, and an image's own labels (maintainer, ...)
	// come back unchanged instead of being dropped.
	if len(ins.Config.Labels) > 0 {
		keys := make([]string, 0, len(ins.Config.Labels))
		for k := range ins.Config.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pair := k + "=" + ins.Config.Labels[k]
			if err := ValidateLabel(pair); err != nil {
				add("%s", err.Error())
				continue
			}
			spec.Labels = append(spec.Labels, pair)
		}
	}

	// A healthcheck cannot be replayed with `run` flags: --health-cmd only
	// writes the CMD-SHELL form of Test, and the interval, timeout, retries,
	// start period and start interval have no flag at all. Refuse rather than
	// rebuild a container that is no longer watched.
	if hc := ins.Config.Healthcheck; hc != nil && len(hc.Test) > 0 &&
		!(len(hc.Test) == 1 && strings.EqualFold(strings.TrimSpace(hc.Test[0]), "NONE")) {
		add("健康检查（HEALTHCHECK / --health-cmd）：run 的命令行标志无法原样还原 Test 与间隔/重试")
	}

	// Mounts: only bind and named volume can be replayed with -v.
	if len(ins.Mounts) == 0 && (len(ins.HostConfig.Binds) > 0 || len(ins.HostConfig.Mounts) > 0) {
		add("读不到挂载明细（HostConfig 有挂载，Mounts 是空的）")
	}
	for _, m := range ins.Mounts {
		dst := strings.TrimSpace(m.Destination)
		var src string
		switch strings.ToLower(strings.TrimSpace(m.Type)) {
		case "bind":
			src = strings.TrimSpace(m.Source)
		case "volume":
			src = strings.TrimSpace(m.Name)
			if src == "" {
				src = strings.TrimSpace(m.Source)
			}
		default:
			add("挂载类型 %q（%s）不能用 -v 还原", m.Type, dst)
			continue
		}
		if src == "" || dst == "" {
			add("挂载 %s 读不到源或目标", dst)
			continue
		}
		// The :ro and the propagation (:rshared / :rslave) both replay through
		// -v. rprivate is the default and stays out of the command.
		var modes []string
		if !m.RW {
			modes = append(modes, "ro")
		}
		switch prop := strings.ToLower(strings.TrimSpace(m.Propagation)); prop {
		case "", "rprivate", "private":
		default:
			modes = append(modes, prop)
		}
		volume := src + ":" + dst
		if len(modes) > 0 {
			volume += ":" + strings.Join(modes, ",")
		}
		if err := ValidateMount(volume); err != nil {
			add("%s", err.Error())
			continue
		}
		spec.Volumes = append(spec.Volumes, volume)
	}

	// Environment: the container's own values are replayed as they are, so the
	// rebuilt container starts with the same environment even if the image's
	// default changed with the new tag.
	for _, e := range ins.Config.Env {
		if err := ValidateEnvPair(e); err != nil {
			add("%s", err.Error())
			continue
		}
		spec.Env = append(spec.Env, e)
	}

	ports, err := rebuildPorts(ins.HostConfig.PortBindings)
	if err != nil {
		add("%s", err.Error())
	}
	spec.Ports = ports

	for _, c := range ins.Config.Cmd {
		if err := ValidateArg(c); err != nil {
			add("%s", err.Error())
			break
		}
	}
	spec.Command = ins.Config.Cmd

	if len(reasons) > 0 {
		return RunSpec{}, fmt.Errorf("container: 无法安全重建 %s：%s", name, strings.Join(reasons, "；"))
	}
	return spec, nil
}

// rebuildPorts turns the published ports of a container back into -p values.
// The map is sorted so one container always yields one command.
func rebuildPorts(bindings map[string][]InspectPortBinding) ([]string, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(bindings))
	for k := range bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	seen := map[string]bool{}
	for _, key := range keys {
		port, proto := key, ""
		if i := strings.Index(key, "/"); i >= 0 {
			port, proto = key[:i], key[i+1:]
		}
		hosts := bindings[key]
		if len(hosts) == 0 {
			continue // exposed, not published
		}
		for _, h := range hosts {
			spec := port
			hostPort := strings.TrimSpace(h.HostPort)
			if hostPort != "" {
				ip := strings.TrimSpace(h.HostIP)
				switch ip {
				case "", "0.0.0.0", "::", "0:0:0:0:0:0:0:0":
					// The wildcard: -p hostPort:containerPort says the same.
					spec = hostPort + ":" + port
				default:
					if strings.Contains(ip, ":") {
						return nil, fmt.Errorf("IPv6 绑定 %s 不能用 -p 还原", ip)
					}
					spec = ip + ":" + hostPort + ":" + port
				}
			}
			if proto != "" {
				spec += "/" + proto
			}
			if seen[spec] {
				continue
			}
			seen[spec] = true
			if err := ValidatePortMap(spec); err != nil {
				return nil, err
			}
			out = append(out, spec)
		}
	}
	return out, nil
}

// UpgradeCommand builds the whole upgrade as one shell line: pull the image the
// container was created from, stop and remove the old container, run a new one
// from what inspect gave back. The chain is && so a failed pull never removes
// anything, and the pane shows this exact line before a human confirms it.
func UpgradeCommand(b Backend, ins InspectContainer) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	spec, err := RebuildSpec(ins)
	if err != nil {
		return "", err
	}
	run, err := RunCommand(b, spec)
	if err != nil {
		return "", err
	}
	stop, err := StopCommand(b, spec.Name)
	if err != nil {
		return "", err
	}
	rm, err := RemoveCommand(b, spec.Name)
	if err != nil {
		return "", err
	}
	return exe + " pull " + Quote(spec.Image) + " && " + stop + " && " + rm + " && " + run, nil
}

// RebuildPlan is what the pane shows before an upgrade runs: the fields read
// back from the container and what the rebuild does to it. It is the upgrade's
// counterpart of WritePlan and ComposePlan, and it refuses in the same words as
// RebuildSpec.
func RebuildPlan(ins InspectContainer) []string {
	spec, err := RebuildSpec(ins)
	if err != nil {
		return []string{err.Error()}
	}
	lines := []string{
		"先 pull 镜像，再 stop + rm 旧容器，最后 run 一个新容器",
		"rm 之后 run 失败，旧容器就没了：重建前请确认数据都在挂载里",
	}
	if len(spec.Ports) > 0 {
		lines = append(lines, "端口："+strings.Join(spec.Ports, ", "))
	} else {
		lines = append(lines, "端口：没有对外发布")
	}
	lines = append(lines, fmt.Sprintf("环境变量：%d 条", len(spec.Env)))
	if len(spec.Volumes) > 0 {
		lines = append(lines, "挂载："+strings.Join(spec.Volumes, ", "))
	} else {
		lines = append(lines, "挂载：没有")
	}
	if spec.Restart != "" {
		lines = append(lines, "重启策略："+spec.Restart)
	} else {
		lines = append(lines, "重启策略：运行时默认")
	}
	if spec.Entrypoint != "" {
		lines = append(lines, "入口点："+spec.Entrypoint)
	}
	if spec.Hostname != "" {
		lines = append(lines, "主机名："+spec.Hostname)
	}
	if spec.StopSignal != "" {
		lines = append(lines, "停止信号："+spec.StopSignal)
	}
	if len(spec.Labels) > 0 {
		lines = append(lines, fmt.Sprintf("标签：%d 条", len(spec.Labels)))
	}
	if len(spec.Command) > 0 {
		lines = append(lines, "命令："+strings.Join(spec.Command, " "))
	}
	if spec.User != "" || spec.Workdir != "" {
		line := "用户：" + spec.User
		if spec.Workdir != "" {
			line += " · 工作目录：" + spec.Workdir
		}
		lines = append(lines, line)
	}
	return lines
}
