package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The read-only context tools are deliberately small commands over ssh_exec:
// they use the same approval, policy, audit and timeout path as every other
// remote action, instead of opening a second connection.
func init() { RegisterToolProvider(contextToolProvider) }

func contextToolProvider(ep ipc.Endpoint) []contract.Callable {
	return []contract.Callable{
		&sshReadFileCallable{ep: ep},
		&sshTailCallable{ep: ep},
		&sshServiceCallable{ep: ep},
		&sshProcessCallable{ep: ep},
		&sshDiskCallable{ep: ep},
	}
}

// sshRun is what one read-only remote command came back with. The tools hand
// the model text, but they must also say when that text is not everything
// (F4.3.1, F4.3.2) and how long the round trip took (F4.3.9).
type sshRun struct {
	Out        string
	ExitCode   int
	Truncated  bool
	DurationMs int64
}

// runSSHCommand sends one read-only command and returns stdout, or an error
// with stderr appended. The daemon still decides whether the command needs a
// human, so these tools cannot bypass policy.
func runSSHCommand(ctx context.Context, ep ipc.Endpoint, tool, host, command string, sessionID ...string) (string, error) {
	run, err := runSSHCommandMeta(ctx, ep, tool, host, command, false, sessionID...)
	return run.Out, err
}

// runSSHCommandMeta is runSSHCommand with the metadata a caller needs to report
// honestly. requireApproval forces a human confirmation on the daemon side and
// is what the safe wrappers use when they actually change something.
func runSSHCommandMeta(ctx context.Context, ep ipc.Endpoint, tool, host, command string, requireApproval bool, sessionID ...string) (sshRun, error) {
	sid := ""
	if len(sessionID) > 0 {
		sid = sessionID[0]
	}
	resp := callAI(ctx, ep, proto.Request{
		Op:              proto.OpExec,
		Source:          proto.SourceAI,
		Tool:            tool,
		SessionID:       sid,
		Host:            host,
		Command:         []string{command},
		RequireApproval: requireApproval,
	})
	run := sshRun{
		Out:        resp.Stdout,
		Truncated:  resp.Truncated,
		DurationMs: resp.DurationMs,
	}
	if resp.ExitCode != nil {
		run.ExitCode = *resp.ExitCode
	}
	if resp.Error != nil {
		if resp.Stderr != "" {
			return run, fmt.Errorf("%s: %s: %s", tool, resp.Error.Message, strings.TrimSpace(resp.Stderr))
		}
		return run, fmt.Errorf("%s: %s", tool, resp.Error.Message)
	}
	if resp.Stderr != "" {
		run.Out = strings.TrimRight(run.Out, "\n") + "\n" + resp.Stderr
	}
	return run, nil
}

// capOutput marks a read-only result that hit its byte limit. The remote side
// already cut it with head -c, so "exactly the cap" means there was more to
// read; the daemon's own truncation flag is honoured too.
func capOutput(out string, maxBytes int, truncated bool) string {
	if truncated {
		return strings.TrimRight(out, "\n") + "\n…（输出已达上限并被截断）"
	}
	if maxBytes > 0 && len(out) >= maxBytes {
		return strings.TrimRight(out, "\n") + "\n…（输出超过 max_bytes=" + strconv.Itoa(maxBytes) + "，已截断）"
	}
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func positive(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if max > 0 && n > max {
		return max
	}
	return n
}

// ── ssh_read_file ──────────────────────────────────────────────────────────

type sshReadFileCallable struct{ ep ipc.Endpoint }

func (c *sshReadFileCallable) Name() string { return "ssh_read_file" }
func (c *sshReadFileCallable) Description() string {
	return "按行区间读取远端普通文件，返回带截断标记的内容。用于查看配置、日志片段，比 cat 更安全。"
}
func (c *sshReadFileCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead}}
}
func (c *sshReadFileCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名"},
			"path":       map[string]any{"type": "string", "description": "远端文件绝对路径"},
			"start_line": map[string]any{"type": "integer", "description": "起始行，1 开始，默认 1"},
			"end_line":   map[string]any{"type": "integer", "description": "结束行，默认到文件末尾"},
			"max_bytes":  map[string]any{"type": "integer", "description": "最多返回字节数，默认 65536"},
		},
		"required": []any{"host", "path"},
	}
}
func (c *sshReadFileCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	var a struct {
		Host      string `json:"host"`
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		MaxBytes  int    `json:"max_bytes"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_read_file: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Path) == "" {
		return "", fmt.Errorf("ssh_read_file: host and path are required")
	}
	cmd, maxBytes := readFileCommand(a.Path, a.StartLine, a.EndLine, a.MaxBytes)
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_read_file", a.Host, cmd, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	return capOutput(run.Out, maxBytes, run.Truncated), nil
}

// readFileCommand builds the range read. It returns the byte cap it applied so
// the caller can tell "exactly at the cap" from "the whole file".
func readFileCommand(path string, start, end, maxBytes int) (string, int) {
	start = positive(start, 1, 0)
	maxBytes = positive(maxBytes, 64<<10, 1<<20)
	var rangeExpr string
	if end > 0 && end >= start {
		rangeExpr = strconv.Itoa(start) + "," + strconv.Itoa(end) + "p"
	} else {
		rangeExpr = strconv.Itoa(start) + ",$p"
	}
	return "sed -n " + shellQuote(rangeExpr) + " -- " + shellQuote(path) + " | head -c " + strconv.Itoa(maxBytes), maxBytes
}

// ── ssh_tail ───────────────────────────────────────────────────────────────

type sshTailCallable struct{ ep ipc.Endpoint }

func (c *sshTailCallable) Name() string { return "ssh_tail" }
func (c *sshTailCallable) Description() string {
	return "读取远端文件最后 N 行，适合看日志尾部；返回最多 max_bytes 字节。"
}
func (c *sshTailCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead}}
}
func (c *sshTailCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":      map[string]any{"type": "string", "description": "主机别名"},
			"path":      map[string]any{"type": "string", "description": "远端文件绝对路径"},
			"lines":     map[string]any{"type": "integer", "description": "尾部行数，默认 200，最多 5000"},
			"max_bytes": map[string]any{"type": "integer", "description": "最多返回字节数，默认 65536"},
		},
		"required": []any{"host", "path"},
	}
}
func (c *sshTailCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	var a struct {
		Host     string `json:"host"`
		Path     string `json:"path"`
		Lines    int    `json:"lines"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_tail: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Path) == "" {
		return "", fmt.Errorf("ssh_tail: host and path are required")
	}
	cmd, maxBytes := tailCommand(a.Path, a.Lines, a.MaxBytes)
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_tail", a.Host, cmd, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	return capOutput(run.Out, maxBytes, run.Truncated), nil
}

