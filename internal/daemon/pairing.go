package daemon

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// DeviceLedger is the in-memory view of server.json devices[] used to resolve
// a client certificate to a paired device. It is shared with the pairing
// handler, so a device that has just paired is accepted on its next connection
// without a restart.
type DeviceLedger struct {
	mu      sync.RWMutex
	devices map[string]serverauth.Device // keyed by the raw 32-byte public key
	// dir, when set, is the data directory holding server.json. Lookup re-reads
	// the file on every handshake, so `server device revoke` (which only edits
	// the file) takes effect on the very next connection — no restart. The
	// file is small; one read per mTLS handshake is nothing next to the
	// exchange it guards.
	dir string
}

// NewDeviceLedger builds a ledger from the trusted server.json entries, skipping
// revoked devices (a revoked device must not authenticate) and entries whose
// key does not parse.
// NewDeviceLedger builds a ledger from the trusted server.json entries, skipping
// revoked devices (a revoked device must not authenticate) and entries whose
// key does not parse. dir is the data directory a later Lookup re-reads
// server.json from; "" keeps the initial snapshot only.
func NewDeviceLedger(dir string, entries []servconf.Device) *DeviceLedger {
	l := &DeviceLedger{devices: map[string]serverauth.Device{}, dir: dir}
	l.replaceLocked(entries)
	return l
}

// replaceLocked rebuilds the map from server.json entries. Callers hold l.mu.
func (l *DeviceLedger) replaceLocked(entries []servconf.Device) {
	next := make(map[string]serverauth.Device, len(entries))
	for _, d := range entries {
		if d.Revoked {
			continue
		}
		pub, ok := ParseDevicePubKey(d.PubKey)
		if !ok {
			continue
		}
		next[string(pub)] = serverauth.Device{ID: d.ID, Name: d.Name, Kind: d.Kind, Caps: d.Caps}
	}
	l.devices = next
}

// refresh re-reads server.json when the ledger has a directory. A file that
// cannot be read or is not trusted empties the ledger: fail closed.
func (l *DeviceLedger) refresh() {
	if l.dir == "" {
		return
	}
	load, err := servconf.LoadServer(l.dir)
	if err != nil {
		l.mu.Lock()
		l.devices = map[string]serverauth.Device{}
		l.mu.Unlock()
		return
	}
	l.mu.Lock()
	l.replaceLocked(load.TrustedDevices())
	l.mu.Unlock()
}

// Add records one newly paired device.
func (l *DeviceLedger) Add(pub ed25519.PublicKey, d serverauth.Device) {
	l.mu.Lock()
	if l.devices == nil {
		l.devices = map[string]serverauth.Device{}
	}
	l.devices[string(pub)] = d
	l.mu.Unlock()
}

// Lookup resolves a client certificate's Ed25519 key to a paired device. It
// re-reads server.json first, so a device revoked (or added) by editing the
// file is seen at the next handshake.
func (l *DeviceLedger) Lookup(pub ed25519.PublicKey) (serverauth.Device, bool) {
	l.refresh()
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, ok := l.devices[string(pub)]
	return d, ok
}

// ByID resolves a device by its id. It re-reads server.json first, so a
// revoke takes effect immediately, and it includes entries that hold no usable
// public key — a browser device authenticated by a web token has none, and the
// mTLS Lookup skips it. A revoked device is reported as not found.
func (l *DeviceLedger) ByID(id string) (serverauth.Device, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return serverauth.Device{}, false
	}
	if l.dir != "" {
		load, err := servconf.LoadServer(l.dir)
		if err != nil {
			return serverauth.Device{}, false
		}
		for _, d := range load.TrustedDevices() {
			if d.ID == id && !d.Revoked {
				return serverauth.Device{ID: d.ID, Name: d.Name, Kind: d.Kind, Caps: append([]string(nil), d.Caps...)}, true
			}
		}
		return serverauth.Device{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, d := range l.devices {
		if d.ID == id {
			return d, true
		}
	}
	return serverauth.Device{}, false
}

// ParseDevicePubKey reads a device's Ed25519 public key from the string the
// pairing protocol uses: "ed25519:<base64 of the raw 32 bytes>" (the form
// `hufu-ssh connect` sends and server.json stores). A bare base64/hex key and
// a PEM PKIX key are accepted too, so an operator-edited ledger still loads.
func ParseDevicePubKey(s string) (ed25519.PublicKey, bool) {
	s = strings.TrimSpace(s)
	trimmed := strings.TrimPrefix(s, "ed25519:")
	if strings.HasPrefix(trimmed, "-----BEGIN") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, false
		}
		if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
			if ed, ok := pub.(ed25519.PublicKey); ok {
				return ed, true
			}
		}
		return nil, false
	}
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), true
	}
	if raw, err := hex.DecodeString(trimmed); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), true
	}
	return nil, false
}

