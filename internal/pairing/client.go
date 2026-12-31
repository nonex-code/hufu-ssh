package pairing

import (
	"bufio"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// This file is the pairing client: the device side of the pairing protocol.
// "hufu-ssh connect" and the window's 服务端 page both redeem a pairing URL
// through PairClient, so the CLI and the GUI keep one definition of what
// pairing writes (device.key, then servers.json) and of what it reports.

// The pairing client's timeouts and ceiling: a pairing connection is one short
// exchange, so nothing here may hang or read unbounded input.
const (
	pairDialTimeout   = 10 * time.Second
	pairReadTimeout   = 15 * time.Second
	maxPairReplyBytes = 64 << 10
)

// Error carries a protocol error code so the caller can map it onto the
// stable exit-code table (the CLI) or show the server's own words (the window).
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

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

// PairFragment returns the secret fragment of a pairing URL (the part after
// '#'), which is what the pair request sends and the pending record hashes.
func PairFragment(raw string) string {
	if i := strings.Index(raw, "#"); i >= 0 {
		return strings.TrimSpace(raw[i+1:])
	}
	return ""
}

// pairPubKeyString is how a device public key is written in a pair request;
// it is also what the server stores in server.json's devices[].pubkey.
func pairPubKeyString(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(pub)
}

// PairClient redeems a pairing URL on the device: it pins the server by the
// fingerprint in the URL, sends the pair request with a freshly generated
// device key, and on success writes device.key (0600) and servers.json (0600)
// into dir. The returned Server is the entry that went into servers.json.
//
// A refused or failed pairing leaves nothing behind: the device key is written
// only once the server's acceptance is in hand.
func PairClient(dir, rawURL, deviceName string, now time.Time) (Server, error) {
	p, err := serverauth.DecodePairURL(rawURL)
	if err != nil {
		return Server{}, &Error{Code: proto.ErrUsage, Message: err.Error()}
	}
	fragment := PairFragment(rawURL)
	if fragment == "" {
		return Server{}, &Error{Code: proto.ErrUsage, Message: "the pairing URL carries no secret"}
	}
	pub, priv, err := serverauth.GenerateServerKey()
	if err != nil {
		return Server{}, &Error{Code: proto.ErrInternal, Message: err.Error()}
	}

	dialer := &net.Dialer{Timeout: pairDialTimeout}
	conn, err := tls.DialWithDialer(dialer, "tcp", p.Addr(), serverauth.PairClientTLSConfig(p.Pin))
	if err != nil {
		if errors.Is(err, serverauth.ErrPinMismatch) {
			return Server{}, &Error{Code: proto.ErrHostKey, Message: err.Error()}
		}
		return Server{}, &Error{Code: proto.ErrConnect, Message: fmt.Sprintf("dial %s: %v", p.Addr(), err)}
	}
	defer conn.Close()
	_ = conn.SetDeadline(now.Add(pairReadTimeout))

	req := pairRequest{Op: "pair", Secret: fragment}
	req.Device.Name = strings.TrimSpace(deviceName)
	req.Device.PubKey = pairPubKeyString(pub)
	line, err := json.Marshal(req)
	if err != nil {
		return Server{}, &Error{Code: proto.ErrInternal, Message: err.Error()}
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return Server{}, &Error{Code: proto.ErrConnect, Message: "send pair request: " + err.Error()}
	}
	rd := bufio.NewReaderSize(conn, maxPairReplyBytes)
	reply, err := rd.ReadBytes('\n')
	if err != nil && len(reply) == 0 {
		return Server{}, &Error{Code: proto.ErrConnect, Message: "read pair reply: " + err.Error()}
	}
	var rep pairReply
	if err := json.Unmarshal(reply, &rep); err != nil {
		return Server{}, &Error{Code: proto.ErrConnect, Message: "pair reply is not JSON: " + err.Error()}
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
		return Server{}, &Error{Code: code, Message: msg}
	}
	if strings.TrimSpace(rep.DeviceID) == "" {
		return Server{}, &Error{Code: proto.ErrConnect, Message: "the pair reply carries no device_id"}
	}

	// Only now, with the server's acceptance in hand, is the device key
	// written: a failed pairing leaves nothing behind.
	keyPath := DeviceKeyPath(dir)
	if err := serverauth.SaveServerKey(keyPath, priv); err != nil {
		return Server{}, &Error{Code: proto.ErrConfig, Message: "save device key: " + err.Error()}
	}
	entry := Server{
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
	if err := UpsertServer(dir, entry); err != nil {
		return Server{}, &Error{Code: proto.ErrConfig, Message: "save " + FileNameServers + ": " + err.Error()}
	}
	return entry, nil
}

// RemoveServer forgets the paired server at addr: it drops the entry from
// servers.json and writes the file back atomically (what 解除配对 in the
// window does). An address that is not on file leaves the file untouched.
func RemoveServer(dir, addr string) error {
	sf, err := LoadServers(dir)
	if err != nil {
		return err
	}
	kept := make([]Server, 0, len(sf.Servers))
	removed := false
	for _, s := range sf.Servers {
		if s.Addr == addr {
			removed = true
			continue
		}
		kept = append(kept, s)
	}
	if !removed {
		return nil
	}
	sf.Servers = kept
	sf.Schema = Schema
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(ServersPath(dir), append(b, '\n'), fileMode)
}
