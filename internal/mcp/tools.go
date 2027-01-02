package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

type tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

func object(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	m := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func str(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func hostsDef() tool {
	return tool{
		Name:        "ssh_hosts",
		Description: "List the servers the user has made available to you. Returns aliases, login user and whether sudo is available. Addresses are hidden unless the user enabled them. A host flagged temporary was opened from the window without being saved: it works now and disappears once its session closes. A server the user turned off for AI is not listed, and every call naming it is refused: do not guess or substitute an alias.",
		InputSchema: object(nil),
	}
}

func execDef() tool {
	return tool{
		Name: "ssh_exec",
		Description: "Run a shell command on a configured server. Returns JSON with ok, exit_code, stdout, stderr, " +
			"stdout_bytes, truncated and duration_ms. A non-zero exit_code means the command ran and failed; " +
			"an error object means it did not run (unknown host, policy denial, timeout, daemon locked).",
		InputSchema: object(map[string]any{
			"host":      str("Server alias from ssh_hosts (temporary ones included)."),
			"command":   str("Shell command line, run by the remote user's shell. Pipes and redirections work."),
			"timeout_s": map[string]any{"type": "integer", "description": "Abort after this many seconds (server default when omitted)."},
			"workdir":   str("Directory to cd into before running, on the remote host."),
			"elevate":   map[string]any{"type": "boolean", "description": "Run through the server's configured sudo/su policy. Only works if the user enabled it."},
			"tail":      map[string]any{"type": "boolean", "description": "Keep the tail instead of the head when output is truncated (useful for logs)."},
			"max_bytes": map[string]any{"type": "integer", "description": "Cap on bytes returned per stream. Defaults to the server setting."},
		}, "host", "command"),
	}
}

// transferDef is ssh_upload + ssh_download merged into one tool: direction
// picks the original handler, so every argument and every result is the one
// that handler always produced.
func transferDef() tool {
	return tool{
		Name: "ssh_transfer",
		Description: "Move one file between this machine and a server over SFTP. direction \"upload\" copies the local file to the remote path; " +
			"\"download\" copies the remote file to the local path. On upload the local path must be inside one of the user's configured " +
			"defaults.upload_roots (the vault and ~/.ssh are always refused). " +
			"A failed transfer is retried and a partial destination file is continued only when its bytes are a verified sha256 prefix " +
			"of the source; otherwise the copy restarts, so a resumed file is never spliced from two contents.",
		InputSchema: object(map[string]any{
			"host":      str("Server alias."),
			"direction": map[string]any{"type": "string", "enum": []string{"upload", "download"}, "description": "upload: local → remote; download: remote → local."},
			"local":     str("Path on the machine running the agent: the source for upload, the destination for download."),
			"remote":    str("Absolute path on the server: the destination for upload, the source for download."),
			"mkdir":     map[string]any{"type": "boolean", "description": "upload only: create missing remote parent directories."},
			"mode":      str("Octal file mode, e.g. 0644."),
			"verify":    map[string]any{"type": "boolean", "description": "Re-read the file and compare sha256."},
		}, "host", "direction", "local", "remote"),
	}
}

func uploadDef() tool {
	return tool{
		Name: "ssh_upload",
		Description: "Upload one local file to a server over SFTP. If the user configured defaults.upload_roots, the local path must be inside one of them; the vault and ~/.ssh are always refused. " +
			"The daemon retries a failed transfer and continues a partial destination file only when its bytes are a verified sha256 prefix of the source; otherwise it restarts the copy, so a resumed file is never spliced from two contents.",
		InputSchema: object(map[string]any{
			"host":   str("Server alias."),
			"local":  str("Local file path on the machine running the agent."),
			"remote": str("Absolute destination path on the server."),
			"mkdir":  map[string]any{"type": "boolean", "description": "Create missing remote parent directories."},
			"mode":   str("Octal file mode, e.g. 0644."),
			"verify": map[string]any{"type": "boolean", "description": "Re-read the remote file and compare sha256."},
		}, "host", "local", "remote"),
	}
}

func downloadDef() tool {
	return tool{
		Name: "ssh_download",
		Description: "Download one remote file over SFTP. Prefer this over dumping large output through ssh_exec. " +
			"A failed transfer is retried and a partial local file is only continued when it is a verified sha256 prefix of the remote file.",
		InputSchema: object(map[string]any{
			"host":   str("Server alias."),
			"remote": str("Absolute source path on the server."),
			"local":  str("Destination path on the machine running the agent."),
			"mode":   str("Octal file mode, e.g. 0644."),
			"verify": map[string]any{"type": "boolean", "description": "Compare sha256 after the transfer."},
		}, "host", "remote", "local"),
	}
}

func pingDef() tool {
	return tool{
		Name:        "ssh_ping",
		Description: "Check that a server is reachable and that authentication and host key verification succeed.",
		InputSchema: object(map[string]any{
			"host":      str("Server alias."),
			"timeout_s": map[string]any{"type": "integer", "description": "Abort after this many seconds."},
		}, "host"),
	}
}

// coreToolDefs is the four everyday tools: host list, command, file
// transfer and reachability.
func coreToolDefs() []tool {
	return []tool{hostsDef(), execDef(), transferDef(), pingDef()}
}

// legacyToolDefs is the flat file surface the old tool list had: ssh_upload
// and ssh_download as two separate tools, no ssh_transfer.
func legacyToolDefs() []tool {
	return []tool{hostsDef(), execDef(), uploadDef(), downloadDef(), pingDef()}
}

// toolDefs returns the default MCP tool surface: exactly five tools —
// ssh_hosts, ssh_exec, ssh_transfer, ssh_ping and hufu_op.
//
// Guardrail: new capability goes into the hufu_op catalog
// (opGroups / opCatalogDefs in tools_op.go), never as a sixth top-level tool.
// TestToolDefsDefaultFive fails if this list or its names change, and
// TestOpDirectoryMatchesToolDefs fails if one of the *ToolDefs() builders
// gains or loses a tool that the catalog does not list.
func toolDefs() []tool {
	return append(coreToolDefs(), hufuOpDef())
}

// flatToolDefs is the compatibility surface behind `hufu-ssh mcp --flat-tools`:
// the old 48 tools, ssh_upload / ssh_download still separate and the other 43
// top-level instead of behind hufu_op.
func flatToolDefs() []tool {
	return append(legacyToolDefs(), opCatalogDefs()...)
}

// listTools is what tools/list answers: the default 5, or the old 48 when the
// user started the server with --flat-tools.
func (s *Server) listTools() []tool {
	if s.cfg.FlatTools {
		return flatToolDefs()
	}
	return toolDefs()
}

func decodeArgs(raw json.RawMessage, into any) *rpcError {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return &rpcError{Code: codeInvalidParams, Message: "invalid arguments: " + err.Error()}
	}
	return nil
}

// callTool serves tools/call. Only the five tools in toolDefs() (and the flat
// 48 with --flat-tools) are advertised, but an old flat name — ssh_upload,
// ssh_download or any of the 43 catalog ops — still reaches the handler that
// always served it. That is intentional compatibility for a client or prompt
// built against the old list, not a bug: do not remove the dispatch without
// deciding to drop the old names on purpose (they stay out of tools/list).
func (s *Server) callTool(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid tools/call params"}
	}

	switch p.Name {
	case "ssh_hosts", "ssh_exec", "ssh_transfer", "ssh_upload", "ssh_download", "ssh_ping":
		if s.cfg.Ensure != nil {
			if err := s.cfg.Ensure(ctx); err != nil {
				return textResult(marshal(map[string]any{
					"ok": false,
					"error": map[string]any{
						"code":    proto.ErrUnlockRequired,
						"message": err.Error(),
					},
				}), true), nil
			}
		}
	}

	// hufu_op is the default entry point for the other 43 operations. It is
	// deliberately outside the Ensure block above: list and help answer
	// without an agent, and each catalog handler runs its own Ensure.
	if p.Name == "hufu_op" {
		return s.callOpTool(ctx, p.Arguments)
	}

	if content, rerr, handled := s.callCatalogTool(ctx, p.Name, p.Arguments); handled {
		return content, rerr
	}

	switch p.Name {
	case "ssh_hosts":
		return s.listHosts(ctx), nil
	case "ssh_exec":
		return s.exec(ctx, p.Arguments)
	case "ssh_transfer":
		return s.transfer(ctx, p.Arguments)
	case "ssh_upload":
		return s.upload(ctx, p.Arguments)
	case "ssh_download":
		return s.download(ctx, p.Arguments)
	case "ssh_ping":
		return s.ping(ctx, p.Arguments)
	default:
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool %q", p.Name)}
	}
}

