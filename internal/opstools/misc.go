package opstools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The remaining operations that close the audit's GUI-vs-AI gaps and have no
// home of their own:
//
//   - monitor_purge  (F84)  delete one host's stored monitoring history through
//                           the daemon's OpMonitorPurge — the daemon asks its
//                           own approval and audits the call;
//   - file_mkdir     (F81)  create a directory on a remote host (mkdir -p);
//   - file_rename    (F82)  rename one remote path (mv);
//   - batch_upload   (F88)  upload one local file to many hosts (OpUpload per
//                           host, each carrying RequireApproval).
//
// All four are plan-first and pass the AI participation gate: deny refuses
// everything, ask allows only the dry run, allow performs the change. The real
// run of each request carries RequireApproval, so the daemon approves and
// audits it exactly like any other changing op.

// shQuote single-quotes one path for the remote shell, so a path with a space,
// a quote or a '$' cannot start a second command.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// remotePath rejects a path that cannot be quoted safely (empty, NUL or a
// control character). A newline would break the one-line command the daemon
// builds with the remote user's shell.
func remotePath(s string) (string, error) {
	p := strings.TrimSpace(s)
	if p == "" {
		return "", fmt.Errorf("path is required")
	}
	for _, r := range p {
		if r == 0 || r == '\n' || r == '\r' {
			return "", fmt.Errorf("path must not contain a NUL or a line break")
		}
	}
	return p, nil
}

// ── monitor_purge ──────────────────────────────────────────────────────────

// monitorPurge deletes the stored monitoring history of one host. The daemon's
// OpMonitorPurge own gate asks a human (RequireApproval) and the audit trail
// records the call; nothing here touches the history directory itself.
func monitorPurge(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return Usage("host is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	plan := []string{
		"删除主机 " + host + " 的全部监控历史（daemon 的 OpMonitorPurge，不可恢复）",
		"真跑会经 daemon 的审批闸门（RequireApproval）并写入审计",
	}
	if !execute {
		out := map[string]any{
			"ok":                true,
			"tool":              name,
			"host":              host,
			"dry_run":           true,
			"plan":              plan,
			"command":           "delete the stored monitoring history of " + host,
			"approval_required": true,
			"note":              writePlanNote,
		}
		return Result{Value: out}
	}
	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	resp := d.Call(ctx, proto.Request{
		Op:              proto.OpMonitorPurge,
		Host:            host,
		Source:          d.Source,
		Tool:            name,
		SessionID:       d.SessionID,
		RequireApproval: true,
	})
	if resp.Error != nil {
		return errorResult(resp.Error.Code, resp.Error.Message)
	}
	return Result{Value: map[string]any{
		"ok":                true,
		"tool":              name,
		"host":              host,
		"dry_run":           false,
		"plan":              plan,
		"approval":          resp.Approval,
		"approval_required": true,
		"monitor":           resp.Monitor,
	}}
}

// ── file_mkdir / file_rename ───────────────────────────────────────────────

// fileMkdir creates one directory on a remote host with `mkdir -p -- <path>`.
// The paths are shell-quoted, so a space or a quote in a name stays a name.
func fileMkdir(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		Path    string `json:"path"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return Usage("host is required")
	}
	path, err := remotePath(a.Path)
	if err != nil {
		return Usage(err.Error())
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	cmd := "mkdir -p -- " + shQuote(path)
	plan := []string{cmd, "在主机 " + host + " 上新建目录：" + path}
	extra := map[string]any{"path": path}
	return writeFinish(ctx, d, name, host, cmd, plan, extra, execute)
}

// fileRename renames (moves) one path on a remote host with `mv -- <from> <to>`.
func fileRename(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		From    string `json:"from"`
		To      string `json:"to"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return Usage("host is required")
	}
	from, err := remotePath(a.From)
	if err != nil {
		return Usage("from: " + err.Error())
	}
	to, err := remotePath(a.To)
	if err != nil {
		return Usage("to: " + err.Error())
	}
	if from == to {
		return Usage("from and to are the same path")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	cmd := "mv -- " + shQuote(from) + " " + shQuote(to)
	plan := []string{cmd, "在主机 " + host + " 上重命名：" + from + " → " + to}
	extra := map[string]any{"from": from, "to": to}
	return writeFinish(ctx, d, name, host, cmd, plan, extra, execute)
}

// ── batch_upload ───────────────────────────────────────────────────────────

