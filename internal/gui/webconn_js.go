//go:build js

package gui

// The browser transport: one WebSocket to the web gateway on the page's own
// origin, used as a plain byte stream that the mux client (serverclient / the
// hello) sits on top of.
//
// The gateway (internal/webgate) serves the page and bridges /mux to the
// daemon; the browser has no local IPC endpoint, no TLS device certificate and
// no file system — everything the window does over the local socket in the
// desktop build it does over this WebSocket here.

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"syscall/js"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// webConn is the browser's connection to the gateway: one WebSocket used as a
// byte stream. The gateway forwards the server's NDJSON lines byte for byte in
// binary frames, and a WebSocket message may split one line or carry several —
// webConn therefore never looks at framing; the line buffering is wire.Reader's
// job on the other side of Read.
type webConn struct {
	ws js.Value

	mu     sync.Mutex
	buf    []byte
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	err    error
}

func (c *webConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()
		select {
		case chunk, ok := <-c.in:
			if !ok {
				c.mu.Lock()
				err := c.err
				c.mu.Unlock()
				if err != nil {
					return 0, err
				}
				return 0, io.EOF
			}
			c.mu.Lock()
			c.buf = chunk
			c.mu.Unlock()
		case <-c.closed:
			c.mu.Lock()
			err := c.err
			c.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
	}
}

// Write sends one frame: the mux client writes one NDJSON request line per
// Write (its own mutex serialises them), so one Write is one WebSocket binary
// message.
func (c *webConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	arr := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(arr, p)
	c.ws.Call("send", arr)
	return len(p), nil
}

func (c *webConn) Close() error {
	c.closeWith(nil)
	return nil
}

// closeWith ends the connection once, remembering why (nil is an orderly
// close).
func (c *webConn) closeWith(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
		close(c.closed)
		// Best effort: the socket may already be gone.
		func() {
			defer func() { _ = recover() }()
			c.ws.Call("close")
		}()
	})
}

func (c *webConn) LocalAddr() net.Addr              { return webAddr("local") }
func (c *webConn) RemoteAddr() net.Addr             { return webAddr("gateway") }
func (c *webConn) SetDeadline(time.Time) error      { return nil }
func (c *webConn) SetReadDeadline(time.Time) error  { return nil }
func (c *webConn) SetWriteDeadline(time.Time) error { return nil }

// webAddr is the placeholder address of a browser connection (there is no
// socket to name).
type webAddr string

func (a webAddr) Network() string { return "websocket" }
func (a webAddr) String() string  { return string(a) }

// dialWebSocket opens the WebSocket to the gateway's mux endpoint on this
// page's origin (?access_token=… on the page's own URL carries the token).
func dialWebSocket(ctx context.Context) (net.Conn, error) {
	loc := js.Global().Get("location")
	target, err := webMuxURL(loc.Get("protocol").String(), loc.Get("host").String(), loc.Get("search").String())
	if err != nil {
		return nil, err
	}
	ws := js.Global().Get("WebSocket").New(target)
	ws.Set("binaryType", "arraybuffer")

	c := &webConn{ws: ws, in: make(chan []byte, 64), closed: make(chan struct{})}
	opened := make(chan struct{}, 1)
	failed := make(chan error, 1)
	ws.Set("onopen", js.FuncOf(func(js.Value, []js.Value) any {
		select {
		case opened <- struct{}{}:
		default:
		}
		return nil
	}))
	ws.Set("onerror", js.FuncOf(func(js.Value, []js.Value) any {
		select {
		case failed <- errors.New("不能连接 web 网关（WebSocket 连接失败）"):
		default:
		}
		return nil
	}))
	ws.Set("onmessage", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return nil
		}
		data := args[0].Get("data")
		var chunk []byte
		switch {
		case data.Type() == js.TypeString:
			chunk = []byte(data.String())
		case data.Type() == js.TypeObject:
			arr := js.Global().Get("Uint8Array").New(data)
			chunk = make([]byte, arr.Get("byteLength").Int())
			js.CopyBytesToGo(chunk, arr)
		default:
			return nil
		}
		if len(chunk) == 0 {
			return nil
		}
		select {
		case c.in <- chunk:
		case <-c.closed:
		}
		return nil
	}))
	ws.Set("onclose", js.FuncOf(func(js.Value, []js.Value) any {
		c.closeWith(nil)
		return nil
	}))

	select {
	case <-opened:
		return c, nil
	case err := <-failed:
		c.closeWith(nil)
		return nil, err
	case <-ctx.Done():
		c.closeWith(nil)
		return nil, ctx.Err()
	}
}

// dialLocalMuxSession in the browser: one WebSocket to the gateway on this
// page's origin. The endpoint the window was configured with is a local path
// that does not exist here, so it is not consulted.
var dialLocalMuxSession = func(ctx context.Context, _ ipc.Endpoint) (*ipc.MuxSession, error) {
	conn, err := dialWebSocket(ctx)
	if err != nil {
		return nil, err
	}
	return newWebMuxSession(ctx, conn)
}

// dialMuxTLS: a browser reaches a server through the web gateway that served
// the page, never over a TLS device certificate of its own.
var dialMuxTLS = func(context.Context, string) (*ipc.MuxSession, error) {
	return nil, errors.New("浏览器只能连接提供本页的服务端（web 网关）")
}

// newWebMuxSession runs the same hello exchange and reader the desktop dial
// does, on an already-open connection (the WebSocket above).
//
// TODO(wire: internal/ipc.DialMuxConn): internal/ipc has no exported entry
// that turns a caller-dialled net.Conn into a MuxSession yet. Once it lands
// this is one line:
//
//	return ipc.DialMuxConn(ctx, conn, wire.ClientInfo{Name: "hufu-gui", Version: version.Value})
//
// Until then the browser reports the gap instead of pretending to connect.
var newWebMuxSession = func(ctx context.Context, conn net.Conn) (*ipc.MuxSession, error) {
	_ = conn.Close()
	return nil, errors.New("浏览器连接待服务端内部接口 ipc.DialMuxConn 合入")
}