// callCatalogTool dispatches one of the 43 catalog operations to the handler
// that always served it (health, monitor, safe, ops, container/k8s/compose).
// handled is false for every other name, so the server's dispatch can
// delegate. tools/list no longer advertises these names by default, but a
// direct call with an old name keeps reaching the same handler.
func (s *Server) callCatalogTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	if content, rerr, handled := s.callHealthTool(ctx, name, raw); handled {
		return content, rerr, true
	}
	if content, rerr, handled := s.callMonitorTool(ctx, name, raw); handled {
		return content, rerr, true
	}
	if content, rerr, handled := callSafeTool(s, ctx, name, raw); handled {
		return content, rerr, true
	}
	if content, rerr, handled := s.callOpsTool(ctx, name, raw); handled {
		return content, rerr, true
	}
	if content, rerr, handled := s.callWriteOpTool(ctx, name, raw); handled {
		return content, rerr, true
	}
	if content, rerr, handled := s.callContainerTool(ctx, name, raw); handled {
		return content, rerr, true
	}
	return nil, nil, false
}

// --- tools -------------------------------------------------------------------

type hostView struct {
	Alias   string   `json:"alias"`
	User    string   `json:"user"`
	Auth    string   `json:"auth,omitempty"`
	Addr    string   `json:"addr,omitempty"`
	Elevate string   `json:"elevate,omitempty"`
	Workdir string   `json:"workdir,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Notes   string   `json:"notes,omitempty"`
	// Temporary marks a host the window opened without saving it.
	Temporary bool `json:"temporary,omitempty"`
}

func (s *Server) listHosts(ctx context.Context) any {
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{Op: proto.OpHosts, Source: proto.SourceMCP, Tool: "ssh_hosts", SessionID: s.sid})

	views := make([]hostView, 0, len(resp.Hosts))
	for _, h := range resp.Hosts {
		v := hostView{
			Alias:     h.Alias,
			User:      h.User,
			Auth:      h.Auth,
			Elevate:   h.Elevate,
			Workdir:   h.Workdir,
			Tags:      h.Tags,
			Notes:     h.Notes,
			Temporary: h.Temporary,
		}
		if s.cfg.ExposeAddr {
			v.Addr = h.Addr
		}
		views = append(views, v)
	}

	if resp.Error != nil {
		return s.renderError(resp)
	}
	return textResult(marshal(map[string]any{
		"ok":    true,
		"hosts": views,
		"count": len(views),
	}), false)
}

func (s *Server) exec(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Host     string `json:"host"`
		Command  string `json:"command"`
		Timeout  int    `json:"timeout_s"`
		Workdir  string `json:"workdir"`
		Elevate  bool   `json:"elevate"`
		Tail     bool   `json:"tail"`
		MaxBytes int64  `json:"max_bytes"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return nil, rerr
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Command) == "" {
		return usageResult("host and command are required"), nil
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpExec,
		Source:    proto.SourceMCP,
		Tool:      "ssh_exec",
		SessionID: s.sid,
		Host:      a.Host,
		Command:   []string{a.Command},
		Timeout:   a.Timeout,
		Workdir:   a.Workdir,
		Elevate:   a.Elevate,
		Tail:      a.Tail,
		MaxBytes:  a.MaxBytes,
	})
	return s.render(resp), nil
}