// tailCommand builds the tail read and reports the byte cap it applied.
func tailCommand(path string, lines, maxBytes int) (string, int) {
	lines = positive(lines, 200, 5000)
	maxBytes = positive(maxBytes, 64<<10, 1<<20)
	return "tail -n " + strconv.Itoa(lines) + " -- " + shellQuote(path) + " | head -c " + strconv.Itoa(maxBytes), maxBytes
}

// ── ssh_service ────────────────────────────────────────────────────────────

type sshServiceCallable struct{ ep ipc.Endpoint }

func (c *sshServiceCallable) Name() string { return "ssh_service" }
func (c *sshServiceCallable) Description() string {
	return "查询 systemd 服务的状态、是否开机自启，以及最近 50 行日志；只读。"
}
func (c *sshServiceCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead}}
}
func (c *sshServiceCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
			"name": map[string]any{"type": "string", "description": "systemd 服务名，例如 nginx"},
		},
		"required": []any{"host", "name"},
	}
}
func (c *sshServiceCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_service: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Name) == "" {
		return "", fmt.Errorf("ssh_service: host and name are required")
	}
	return runSSHCommand(ctx, c.ep, "ssh_service", a.Host, serviceCommand(a.Name), runSessionID(env))
}

func serviceCommand(name string) string {
	n := shellQuote(name)
	return "systemctl status --no-pager " + n + " 2>&1; " +
		"systemctl is-enabled " + n + " 2>&1; " +
		"journalctl -u " + n + " -n 50 --no-pager 2>&1"
}

// ── ssh_process ────────────────────────────────────────────────────────────

type sshProcessCallable struct{ ep ipc.Endpoint }

func (c *sshProcessCallable) Name() string { return "ssh_process" }
func (c *sshProcessCallable) Description() string {
	return "列出远端进程，按 CPU 或内存排序，或按名称过滤；只读。"
}
func (c *sshProcessCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead}}
}
func (c *sshProcessCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":   map[string]any{"type": "string", "description": "主机别名"},
			"sort":   map[string]any{"type": "string", "enum": []any{"cpu", "mem"}, "description": "排序字段，默认 cpu"},
			"filter": map[string]any{"type": "string", "description": "按进程名或命令行过滤，可选"},
			"limit":  map[string]any{"type": "integer", "description": "返回条数，默认 20，最多 200"},
		},
		"required": []any{"host"},
	}
}
func (c *sshProcessCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	var a struct {
		Host   string `json:"host"`
		Sort   string `json:"sort"`
		Filter string `json:"filter"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_process: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_process: host is required")
	}
	return runSSHCommand(ctx, c.ep, "ssh_process", a.Host, processCommand(a.Sort, a.Filter, a.Limit), runSessionID(env))
}

func processCommand(sortBy, filter string, limit int) string {
	limit = positive(limit, 20, 200)
	col := "-pcpu"
	if sortBy == "mem" {
		col = "-pmem"
	}
	cmd := "ps -eo pid,ppid,pcpu,pmem,comm,args --sort=" + col
	if strings.TrimSpace(filter) != "" {
		// awk with the pattern in a variable keeps the header line: piping ps
		// straight into grep drops the column names along with every process
		// that does not match, and the model loses the meaning of the columns.
		cmd += " | awk -v pat=" + shellQuote(filter) + " 'NR==1 || index(tolower($0), tolower(pat))'"
	}
	return cmd + " | head -n " + strconv.Itoa(limit)
}

// ── ssh_disk ───────────────────────────────────────────────────────────────

type sshDiskCallable struct{ ep ipc.Endpoint }

func (c *sshDiskCallable) Name() string { return "ssh_disk" }
func (c *sshDiskCallable) Description() string {
	return "查看远端磁盘空间与 inode 使用率；只读。"
}
func (c *sshDiskCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{Kind: protocol.ToolKindFunction, Source: protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead}}
}
func (c *sshDiskCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
		},
		"required": []any{"host"},
	}
}
func (c *sshDiskCallable) Run(ctx context.Context, env contract.RunContext, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_disk: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_disk: host is required")
	}
	return runSSHCommand(ctx, c.ep, "ssh_disk", a.Host, "df -P -h; echo; df -P -i", runSessionID(env))
}
