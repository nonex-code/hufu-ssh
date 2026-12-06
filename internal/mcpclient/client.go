// Package mcpclient is the client half of MCP: it connects to external stdio or
// HTTP servers, discovers their tools and calls them under a timeout and a
// permission decision.
package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

const protocolVersion = "2025-06-18"

// Tool is one tool discovered from a server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Client is one MCP connection.
type Client interface {
	Initialize(ctx context.Context) error
	ListTools(ctx context.Context) ([]Tool, error)
	Call(ctx context.Context, name string, args json.RawMessage) (string, error)
	Close() error
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("mcp %d: %s", e.Code, e.Message) }

// resolveRef turns env:NAME / file:PATH into a value; a literal passes through.
func resolveRef(v string) (string, error) {
	switch {
	case strings.HasPrefix(v, "env:"):
		name := strings.TrimPrefix(v, "env:")
		val, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return val, nil
	case strings.HasPrefix(v, "file:"):
		p := strings.TrimPrefix(v, "file:")
		b, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	default:
		return v, nil
	}
}

func resolveEnv(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, item := range list {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			out = append(out, item)
			continue
		}
		rv, err := resolveRef(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out = append(out, k+"="+rv)
	}
	return out, nil
}

// ── stdio ──────────────────────────────────────────────────────────────────

type stdioClient struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	mu    sync.Mutex
	next  int
	close sync.Once
}

func newStdio(ctx context.Context, s config.MCPServer) (*stdioClient, error) {
	env, err := resolveEnv(s.Env)
	if err != nil {
		return nil, err
	}
	// Say so now instead of after a connect timeout: a missing command is the
	// most common reason an MCP server never shows up (F6.1.6).
	if _, err := exec.LookPath(s.Command); err != nil {
		return nil, fmt.Errorf("mcp server %q: command %q is not available (%v)", s.Name, s.Command, err)
	}
	cmd := exec.Command(s.Command, s.Args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Dir = s.Cwd
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = ctx
	return &stdioClient{cmd: cmd, in: in, out: bufio.NewReader(out)}, nil
}

func newPipeClient(in io.WriteCloser, out io.Reader) *stdioClient {
	return &stdioClient{in: in, out: bufio.NewReader(out)}
}

func (c *stdioClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	id := c.next
	req := rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := c.out.ReadBytes('\n')
		ch <- readResult{line, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		var resp rpcResponse
		if err := json.Unmarshal(bytes.TrimSpace(r.line), &resp); err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (c *stdioClient) notify(method string, params any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	_, err = c.in.Write(append(b, '\n'))
	return err
}

func (c *stdioClient) Initialize(ctx context.Context) error {
	_, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "hufu-ssh", "version": "dev"},
	})
	if err != nil {
		return err
	}
	return c.notify("notifications/initialized", map[string]any{})
}

func (c *stdioClient) ListTools(ctx context.Context) ([]Tool, error) {
	res, err := c.request(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (c *stdioClient) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	var a any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", err
		}
	}
	res, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": a})
	if err != nil {
		return "", err
	}
	return decodeToolResult(res)
}

func (c *stdioClient) Close() error {
	var err error
	c.close.Do(func() {
		if c.in != nil {
			_ = c.in.Close()
		}
		if c.cmd != nil {
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			_, err = c.cmd.Process.Wait()
		}
	})
	return err
}

func decodeToolResult(res json.RawMessage) (string, error) {
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, part := range out.Content {
		if part.Type == "text" {
			b.WriteString(part.Text)
		}
	}
	if out.IsError {
		return b.String(), fmt.Errorf("mcp tool error: %s", b.String())
	}
	return b.String(), nil
}

// ── HTTP ───────────────────────────────────────────────────────────────────

type httpClient struct {
	url     string
	headers map[string]string
	timeout time.Duration
	http    *http.Client
	next    int
	mu      sync.Mutex
}

func newHTTP(s config.MCPServer) (*httpClient, error) {
	headers := map[string]string{}
	for k, v := range s.Headers {
		rv, err := resolveRef(v)
		if err != nil {
			return nil, fmt.Errorf("header %s: %w", k, err)
		}
		headers[k] = rv
	}
	timeout := time.Duration(s.Timeout)
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &httpClient{url: s.URL, headers: headers, timeout: timeout, http: &http.Client{Timeout: timeout}}, nil
}

func (c *httpClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	b, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var rr rpcResponse
	if err := json.Unmarshal(body, &rr); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if rr.Error != nil {
		return nil, rr.Error
	}
	return rr.Result, nil
}

func (c *httpClient) Initialize(ctx context.Context) error {
	_, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "hufu-ssh", "version": "dev"},
	})
	return err
}

func (c *httpClient) ListTools(ctx context.Context) ([]Tool, error) {
	res, err := c.request(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (c *httpClient) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	var a any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", err
		}
	}
	res, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": a})
	if err != nil {
		return "", err
	}
	return decodeToolResult(res)
}

func (c *httpClient) Close() error { return nil }
