package webgate

import (
	"errors"
	"io"
	"net"
	"sync"
)

// forward pumps bytes between one WebSocket and one upstream mux connection
// until either end is done, then closes both.
//
// WebSocket -> upstream: every data message's payload is appended to the
// upstream connection in order, verbatim. A message may hold one mux frame,
// half a frame or several frames; the mux stream is line-delimited, so
// nothing is re-framed here.
//
// Upstream -> WebSocket: every read is sent as one binary message. The
// chunking follows whatever the read returned, which is why the messages are
// binary: a chunk boundary can split a multi-byte UTF-8 rune, and a text frame
// may not.
//
// Close semantics: a client close frame is answered with a close frame and
// ends the upstream connection; an upstream EOF sends the client close 1000
// (normal), a broken upstream connection close 1011; a malformed WebSocket
// frame is answered with 1002 (or 1009) by the frame layer before this returns.
func forward(ws *wsConn, upstream net.Conn) {
	var once sync.Once
	shut := func() {
		once.Do(func() {
			_ = ws.Close()
			_ = upstream.Close()
		})
	}
	defer shut()

	var wg sync.WaitGroup
	wg.Add(2)

	// Upstream -> WebSocket.
	go func() {
		defer wg.Done()
		defer shut()
		buf := make([]byte, 32<<10)
		for {
			n, rerr := upstream.Read(buf)
			if n > 0 {
				if werr := ws.writeBinary(buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					_ = ws.writeClose(wsCloseNormal, "")
				} else {
					_ = ws.writeClose(wsCloseInternalError, "upstream connection failed")
				}
				return
			}
		}
	}()

	// WebSocket -> upstream.
	go func() {
		defer wg.Done()
		defer shut()
		for {
			_, data, rerr := ws.readMessage()
			if rerr != nil {
				// A close frame was answered and a protocol error reported by
				// readMessage itself; whatever came in, the bridge is over.
				return
			}
			if len(data) == 0 {
				continue
			}
			if _, werr := upstream.Write(data); werr != nil {
				_ = ws.writeClose(wsCloseInternalError, "upstream write failed")
				return
			}
		}
	}()

	wg.Wait()
}
