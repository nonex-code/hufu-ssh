package daemon

// device_list / device_revoke: the paired-device ledger that lives in
// server.json (the same file `hufu-ssh server device list|revoke` reads and
// writes). A server that serves the window and the browser needs the device
// page to reach the ledger over the mux path too.
//
// Both are admin and human-only (the capability gate checked): a machine
// device may never list or revoke other devices. device_revoke passes the
// approval gate as well — revoking a paired device cuts somebody off — and its
// revocation takes effect at that device's next handshake, because the ledger
// re-reads server.json on every Lookup.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
)

// deviceLedgerDir is the directory holding server.json: the network options'
// data directory when the server has one, else the vault's directory (the same
// place serve puts server.json), else the app directory.
func (s *Server) deviceLedgerDir() string {
	if s.net != nil && strings.TrimSpace(s.net.DataDir) != "" {
		return s.net.DataDir
	}
	if strings.TrimSpace(s.vaultPath) != "" {
		return filepath.Dir(s.vaultPath)
	}
	if dir, err := appdir.Dir(); err == nil {
		return dir
	}
	return ""
}

// deviceListRow is one device as device_list returns it. The public key is
// deliberately absent: it is long, carries no information the page shows, and
// never needs to leave the ledger.
type deviceListRow struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Kind     string     `json:"kind"`
	Caps     []string   `json:"caps"`
	Created  time.Time  `json:"created"`
	Revoked  bool       `json:"revoked"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	// WebToken is true when the device has a browser bearer token on file
	// (web-tokens.json): the row says a browser can reach it, never the token.
	WebToken bool `json:"web_token,omitempty"`
}

// handleDeviceOp answers device_list and device_revoke.
func (s *Server) handleDeviceOp(ctx context.Context, req proto.Request) proto.Response {
	dir := s.deviceLedgerDir()
	if dir == "" {
		return fail(proto.ErrConfig, "no data directory to read server.json from", req.Host)
	}
	switch req.Op {
	case proto.OpDeviceList:
		return s.deviceList(dir, req)
	case proto.OpDeviceRevoke:
		return s.deviceRevoke(ctx, dir, req)
	}
	return fail(proto.ErrUnsupported, "unknown device op", req.Host)
}

// deviceList answers device_list: the ledger rows and the last-seen times from
// server-state.json. A ledger whose permissions cannot be trusted lists
// nothing and carries the reason in warning (the same rule the CLI applies).
func (s *Server) deviceList(dir string, req proto.Request) proto.Response {
	sl, err := servconf.LoadServer(dir)
	if err != nil {
		return fail(proto.ErrConfig, "device_list: "+err.Error(), req.Host)
	}
	rows := []deviceListRow{}
	if sl.Exists {
		state, _ := servconf.LoadState(dir) // best effort: missing or corrupt is not an error
		webtokens := s.webTokenDevices()
		for _, d := range sl.TrustedDevices() {
			row := deviceListRow{
				ID: d.ID, Name: d.Name, Kind: d.Kind,
				Caps: append([]string(nil), d.Caps...), Created: d.Created, Revoked: d.Revoked,
				WebToken: webtokens[d.ID],
			}
			if row.Caps == nil {
				row.Caps = []string{}
			}
			if ds := state.Device(d.ID); ds.LastSeen != nil {
				t := ds.LastSeen.UTC()
				row.LastSeen = &t
			}
			rows = append(rows, row)
		}
	}
	data, err := json.Marshal(map[string]any{
		"devices": rows,
		"warning": sl.Warning,
	})
	if err != nil {
		return fail(proto.ErrInternal, "device_list: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Data: data}
}

// deviceRevoke marks one device revoked in server.json. The entry stays in the
// ledger so the audit trail can still name it; the next handshake refuses it
// because the ledger lookup no longer yields a device.
func (s *Server) deviceRevoke(ctx context.Context, dir string, req proto.Request) proto.Response {
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(req.Args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
		return fail(proto.ErrUsage, "device_revoke needs id (from device_list)", req.Host)
	}
	id := strings.TrimSpace(a.ID)
	sl, err := servconf.LoadServer(dir)
	if err != nil {
		return fail(proto.ErrConfig, "device_revoke: "+err.Error(), req.Host)
	}
	if !sl.Exists || sl.Server == nil {
		return fail(proto.ErrConfig, servconf.ServerFileName+" does not exist yet: no device was ever paired", req.Host)
	}
	if !sl.PermOK {
		msg := "server.json permissions are not trusted"
		if sl.Warning != "" {
			msg += ": " + sl.Warning
		}
		return fail(proto.ErrBlocked, msg+"; refusing to rewrite the ledger", req.Host)
	}
	idx := -1
	for i := range sl.Server.Devices {
		if sl.Server.Devices[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fail(proto.ErrUsage, fmt.Sprintf("unknown device %q", id), req.Host)
	}
	already := sl.Server.Devices[idx].Revoked
	if already {
		data, _ := json.Marshal(map[string]any{"id": id, "already": true})
		return proto.Response{OK: true, Host: req.Host, Data: data}
	}
	// Revoking a paired device is a change somebody should answer for.
	target := "device:" + id
	approval, denied := s.gate(ctx, &config.Host{Alias: target}, proto.Approval{
		Op:      proto.OpDeviceRevoke,
		Command: "revoke device " + id + " (" + sl.Server.Devices[idx].Name + ")",
		Source:  sourceFor(ctx, req),
	}, gateForce(req, false), sourceFor(ctx, req))
	if denied != nil {
		return *denied
	}
	sl.Server.Devices[idx].Revoked = true
	if err := servconf.SaveServer(dir, sl.Server); err != nil {
		if errors.Is(err, servconf.ErrSchemaTooNew) || errors.Is(err, servconf.ErrSchemaUnknown) {
			return fail(proto.ErrConfig, "device_revoke: "+err.Error(), req.Host)
		}
		return fail(proto.ErrConfig, "device_revoke: "+err.Error(), req.Host)
	}
	// A browser token of this device dies with it (best effort: the ledger
	// already refuses the device, so a token left behind would still fail).
	s.revokeWebToken(id)
	data, _ := json.Marshal(map[string]any{"id": id, "already": false})
	resp := proto.Response{OK: true, Host: req.Host, Approval: approval, Data: data}
	return resp
}
