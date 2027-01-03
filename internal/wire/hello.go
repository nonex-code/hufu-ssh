package wire

import (
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// OpHello is the op of the first frame on the mux path. The server answers
// with the same op plus "ok", so a hello request and its answer are told
// apart by the presence of "ok" alone.
const OpHello = "hello"

// Hello is the client's first frame:
//
//	{"op":"hello","proto":2,"proto_caps":["mux","stream","subscribe"],
//	 "client":{"name":"hufu-ssh","version":"0.4.0"}}
//
// It carries no identity: who the client is comes from the connection (the
// device certificate, or the peer credentials of the local IPC socket), never
// from a field a client can type. A proto of 0 or absent is read as 1.
type Hello struct {
	Op        string     `json:"op"`
	Proto     int        `json:"proto"`
	ProtoCaps []string   `json:"proto_caps,omitempty"`
	Client    ClientInfo `json:"client,omitempty"`
}

// ClientInfo names the client program, for the log and the version matrix —
// never for authorisation.
type ClientInfo struct {
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Platform string `json:"platform,omitempty"`
}

// ServerInfo is what a server is and what it can do. The hello answer is the
// authoritative copy; the server_info request returns the same structure, so a
// client that missed the answer (or a repeated read) sees identical fields.
//
// Epoch covers every topic in Topics. An epoch says "this topic's sequence
// numbers start here", not "events are flowing": `monitor` is reserved and
// publishes nothing in this build (see Topics).
type ServerInfo struct {
	Proto     int               `json:"proto"`
	MinProto  int               `json:"min_proto"`
	Server    ServerIdentity    `json:"server"`
	Unlocked  bool              `json:"unlocked"`
	ProtoCaps []string          `json:"proto_caps,omitempty"`
	Epoch     map[string]string `json:"epoch,omitempty"`
	Device    DeviceIdentity    `json:"device"`
}

// ServerIdentity names the build and the server. ServerID and Schema come from
// the server's state file; ServerID is stable across restores.
type ServerIdentity struct {
	Version  string `json:"version"`
	ServerID string `json:"server_id,omitempty"`
	Schema   int    `json:"schema,omitempty"`
}

// DeviceIdentity is the authenticated device behind this connection. Caps are
// the device capabilities decided by internal/serverauth (read, exec, session,
// forward, approve, audit, admin); this package only carries the names.
type DeviceIdentity struct {
	ID   string   `json:"id"`
	Name string   `json:"name,omitempty"`
	Kind string   `json:"kind"`
	Caps []string `json:"caps"`
}

// Device kinds reported in DeviceIdentity.Kind. Kind is a label of the client
// class (the capability rules that depend on it live in internal/serverauth);
// DeviceLocal is the local IPC socket, whose peer credentials are its
// authentication.
//
// The five device kinds below (desktop, cli, mcp, ai, agent) are also the only
// values that may appear in server.json's devices[]. kind, and the only ones
// ValidateCaps in internal/serverauth accepts. DeviceLocal is a transport
// pseudo-kind for a local IPC connection's hello: it is never a ledger entry
// and never passed to ValidateCaps.
const (
	DeviceDesktop = "desktop"
	DeviceCLI     = "cli"
	DeviceMCP     = "mcp"
	DeviceAI      = "ai"
	DeviceAgent   = "agent"
	DeviceLocal   = "local"
)

// HelloAck is the server's answer to hello: {"op":"hello","ok":true,...} with
// the ServerInfo fields inline. A refusal carries ok:false and error instead
// and no server fields at all (the embedded pointer stays nil).
type HelloAck struct {
	Op    string       `json:"op"`
	OK    bool         `json:"ok"`
	Error *proto.Error `json:"error,omitempty"`
	*ServerInfo
}

// Path is which of the two wire paths a connection is on.
type Path int

const (
	// PathLegacy is proto 1: no hello, no ids, one request in and one response
	// out per connection. The server allows it on the local IPC endpoint only.
	PathLegacy Path = iota
	// PathMux is proto 2: hello, request ids, streams and subscriptions.
	PathMux
)

// PathFor decides the path from the first frame of a connection: a hello or
// any frame carrying an id is the mux path; anything else is the legacy path
// (proto 1). It returns the path and the version the legacy path implies.
func PathFor(kind Kind) (Path, int) {
	if kind == KindLegacy {
		return PathLegacy, LegacyProto
	}
	return PathMux, Proto
}

// Negotiate applies the one version rule to a hello frame:
// min_proto <= client <= server, where a proto of 0 (or an absent field) is
// read as 1. It returns the version both sides then speak — min(client,
// server), so a client newer than the server quietly speaks the server's
// version instead of being refused — or a proto.ErrUnsupported error for the
// hello answer when the client is too old.
//
// serverProto and minProto of 0 mean "this build's" (Proto, MinProto).
func Negotiate(serverProto, minProto, clientProto int) (int, *proto.Error) {
	if serverProto <= 0 {
		serverProto = Proto
	}
	if minProto <= 0 {
		minProto = MinProto
	}
	if clientProto <= 0 {
		clientProto = LegacyProto
	}
	if minProto > serverProto {
		// A server whose own configuration excludes itself: refuse loudly
		// instead of negotiating down to a version nobody can speak.
		return 0, &proto.Error{
			Code:    proto.ErrUnsupported,
			Message: fmt.Sprintf("server is misconfigured: min_proto %d is above its own proto %d", minProto, serverProto),
		}
	}
	if clientProto < minProto {
		return 0, &proto.Error{
			Code:    proto.ErrUnsupported,
			Message: fmt.Sprintf("server needs proto >= %d, this client speaks %d: upgrade the client", minProto, clientProto),
		}
	}
	agreed := clientProto
	if agreed > serverProto {
		agreed = serverProto
	}
	return agreed, nil
}
