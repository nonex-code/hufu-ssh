package gui

// The window's read model of the vault catalogue and the writes into it.
//
// Until the window became a mux client it held *config.Config in process and
// edited it with a read-modify-write closure (agent.Config / agent.UpdateConfig).
// Now the catalogue lives with the server: config_get answers a sanitized
// snapshot the pages read from, and every edit is one config_edit request
// carrying the revision the snapshot was read at.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// errNotReady is the window's answer when an edit is asked for while no server
// connection is up. The wording is the one every guard has always shown (a
// translated string, so it reads the same on the unlock screen).
func errNotReady() error { return errors.New(tr("agent 未就绪")) }

// client is the mux client of the current server: what the in-process agent
// (a.ag) used to be. nil when the current server has no live session — a
// headless window with no registry, or a server that is not connected.
func (a *App) client() *serverClient {
	e := a.currentServer()
	if e == nil {
		return nil
	}
	if rc, ok := e.conn.(*serverClient); ok && rc.session() != nil {
		return rc
	}
	return nil
}

// config is the catalogue snapshot of the current server, or nil when the
// window has no live connection (the same "not ready yet" the agent guard used
// to express). Pages read it; nothing here sends a request.
func (a *App) config() *config.Config {
	rc := a.client()
	if rc == nil {
		return nil
	}
	return rc.Config()
}

// refreshCatalogue rereads config_get and hosts on the current connection:
// after a reconnect, or when something outside the window changed the vault
// (a test that seeded it behind the window's back).
func (a *App) refreshCatalogue() {
	rc := a.client()
	if rc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	_ = rc.loadCatalogue(ctx, a)
}

// isConfigStale reports whether err is the server refusing an edit built from
// an old revision (proto.ErrConfigStale). The window reloaded the snapshot
// beside that answer, so rebuilding the edit and sending it again applies it.
func isConfigStale(err error) bool {
	var re *remoteOpError
	return errors.As(err, &re) && re.code() == proto.ErrConfigStale
}

// call sends one request on the current server's mux connection. It is the
// replacement of the legacy one-shot client.Call, which only ever reached the
// in-process agent on the local endpoint: every page that used it (bulk exec,
// the cluster monitor and run, the container pane, the forward probe, the ops
// scripts) now follows the server in front, local or paired.
func (a *App) call(ctx context.Context, req proto.Request) proto.Response {
	return callOn(ctx, a.client(), req)
}

// callOn sends one request on a given connection rather than on the current
// server's: work that was started on one server (a cluster run, a matrix read,
// a script pane's op) finishes on that server even after the human switched the
// window to another one. A nil connection answers the same "not ready" the
// window always said.
func callOn(ctx context.Context, rc *serverClient, req proto.Request) proto.Response {
	if rc == nil {
		return proto.Response{Error: &proto.Error{Code: proto.ErrDaemonDown, Message: tr("agent 未就绪")}}
	}
	resp, err := rc.Do(ctx, req)
	if err != nil {
		return proto.Response{Error: &proto.Error{Code: proto.ErrDaemonDown, Message: err.Error()}}
	}
	return resp
}

// serverClientFor is the mux connection of one registry entry, or nil when that
// server has none (the placeholder connection of a headless window, an entry a
// test built by hand). Work that belongs to a server resolves it here once, at
// the start, and carries it: the server in front may change while it runs.
func (a *App) serverClientFor(serverID string) *serverClient {
	if e := a.serverByID(serverID); e != nil {
		if rc, ok := e.conn.(*serverClient); ok {
			return rc
		}
	}
	return nil
}

// setHosts lands the server's host list in the window. Temporary connections
// stay out of it: they are the tab strip's own, and editing or deleting a host
// that is not in the catalogue would be wrong.
func (a *App) setHosts(list []proto.HostInfo) {
	kept := make([]proto.HostInfo, 0, len(list))
	for _, h := range list {
		if !h.Temporary {
			kept = append(kept, h)
		}
	}
	a.mu.Lock()
	a.hosts = kept
	a.mu.Unlock()
}

// refreshHostList asks the server for the host list and lands it in the window
// (the hosts op; the source is the connection's, settled at hello).
func (a *App) refreshHostList(ctx context.Context, rc *serverClient) {
	resp, err := rc.Do(ctx, proto.Request{Op: proto.OpHosts})
	if err != nil || resp.Error != nil {
		return
	}
	a.setHosts(resp.Hosts)
}

// configEdit sends one config_edit to the server and reloads the catalogue
// snapshot when it landed. The edit carries the revision the snapshot was read
// at (if_rev), so an edit built from a stale catalogue is refused with
// config_stale instead of overwriting another writer's change.
func (a *App) configEdit(edit proto.ConfigEdit) error {
	_, err := a.configEditResult(edit)
	return err
}

// configEditResult is configEdit answering with the server's one-line summary
// of what changed (the actions that report counts, like the ssh config import).
func (a *App) configEditResult(edit proto.ConfigEdit) (string, error) {
	rc := a.client()
	if rc == nil {
		return "", errNotReady()
	}
	if edit.IfRev == nil {
		if rev := rc.ConfigRev(); rev != 0 {
			edit.IfRev = &rev
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: proto.OpConfigEdit, Config: &edit})
	if err != nil {
		return "", err
	}
	if resp.Error != nil {
		if resp.Error.Code == proto.ErrConfigStale {
			// The catalogue moved on (another writer saved first): reread it
			// so the next attempt starts from what is stored.
			_ = rc.loadCatalogue(ctx, a)
		}
		return "", &remoteOpError{resp: resp}
	}
	_ = rc.loadCatalogue(ctx, a)
	summary := ""
	if resp.Config != nil {
		summary = resp.Config.Summary
	}
	return summary, nil
}

