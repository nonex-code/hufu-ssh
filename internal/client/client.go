// Package client is everything an AI is allowed to see: it turns a high level
// intent into a proto.Request, ships it to the daemon, and prints the reply.
// It contains no credential handling whatsoever.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Call sends one request to the daemon. An empty source means the human CLI:
// AI, MCP and GUI entry points set their own source explicitly.
func Call(ctx context.Context, ep ipc.Endpoint, req proto.Request) proto.Response {
	if req.Source == "" {
		req.Source = proto.SourceCLI
	}
	resp, err := ipc.RoundTrip(ctx, ep, req)
	if err != nil {
		return proto.Response{
			OK:     false,
			Action: req.Op,
			Host:   req.Host,
			Error: &proto.Error{
				Code:    transportErrorCode(err),
				Message: fmt.Sprintf("%v (endpoint %s)", err, ep),
				Host:    req.Host,
			},
		}
	}
	if resp.Action == "" {
		resp.Action = req.Op
	}
	if resp.Host == "" {
		resp.Host = req.Host
	}
	return resp
}

// transportErrorCode turns a transport failure into the protocol error code.
// A server that answered and refused us is not a missing daemon: pin mismatch,
// a revoked device or a hello refusal is an auth failure (exit 2), and a server
// that refused our protocol version is unsupported (exit 1), not
// daemon_unavailable (exit 6).
func transportErrorCode(err error) string {
	switch {
	case errors.Is(err, ipc.ErrAuthFailed):
		return proto.ErrAuth
	case errors.Is(err, ipc.ErrVersionMismatch):
		return proto.ErrUnsupported
	}
	return proto.ErrDaemonDown
}

// Print emits a single JSON line, unescaped, so logs containing <>& stay
// readable. stdout carries data only; diagnostics go to stderr.
func Print(w io.Writer, resp proto.Response) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(resp)
}
