package daemon

// ServeWebMux is the mux entry a browser connection uses: the WebSocket gate
// (internal/webgate) verified a bearer token and hands the byte stream here
// together with the device it resolved the token to. The device is resolved
// AGAIN against the ledger by id — kind and capabilities always come from the
// ledger, never from the caller — and the connection is served with
// local=false. That one flag carries every browser rule:
//
//   - unlock follows allow_remote_unlock (no local exception), create:true is
//     refused;
//   - the hello's client name is not consulted: the source is
//     opcap.SourceFor(kind) of the ledger device (desktop -> gui, others cli);
//   - the capability table applies to the ledger device like any paired one.
//
// A browser connection therefore never becomes the local socket's identity
// (all seven capabilities, kind=local), however the gateway reached the daemon.
// The legacy one-shot path stays local-only: a browser frame without a hello
// and an id is refused.

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// webgateTransport is the transport name of a browser connection (for logs and
// for wire.LegacyAllowed, which refuses every name but the local two).
const webgateTransport = "webgate"

// ServeWebMux serves one browser mux connection as the device dev.ID names.
func (s *Server) ServeWebMux(conn net.Conn, dev wire.DeviceIdentity) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(helloDeadline))

	ledgerDev, ok := s.webDeviceByID(dev.ID)
	if !ok {
		s.serverLogEvent(logWarn, "daemon", "", "webgate connection refused: device is not in the ledger",
			"device", dev.ID)
		return
	}
	verified := wire.DeviceIdentity{
		ID:   ledgerDev.ID,
		Name: ledgerDev.Name,
		Kind: ledgerDev.Kind,
		Caps: append([]string(nil), ledgerDev.Caps...),
	}

	br := bufio.NewReaderSize(conn, 64<<10)
	dec := json.NewDecoder(br)
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		if err != io.EOF {
			s.serverLogEvent(logWarn, "daemon", "", "webgate connection: malformed first frame", "device", verified.ID)
		}
		return
	}
	frame, ferr := wire.DecodeLine(raw)
	if ferr != nil {
		s.serverLogEvent(logWarn, "daemon", "", "webgate connection: malformed first frame", "device", verified.ID)
		return
	}
	if path, _ := wire.PathFor(frame.Kind); path == wire.PathLegacy {
		// One-shot requests are a local-only path.
		s.serverLogEvent(logWarn, "daemon", "", "legacy frame refused on a webgate connection", "device", verified.ID)
		return
	}
	rest := io.MultiReader(dec.Buffered(), br)
	s.serveMux(conn, rest, frame, verified, &sync.Mutex{}, false)
}
