//go:build js

package webui

import "io/fs"

// In a browser build the page is served by the server that embedded it — the
// running page is not going to serve another copy of itself. The real embed
// (webui.go, built for the server's own platform) would otherwise be linked
// into the wasm program through internal/daemon and carry the previous
// build's hufu-ssh.wasm.gz inside the next one, growing by a whole wasm size
// on every `make wasm`.
func FS() fs.FS { return emptyFS{} }

// Built is false in a browser build: nothing is embedded there.
func Built() bool { return false }

// Encoding knows no names in a browser build.
func Encoding(string) string { return "" }

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }
