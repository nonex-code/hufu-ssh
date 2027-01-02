package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// The pairing client's timeouts and ceiling: a pairing connection is one short
// exchange, so nothing here may hang or read unbounded input.
const (
	pairDialTimeout   = 10 * time.Second
	pairReadTimeout   = 15 * time.Second
	maxPairReplyBytes = 64 << 10
)

// clientServer is one entry of ~/.hufu-ssh/servers.json: a server this device
// has paired with and the pin it pinned on pairing. The TLS dial of the normal
// client reads Addr and Pin from here.
type clientServer struct {
	Addr       string    `json:"addr"`
	Pin        string    `json:"pin"`
	ServerID   string    `json:"server_id,omitempty"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name,omitempty"`
	Kind       string    `json:"kind,omitempty"`
	Caps       []string  `json:"caps,omitempty"`
	PairedAt   time.Time `json:"paired_at"`
}

// clientServersFile is servers.json (0600).
type clientServersFile struct {
	Schema  int            `json:"schema"`
	Servers []clientServer `json:"servers"`
}

func serversPath(dir string) string { return filepath.Join(dir, clientServers) }

func loadServers(dir string) (clientServersFile, error) {
	out := clientServersFile{Schema: 1}
	b, err := os.ReadFile(serversPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return clientServersFile{Schema: 1}, fmt.Errorf("%s: %w", clientServers, err)
	}
	return out, nil
}

// upsertServer records one paired server, replacing the entry with the same
// address so re-pairing a server does not leave a stale pin behind.
func upsertServer(dir string, e clientServer) error {
	sf, err := loadServers(dir)
	if err != nil {
		return err
	}
	replaced := false
	for i := range sf.Servers {
		if sf.Servers[i].Addr == e.Addr {
			sf.Servers[i] = e
			replaced = true
			break
		}
	}
	if !replaced {
		sf.Servers = append(sf.Servers, e)
	}
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(serversPath(dir), append(b, '\n'), 0o600)
}

// pairRequest is the one NDJSON line a pairing client sends: the device it
// wants to become (name is a hint; the invitation decides name/kind/caps), its
// fresh Ed25519 public key, and the one-time secret from the pairing URL.
type pairRequest struct {
	Op     string `json:"op"`
	Device struct {
		Name   string `json:"name,omitempty"`
		PubKey string `json:"pubkey"` // "ed25519:<base64(raw 32 bytes)>"
	} `json:"device"`
	Secret string `json:"secret"`
}

// pairReply is the server's answer to a pair request.
type pairReply struct {
	OK         bool         `json:"ok"`
	DeviceID   string       `json:"device_id,omitempty"`
	DeviceName string       `json:"device_name,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Caps       []string     `json:"caps,omitempty"`
	ServerID   string       `json:"server_id,omitempty"`
	Error      *proto.Error `json:"error,omitempty"`
}

// connectOut is the JSON answer of "hufu-ssh connect".
type connectOut struct {
	OK     bool `json:"ok"`
	Server struct {
		Addr string `json:"addr"`
		Pin  string `json:"pin"`
		ID   string `json:"id,omitempty"`
	} `json:"server"`
	Device struct {
		ID   string `json:"id"`
		Name string `json:"name,omitempty"`
	} `json:"device"`
	Saved struct {
		DeviceKey string `json:"device_key"`
		Servers   string `json:"servers_file"`
	} `json:"saved"`
}

// pairError carries a protocol error code so the CLI can map it onto the
// stable exit-code table.
type pairError struct {
	Code    string
	Message string
}

func (e *pairError) Error() string { return e.Message }

// pairFragment returns the secret fragment of a pairing URL (the part after
// '#'), which is what the pair request sends and the pending record hashes.
func pairFragment(raw string) string {
	if i := strings.Index(raw, "#"); i >= 0 {
		return strings.TrimSpace(raw[i+1:])
	}
	return ""
}

// runConnect redeems a pairing URL: it pins the server by the fingerprint in
// the URL, sends the pair request with a freshly generated device key, and on
// success writes device.key (0600) and servers.json (0600) into dir.
func runConnect(dir, rawURL, deviceName string, now time.Time) (connectOut, error) {
	var out connectOut
	p, err := serverauth.DecodePairURL(rawURL)
	if err != nil {
		return out, &pairError{Code: proto.ErrUsage, Message: err.Error()}
	}
	fragment := pairFragment(rawURL)
	if fragment == "" {
		return out, &pairError{Code: proto.ErrUsage, Message: "the pairing URL carries no secret"}
	}
	pub, priv, err := serverauth.GenerateServerKey()
	if err != nil {
		return out, &pairError{Code: proto.ErrInternal, Message: err.Error()}
	}

	dialer := &net.Dialer{Timeout: pairDialTimeout}
	conn, err := tls.DialWithDialer(dialer, "tcp", p.Addr(), serverauth.PairClientTLSConfig(p.Pin))
	if err != nil {
		if errors.Is(err, serverauth.ErrPinMismatch) {
			return out, &pairError{Code: proto.ErrHostKey, Message: err.Error()}
		}
		return out, &pairError{Code: proto.ErrConnect, Message: fmt.Sprintf("dial %s: %v", p.Addr(), err)}
	}
	defer conn.Close()
	_ = conn.SetDeadline(now.Add(pairReadTimeout))

	req := pairRequest{Op: "pair", Secret: fragment}
	req.Device.Name = strings.TrimSpace(deviceName)
	req.Device.PubKey = "ed25519:" + base64.StdEncoding.EncodeToString(pub)
	line, err := json.Marshal(req)
	if err != nil {
		return out, &pairError{Code: proto.ErrInternal, Message: err.Error()}
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return out, &pairError{Code: proto.ErrConnect, Message: "send pair request: " + err.Error()}
	}
	rd := bufio.NewReaderSize(conn, maxPairReplyBytes)
	reply, err := rd.ReadBytes('\n')
	if err != nil && len(reply) == 0 {
		return out, &pairError{Code: proto.ErrConnect, Message: "read pair reply: " + err.Error()}
	}
	var rep pairReply
	if err := json.Unmarshal(reply, &rep); err != nil {
		return out, &pairError{Code: proto.ErrConnect, Message: "pair reply is not JSON: " + err.Error()}
	}
	if !rep.OK {
		code := proto.ErrAuth
		msg := "the server refused the pairing"
		if rep.Error != nil {
			if rep.Error.Code != "" {
				code = rep.Error.Code
			}
			if rep.Error.Message != "" {
				msg = rep.Error.Message
			}
		}
		return out, &pairError{Code: code, Message: msg}
	}
	if strings.TrimSpace(rep.DeviceID) == "" {
		return out, &pairError{Code: proto.ErrConnect, Message: "the pair reply carries no device_id"}
	}

	// Only now, with the server's acceptance in hand, is the device key
	// written: a failed pairing leaves nothing behind.
	keyPath := filepath.Join(dir, deviceKeyName)
	if err := serverauth.SaveServerKey(keyPath, priv); err != nil {
		return out, &pairError{Code: proto.ErrConfig, Message: "save device key: " + err.Error()}
	}
	entry := clientServer{
		Addr:       p.Addr(),
		Pin:        p.Fingerprint(),
		ServerID:   rep.ServerID,
		DeviceID:   rep.DeviceID,
		DeviceName: rep.DeviceName,
		Kind:       rep.Kind,
		Caps:       rep.Caps,
		PairedAt:   now.UTC(),
	}
	if entry.DeviceName == "" {
		entry.DeviceName = req.Device.Name
	}
	if err := upsertServer(dir, entry); err != nil {
		return out, &pairError{Code: proto.ErrConfig, Message: "save " + clientServers + ": " + err.Error()}
	}

	out.OK = true
	out.Server.Addr = p.Addr()
	out.Server.Pin = p.Fingerprint()
	out.Server.ID = rep.ServerID
	out.Device.ID = rep.DeviceID
	out.Device.Name = entry.DeviceName
	out.Saved.DeviceKey = keyPath
	out.Saved.Servers = serversPath(dir)
	return out, nil
}

// pairPubKeyString is how a device public key is written in a pair request;
// it is also what the server stores in server.json's devices[].pubkey.
func pairPubKeyString(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(pub)
}
