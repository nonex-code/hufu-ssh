package gui

// The browser transport's pure half: where the gateway's mux endpoint is and
// where the access token comes from. It carries no syscall/js, so it is the
// same code the js build (webconn_js.go) uses and the desktop tests exercise.

import (
	"errors"
	"net/url"
	"strings"
)

// webMuxPath is the gateway's WebSocket endpoint (webgate.DefaultMuxPath).
const webMuxPath = "/mux"

// errWebNoToken is what the browser says when the page carries no access
// token: the gateway refuses every upgrade without one, so no connection is
// attempted. The wording goes through the window's existing error surface (the
// unlock screen's message), never a new control.
var errWebNoToken = errors.New("需要访问令牌：请在页面地址上带 ?access_token=<令牌>")

// webAccessToken reads the access token out of a page's query string:
// ?access_token=… (or ?token=…, the other name webgate accepts). It is read
// fresh on every dial and never kept.
func webAccessToken(search string) string {
	q, err := url.ParseQuery(strings.TrimPrefix(strings.TrimSpace(search), "?"))
	if err != nil {
		return ""
	}
	for _, key := range []string{"access_token", "token"} {
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			return v
		}
	}
	return ""
}

// webMuxURL builds the WebSocket URL of the gateway's mux endpoint from the
// page's location: wss when the page is https, ws otherwise, the same host (the
// gateway serves the page and the endpoint), the mux path, and the token as a
// query parameter (a browser cannot set a header on a WebSocket).
func webMuxURL(protocol, host, search string) (string, error) {
	token := webAccessToken(search)
	if token == "" {
		return "", errWebNoToken
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("无法确定服务端地址：页面没有 host")
	}
	scheme := "ws"
	if strings.EqualFold(strings.TrimSpace(protocol), "https:") {
		scheme = "wss"
	}
	u := url.URL{Scheme: scheme, Host: host, Path: webMuxPath}
	q := url.Values{}
	q.Set("access_token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