// transfer is ssh_transfer: the same two handlers as before, picked by
// direction. upload reads host/local/remote/mkdir/mode/verify from the same
// arguments; download reads host/remote/local/mode/verify. Both ignore the
// fields they do not use (direction included), so the raw arguments are handed
// over untouched and the result is byte-for-byte the one the old tool returned.
func (s *Server) transfer(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Host      string `json:"host"`
		Direction string `json:"direction"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return nil, rerr
	}
	switch strings.ToLower(strings.TrimSpace(a.Direction)) {
	case "upload":
		return s.upload(ctx, raw)
	case "download":
		return s.download(ctx, raw)
	case "":
		return usageResult("direction is required: \"upload\" or \"download\""), nil
	default:
		return usageResult(fmt.Sprintf("unknown direction %q: use \"upload\" or \"download\"", a.Direction)), nil
	}
}

func (s *Server) upload(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Host   string `json:"host"`
		Local  string `json:"local"`
		Remote string `json:"remote"`
		Mkdir  bool   `json:"mkdir"`
		Mode   string `json:"mode"`
		Verify bool   `json:"verify"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return nil, rerr
	}
	if a.Host == "" || a.Local == "" || a.Remote == "" {
		return usageResult("host, local and remote are required"), nil
	}
	// Retry and resume are daemon behaviour, not arguments: proto.Request is a
	// shared contract and the tool schema must not promise what the wire cannot
	// carry.
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpUpload,
		Source:    proto.SourceMCP,
		Tool:      "ssh_upload",
		SessionID: s.sid,
		Host:      a.Host,
		Local:     a.Local,
		Remote:    a.Remote,
		Mkdir:     a.Mkdir,
		Mode:      a.Mode,
		Verify:    a.Verify,
	})
	return s.render(resp), nil
}