// pairRequestLine is what `hufu-ssh connect` sends on a pairing connection:
// one JSON object, no id, no hello — the connection has no device identity yet.
type pairRequestLine struct {
	Op     string `json:"op"`
	Device struct {
		Name   string `json:"name,omitempty"`
		PubKey string `json:"pubkey"`
	} `json:"device"`
	Secret string `json:"secret"`
}

// pairReplyLine is the one-line JSON answer the pairing client reads.
type pairReplyLine struct {
	OK         bool         `json:"ok"`
	DeviceID   string       `json:"device_id,omitempty"`
	DeviceName string       `json:"device_name,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Caps       []string     `json:"caps,omitempty"`
	ServerID   string       `json:"server_id,omitempty"`
	Error      *proto.Error `json:"error,omitempty"`
}

// servePair answers a pairing request: the device presents the one-time secret
// from the pairing URL and its fresh public key; the server redeems the
// invitation issued by `hufu-ssh server pair` (pair-pending.json), records the
// device in server.json and lets it connect. It is reachable only on the
// network transport and only over TLS.
func (s *Server) servePair(conn net.Conn, raw json.RawMessage, writeMu *sync.Mutex) {
	reply := s.pairDevice(raw)
	writeMu.Lock()
	enc := json.NewEncoder(conn)
	enc.SetEscapeHTML(false)
	err := enc.Encode(reply)
	writeMu.Unlock()
	if err != nil {
		s.serverLogEvent(logWarn, "daemon", "", "write pair reply", "err", err)
	}
}

func (s *Server) pairDevice(raw json.RawMessage) pairReplyLine {
	fail := func(code, msg string) pairReplyLine {
		return pairReplyLine{OK: false, Error: &proto.Error{Code: code, Message: msg}}
	}
	if s.net == nil || s.net.DataDir == "" || s.net.Ledger == nil {
		return fail(proto.ErrUnsupported, "pairing is not enabled on this server")
	}
	var req pairRequestLine
	if err := json.Unmarshal(raw, &req); err != nil {
		return fail(proto.ErrUsage, "malformed pair request")
	}
	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		return fail(proto.ErrUsage, "the pair request carries no secret")
	}
	pub, pubOK := ParseDevicePubKey(req.Device.PubKey)
	if !pubOK {
		return fail(proto.ErrUsage, "device.pubkey must be ed25519:<base64 of the 32-byte key>")
	}
	pending, ok, err := pairing.Redeem(s.net.DataDir, secret, time.Now())
	if err != nil {
		return fail(proto.ErrInternal, err.Error())
	}
	if !ok {
		s.audit.write(auditEntry{Time: time.Now().UTC().Format(time.RFC3339Nano), Op: "pair",
			Actor: "human", Source: proto.SourceTLS, OK: false, ErrorCode: proto.ErrAuth,
			Detail: "pairing secret is unknown or expired"})
		return fail(proto.ErrAuth, "the pairing secret is unknown or expired (ask for a new pairing URL)")
	}
	if err := serverauth.ValidateCaps(pending.Kind, pending.Caps); err != nil {
		return fail(proto.ErrBlocked, err.Error())
	}
	load, err := servconf.LoadServer(s.net.DataDir)
	if err != nil {
		return fail(proto.ErrInternal, err.Error())
	}
	if !load.PermOK {
		return fail(proto.ErrBlocked, "server.json is not trusted (its mode must be 0600): refusing to add a device")
	}
	srv := load.Server
	if srv == nil {
		return fail(proto.ErrInternal, "server.json is missing: start the server once before pairing")
	}
	dev := servconf.Device{
		ID:      "dev-" + newID()[:12],
		Name:    pending.Name,
		Kind:    pending.Kind,
		PubKey:  strings.TrimSpace(req.Device.PubKey),
		Caps:    pending.Caps,
		Created: time.Now().UTC(),
	}
	srv.Devices = append(srv.Devices, dev)
	if err := servconf.SaveServer(s.net.DataDir, srv); err != nil {
		return fail(proto.ErrInternal, "save server.json: "+err.Error())
	}
	s.net.Ledger.Add(pub, serverauth.Device{ID: dev.ID, Name: dev.Name, Kind: dev.Kind, Caps: dev.Caps})
	s.audit.write(auditEntry{Time: time.Now().UTC().Format(time.RFC3339Nano), Op: "pair",
		Actor: "human", Source: proto.SourceTLS, OK: true,
		Detail: fmt.Sprintf("paired device %s (%s, %s)", dev.Name, dev.ID, dev.Kind)})
	s.serverLogEvent(logInfo, "daemon", "", "device paired", "device", dev.Name, "id", dev.ID, "kind", dev.Kind)
	return pairReplyLine{OK: true, DeviceID: dev.ID, DeviceName: dev.Name, Kind: dev.Kind,
		Caps: dev.Caps, ServerID: srv.ServerID}
}
