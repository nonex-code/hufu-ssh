package gui

// Host-list loading lives here so A2 can grow multi-select, tags and filtering
// without touching the window shell. app.go only registers the result.

import (
	"context"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// bootstrapInfo asks the freshly started agent for its host list and works out
// where its audit log lives.
func (a *App) bootstrapInfo(ctx context.Context, ag *agent.Agent) ([]proto.HostInfo, string) {
	select {
	case <-ag.Ready():
	case <-time.After(5 * time.Second):
		return nil, ""
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp := client.Call(pingCtx, a.opts.Endpoint, proto.Request{Op: proto.OpHosts, Source: proto.SourceGUI})

	audit := ag.Config().Defaults.AuditLog
	if audit == "" {
		if p, err := appdir.AuditLogPath(); err == nil {
			audit = p
		}
	}
	return resp.Hosts, audit
}
