// Package webui embeds the browser front end: the HTML shell, Go's wasm
// loader and the hufu-ssh program compiled for js/wasm. `hufu-ssh serve`
// hands these to browsers, so the single binary carries its own page.
//
// The files sit in dist/, next to this file, because go:embed only reaches
// into the package's own directory — internal/vtlib stages the terminal
// library the same way. Only dist/index.html (the shell) is in the
// repository: dist/hufu-ssh.wasm and dist/wasm_exec.js are built by
// `make wasm` and ignored by git, so a clean checkout still compiles and
// serves a page that says the front end was not built.
package webui

import (
	"embed"
	"io/fs"
)

// all:dist, so that a stray dot-file left in dist/ cannot make the embed
// pattern match nothing.
//
//go:embed all:dist
var dist embed.FS

var (
	files fs.FS
	built bool
)

func init() {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// Only a rename of the directory or of the embed pattern can get here,
		// and that is a build-time mistake a running server cannot recover
		// from: fs.Sub fails on an invalid path, never on a missing one.
		panic("webui: " + err.Error())
	}
	files = sub
	_, wasmErr := fs.Stat(sub, "hufu-ssh.wasm")
	_, execErr := fs.Stat(sub, "wasm_exec.js")
	built = wasmErr == nil && execErr == nil
}

// FS returns the embedded front end with index.html, wasm_exec.js and
// hufu-ssh.wasm at its root, or just index.html in a tree where `make wasm`
// has not run (see Built).
//
// It is an fs.FS on purpose: the package imports no net/http, because the
// wasm build of the program must not pay for it. A caller serves it with
// http.FileServerFS(webui.FS()). Named files are: "index.html" (also what "/"
// should answer with), "wasm_exec.js" and "hufu-ssh.wasm".
func FS() fs.FS { return files }

// Built reports whether FS holds the compiled front end. False means the
// binary was built without `make wasm`: a server should answer the page (which
// says so) rather than a silent 404 on the wasm.
func Built() bool { return built }