// batchUpload uploads one local file to every target host (a cluster or an
// explicit host list). Each host gets one ordinary OpUpload carrying
// RequireApproval, so a human approves every host and the audit trail records
// each transfer; the rows come back in target order.
func batchUpload(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Cluster string   `json:"cluster"`
		Hosts   []string `json:"hosts"`
		Local   string   `json:"local"`
		Remote  string   `json:"remote"`
		Mkdir   bool     `json:"mkdir"`
		Mode    string   `json:"mode"`
		Verify  bool     `json:"verify"`
		Confirm bool     `json:"confirm"`
		DryRun  *bool    `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	local := strings.TrimSpace(a.Local)
	remote, rerr := remotePath(a.Remote)
	if local == "" {
		return Usage("local is required")
	}
	if rerr != nil {
		return Usage("remote: " + rerr.Error())
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	targets, label, fail, ok := clusterTargets(ctx, d, name, a.Cluster, a.Hosts)
	if !ok {
		return fail
	}
	sid := fmt.Sprintf("batch-%s-%s", label, time.Now().UTC().Format("20060102-150405"))
	extra := map[string]any{
		"cluster":    nil,
		"hosts":      targets,
		"local":      local,
		"remote":     remote,
		"session_id": sid,
	}
	if strings.TrimSpace(a.Cluster) != "" {
		extra["cluster"] = label
	}
	if !execute {
		plan := []string{
			fmt.Sprintf("把本地文件 %s 上传到 %d 台主机的 %s", local, len(targets), remote),
			"目标：" + strings.Join(targets, ", "),
		}
		out := map[string]any{
			"ok":      true,
			"tool":    name,
			"dry_run": true,
			"plan":    plan,
		}
		for k, v := range extra {
			if v != nil {
				out[k] = v
			}
		}
		out["approval_required"] = true
		out["note"] = writePlanNote
		return Result{Value: out}
	}
	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	task := func(hctx context.Context, host string) cluster.BatchResult {
		resp := d.Call(hctx, proto.Request{
			Op:              proto.OpUpload,
			Host:            host,
			Source:          d.Source,
			Tool:            name,
			SessionID:       sid,
			Local:           local,
			Remote:          remote,
			Mkdir:           a.Mkdir,
			Mode:            a.Mode,
			Verify:          a.Verify,
			RequireApproval: true,
		})
		row := cluster.BatchResult{Host: host, Status: cluster.BatchOK, Bytes: resp.Bytes}
		if resp.Error != nil {
			row.Status = cluster.BatchFailed
			row.ErrorCode = resp.Error.Code
			row.Error = resp.Error.Message
		}
		return row
	}
	report, _ := cluster.RunTasks(ctx, targets, cluster.BatchOptions{}, task)
	report.Op = proto.OpUpload
	report.Command = local + " → " + remote
	out := map[string]any{
		"ok":      report.OK,
		"tool":    name,
		"dry_run": false,
		"report":  report,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	out["approval_required"] = true
	return Result{Value: out}
}

// miscOp runs the remaining shared operations.
func miscOp(ctx context.Context, d Deps, name string, data []byte) Result {
	switch name {
	case "monitor_purge":
		return monitorPurge(ctx, d, name, data)
	case "file_mkdir":
		return fileMkdir(ctx, d, name, data)
	case "file_rename":
		return fileRename(ctx, d, name, data)
	case "batch_upload":
		return batchUpload(ctx, d, name, data)
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// miscSchema is the input schema of monitor_purge / file_mkdir / file_rename /
// batch_upload.
func miscSchema(name string) map[string]any {
	switch name {
	case "monitor_purge":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host"},
		}
	case "file_mkdir":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名"},
				"path":    map[string]any{"type": "string", "description": "要在主机上新建的目录（绝对路径或相对远端用户的 home）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host", "path"},
		}
	case "file_rename":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名"},
				"from":    map[string]any{"type": "string", "description": "要重命名的现有路径"},
				"to":      map[string]any{"type": "string", "description": "新路径（同一台主机上）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host", "from", "to"},
		}
	case "batch_upload":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"cluster": map[string]any{"type": "string", "description": "集群名（来自 cluster_list）"},
				"hosts":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "额外的或显式的目标主机别名"},
				"local":   map[string]any{"type": "string", "description": "本机文件路径（必须在配置的 upload_roots 内；vault 与 ~/.ssh 永远被拒）"},
				"remote":  map[string]any{"type": "string", "description": "远端目标路径（每台主机同一路径）"},
				"mkdir":   map[string]any{"type": "boolean", "description": "是否创建缺失的远端父目录"},
				"mode":    map[string]any{"type": "string", "description": "远端文件权限，例如 0644"},
				"verify":  map[string]any{"type": "boolean", "description": "上传后回读比对 sha256"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"local", "remote"},
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