// --- temporary connections (the temp_host_* ops) ---------------------------

// tempHostReply is the answer of temp_host_save / get / set_password / trust:
// the alias the record lives under and its sanitized spec.
type tempHostReply struct {
	Alias  string          `json:"alias"`
	Exists bool            `json:"exists"`
	Host   json.RawMessage `json:"host"`
}

// tempHostCall sends one temp_host_* op with its JSON arguments and returns
// the temporary record it answered with (nil when the server says it does not
// exist — temp_host_get answers that as exists:false, not as an error).
func (a *App) tempHostCall(op string, args any) (*config.Host, string, error) {
	rc := a.client()
	if rc == nil {
		return nil, "", errNotReady()
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: op, Args: raw})
	if err != nil {
		return nil, "", err
	}
	if resp.Error != nil {
		return nil, "", errors.New(resp.Error.Message)
	}
	var r tempHostReply
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &r); err != nil {
			return nil, "", err
		}
	}
	if !r.Exists || len(r.Host) == 0 || string(r.Host) == "null" {
		return nil, r.Alias, nil
	}
	var h config.Host
	if err := json.Unmarshal(r.Host, &h); err != nil {
		return nil, r.Alias, err
	}
	return &h, r.Alias, nil
}

// registerTempHost records a connection the human typed without saving it and
// answers the alias the server gave it (a suffix when the name is taken) plus
// the record as the server prepared it (default port, TOFU host key, resolved
// references).
func (a *App) registerTempHost(alias string, h *config.Host) (*config.Host, string, error) {
	spec, err := json.Marshal(h)
	if err != nil {
		return nil, "", err
	}
	got, name, err := a.tempHostCall(proto.OpTempHostSave, map[string]any{
		"alias": alias, "host": json.RawMessage(spec),
	})
	if err != nil {
		return nil, "", err
	}
	if name == "" {
		name = alias
	}
	return got, name, nil
}

// tempHostSpec is the temporary record behind an alias, or nil.
func (a *App) tempHostSpec(alias string) *config.Host {
	h, _, err := a.tempHostCall(proto.OpTempHostGet, map[string]any{"alias": alias})
	if err != nil {
		return nil
	}
	return h
}

// forgetTempHost drops a temporary connection from the server (idempotent).
func (a *App) forgetTempHost(alias string) {
	_, _, _ = a.tempHostCall(proto.OpTempHostForget, map[string]any{"alias": alias})
}

// setTempHostPassword replaces a temporary connection's password in the
// server's memory and answers the replaced spec.
func (a *App) setTempHostPassword(alias, pw string) (*config.Host, error) {
	h, _, err := a.tempHostCall(proto.OpTempHostSetPassword, map[string]any{"alias": alias, "password": pw})
	return h, err
}

// trustTempHostKey pins a temporary connection's host key in the server's
// memory and answers the replaced spec.
func (a *App) trustTempHostKey(alias, fingerprint string) (*config.Host, error) {
	h, _, err := a.tempHostCall(proto.OpTempHostTrust, map[string]any{"alias": alias, "fingerprint": fingerprint})
	return h, err
}

// --- host_test / vault_passwd ----------------------------------------------

// pinHostKey pins a saved host's host key (the fingerprint dialog's 信任): one
// host_save carrying host_key (G2).
func (a *App) pinHostKey(alias, fingerprint string) error {
	if strings.TrimSpace(alias) == "" || strings.TrimSpace(fingerprint) == "" {
		return errors.New("pinHostKey needs alias and fingerprint")
	}
	return a.configEdit(proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: alias, From: alias,
		Host: &proto.HostEdit{HostKey: strings.TrimSpace(fingerprint)},
	})
}

// testHostOp dials an unsaved draft host on the server (the connection form's
// 测试连接). It is not ping: ping runs a command over a saved host's session
// channel, while host_test dials the draft (TCP, host key, authentication) and
// answers the code of whatever failed.
func (a *App) testHost(alias string, h *config.Host) error {
	rc := a.client()
	if rc == nil {
		return errNotReady()
	}
	spec, err := json.Marshal(h)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"alias": alias, "host": json.RawMessage(spec)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: proto.OpHostTest, Args: raw})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return &remoteOpError{resp: resp}
	}
	return nil
}

// changeVaultPassword re-seals the vault under a new master passphrase through
// the server that holds it (vault_passwd). Neither passphrase is logged, kept
// or echoed back.
func (a *App) changeVaultPassword(old, next string) error {
	rc := a.client()
	if rc == nil {
		return errNotReady()
	}
	raw, err := json.Marshal(map[string]string{"old": old, "new": next})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: raw})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(humanOpMessage(resp.Error.Message))
	}
	return nil
}

// remoteOpError carries a server's Error payload as a Go error whose text is
// the server's own message: the failure panes already word the code, so this
// keeps the message and the code apart for the callers that want both.
type remoteOpError struct {
	resp proto.Response
}

func (e *remoteOpError) Error() string {
	if e.resp.Error == nil {
		return ""
	}
	return e.resp.Error.Message
}

// code is the protocol error code the server answered with.
func (e *remoteOpError) code() string {
	if e.resp.Error == nil {
		return ""
	}
	return e.resp.Error.Code
}

// humanOpMessage maps the server's wording for a wrong current passphrase onto
// the one humanError has always shown.
func humanOpMessage(msg string) string {
	if strings.Contains(msg, "wrong current master passphrase") ||
		strings.Contains(msg, "wrong master password") {
		return "wrong master password"
	}
	return msg
}