func (s *Server) download(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Host   string `json:"host"`
		Remote string `json:"remote"`
		Local  string `json:"local"`
		Mode   string `json:"mode"`
		Verify bool   `json:"verify"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return nil, rerr
	}
	if a.Host == "" || a.Local == "" || a.Remote == "" {
		return usageResult("host, remote and local are required"), nil
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpDownload,
		Source:    proto.SourceMCP,
		Tool:      "ssh_download",
		SessionID: s.sid,
		Host:      a.Host,
		Remote:    a.Remote,
		Local:     a.Local,
		Mode:      a.Mode,
		Verify:    a.Verify,
	})
	return s.render(resp), nil
}

func (s *Server) ping(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Host    string `json:"host"`
		Timeout int    `json:"timeout_s"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return nil, rerr
	}
	if a.Host == "" {
		return usageResult("host is required"), nil
	}
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op: proto.OpPing, Source: proto.SourceMCP, Tool: "ssh_ping", SessionID: s.sid, Host: a.Host, Timeout: a.Timeout,
	})
	return s.render(resp), nil
}

// --- rendering ---------------------------------------------------------------

func (s *Server) render(resp proto.Response) any {
	if resp.Error != nil && resp.Error.Code == proto.ErrDaemonDown {
		resp.Error.Message = "the hufu-ssh agent stopped or the vault is locked. " +
			"Ask the user to unlock it (hufu-ssh starts the agent on demand). " + resp.Error.Message
	}
	// A non-zero remote exit code is a legitimate result, not a tool failure:
	// only infrastructure or policy errors set isError.
	return textResult(marshal(resp), resp.Error != nil)
}

func (s *Server) renderError(resp proto.Response) any {
	return textResult(marshal(resp), true)
}

func usageResult(msg string) any {
	body := marshal(map[string]any{
		"ok":    false,
		"error": map[string]any{"code": proto.ErrUsage, "message": msg},
	})
	return textResult(body, true)
}

func textResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}

// marshal renders compact JSON without HTML escaping so logs stay readable in
// the model's context.
func marshal(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf(`{"ok":false,"error":{"code":"internal","message":%q}}`, err.Error())
	}
	return strings.TrimRight(b.String(), "\n")
}
