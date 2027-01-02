package main

// The pairing and device CLI: "hufu-ssh server pair", "hufu-ssh server device
// list|revoke" and "hufu-ssh connect <pair-url>". They are the operator's side
// of the pairing protocol (design round #121): the server owner invites a
// device with a one-time secret and a pin, the device redeems it over TLS and
// walks away with its own key and the server's pin.
//
// Nothing here runs a server: the accept loop belongs to internal/daemon (the
// pair request is answered there). These commands only write and read the
// files the two sides share: server.key / server.json / pair-pending.json on
// the server, device.key / servers.json on the client.

import (
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// deviceKeyName is this device's own key file inside the data directory. The
// pairing files (pair-pending.json, servers.json) belong to internal/pairing.
const deviceKeyName = "device.key"

// pairDeviceOut is the device block of "server pair". It is also the shape the
// pair request carries, minus the capabilities: those are decided on the
// server (see pairPending).
type pairDeviceOut struct {
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Caps []string `json:"caps"`
}

// pairOut is the JSON answer of "hufu-ssh server pair".
type pairOut struct {
	OK        bool          `json:"ok"`
	PairURL   string        `json:"pair_url"`
	Pin       string        `json:"pin"`
	Device    pairDeviceOut `json:"device"`
	ExpiresAt time.Time     `json:"expires_at"`
	Warning   string        `json:"warning,omitempty"`
}

// runServerPair issues one invitation: it reads (or creates) server.key, takes
// the server's SPKI pin, mints a one-time secret, records the invitation's
// hash and returns the pairing URL. name, kind and caps are decided here — on
// the server machine, by the operator — never by the device that redeems the
// secret.
func runServerPair(dir, name, kind string, capsIn []string, addr string, now time.Time) (pairOut, error) {
	name = strings.TrimSpace(name)
	kind = strings.TrimSpace(kind)
	if name == "" {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: "--device is required (a name the audit trail can show)"}
	}
	if !serverauth.KnownKind(kind) {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: fmt.Sprintf("unknown --kind %q (want desktop, cli, mcp, ai or agent)", kind)}
	}
	caps := serverauth.NormalizeCaps(capsIn)
	if err := serverauth.ValidateCaps(kind, caps); err != nil {
		return pairOut{}, &pairError{Code: proto.ErrUsage, Message: err.Error()}
	}
	if err := servconf.CheckKeyPerm(dir); err != nil {
		return pairOut{}, err
	}
	key, load, _, err := serverauth.LoadOrGenerateServerKey(servconf.KeyPath(dir))
	if err != nil {
		return pairOut{}, err
	}
	serverID := "hufu-ssh-server"
	if sl, lerr := servconf.LoadServer(dir); lerr == nil && sl.Server != nil && sl.Server.ServerID != "" {
		serverID = sl.Server.ServerID
	}
	id, err := serverauth.NewIdentity(key, serverID, now)
	if err != nil {
		return pairOut{}, err
	}
	pin := id.Pin()
	secret, err := serverauth.NewPairSecret()
	if err != nil {
		return pairOut{}, err
	}
	pairURL, err := serverauth.EncodePairURL(addr, pin, secret)
	if err != nil {
		return pairOut{}, err
	}
	fragment := pairURL[strings.Index(pairURL, "#")+1:]
	expires := now.Add(serverauth.PairSecretTTL)

	// One invitation per device name: issuing a second one replaces the first,
	// so a re-run simply rotates the secret instead of piling up invitations.
	if err := pairing.UpsertPending(dir, pairing.Pending{
		Name: name, Kind: kind, Caps: caps,
		SecretSHA: pairing.HashSecret(fragment), ExpiresAt: expires,
	}, now); err != nil {
		return pairOut{}, err
	}

	return pairOut{
		OK:        true,
		PairURL:   pairURL,
		Pin:       id.Fingerprint(),
		Device:    pairDeviceOut{Name: name, Kind: kind, Caps: caps},
		ExpiresAt: expires.UTC(),
		Warning:   load.Warning,
	}, nil
}
