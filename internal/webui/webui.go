// Package webui embeds the browser front end: the HTML shell, Go's wasm
// loader and the hufu-ssh program compiled for js/wasm. `hufu-ssh serve`
// hands these to browsers, so the single binary carries its own page.
//
// The files sit in dist/, next to this file, because go:embed only reaches
// into the package's own directory — internal/vtlib stages the terminal
// library the same way. Only dist/index.html (the shell) is in the
// repository: dist/hufu-ssh.wasm.gz and dist/wasm_exec.js.gz are built by
// `make wasm` and ignored by git, so a clean checkout still compiles and
// serves a page that says the front end was not built.
//
// # Names, gzip and Content-Encoding
//
// A browser asks for "hufu-ssh.wasm" and "wasm_exec.js", but what is embedded
// is those two gzipped: the wasm is 44.8 MiB raw, 11.3 MiB gzipped, and this
// is a single binary. FS answers the names a page uses with the compressed
// bytes, and Encoding tells the server which Content-Encoding to send with
// them:
//
//	h := http.FileServerFS(webui.FS())
//	// ... with, per request, when webui.Encoding(name) != "":
//	w.Header().Set("Content-Encoding", webui.Encoding(name))
//
// A browser decompresses a gzip response by itself, so the page needs no
// change: fetch("hufu-ssh.wasm") still reads WebAssembly bytes.
//
// What the browser front end can and cannot do today — the terminal, and the
// desktop features mygo's browser backend has no stand-in for — is written up
// in docs/web-frontend.md.

//go:build !js

package webui

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"path"
	"time"
)

// all:dist, so that a stray dot-file left in dist/ cannot make the embed
// pattern match nothing.
//
//go:embed all:dist
var dist embed.FS

// gzipped maps the name a browser asks for to the file that holds it.
var gzipped = map[string]string{
	"hufu-ssh.wasm": "hufu-ssh.wasm.gz",
	"wasm_exec.js":  "wasm_exec.js.gz",
}

var (
	base  fs.FS // the embedded directory, as it is on disk (with the .gz names)
	files fs.FS // the same tree as the page sees it (see projected)
	built bool
)

func init() {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// Only a rename of the directory or of the embed pattern gets here, and
		// that is a build-time mistake a running server cannot recover from:
		// fs.Sub fails on an invalid path, never on a missing one.
		panic("webui: " + err.Error())
	}
	base = sub
	files = projected{base}
	_, wasmErr := fs.Stat(base, gzipped["hufu-ssh.wasm"])
	_, execErr := fs.Stat(base, gzipped["wasm_exec.js"])
	built = wasmErr == nil && execErr == nil
}

// FS returns the embedded front end, named as the page asks for it:
// "index.html", "wasm_exec.js" and "hufu-ssh.wasm" at the root, the last two
// holding gzip bytes (see Encoding). Where `make wasm` has not run it holds
// index.html alone (see Built).
//
// It is an fs.FS on purpose: the package imports no net/http, because the wasm
// build of the program must not pay for it. Serve it with
// http.FileServerFS(webui.FS()); "/" answers index.html.
//
// The value returned also implements
//
//	Encoding(name string) string
//
// which is the same answer as the package-level Encoding below: a server that
// does not import this package (internal/webgate) asks the file system what it
// is about to serve, by that optional interface, and sets Content-Encoding when
// it is not "".
func FS() fs.FS { return files }

// Built reports whether FS holds the compiled front end. False means the
// binary was built without `make wasm`: a server should answer the page (which
// says so) rather than a silent 404 on the wasm.
func Built() bool { return built }

// Encoding returns the Content-Encoding a response for name must carry:
// "gzip" for the two compressed artifacts, "" for everything else — and ""
// for them too in a tree where the front end was not built, where those names
// are not in FS at all. name may be given as a URL path ("/hufu-ssh.wasm").
//
// It is the answer FS() gives to the same question by the optional interface;
// the two cannot disagree (one calls the other).
func Encoding(name string) string { return projected{base}.Encoding(name) }

// projected is the embedded directory as a page sees it: the gzipped files
// carry the name a browser asks for, with the compressed bytes.
type projected struct{ base fs.FS }

// Encoding is the method a server that does not import this package asks by
// type assertion: the Content-Encoding the bytes of name are in. It is what
// the package-level Encoding answers, over this tree.
func (p projected) Encoding(name string) string {
	n := path.Clean("/" + name)[1:]
	target, ok := gzipped[n]
	if !ok {
		return ""
	}
	if _, err := fs.Stat(p.base, target); err != nil {
		return ""
	}
	return "gzip"
}

func (p projected) Open(name string) (fs.File, error) {
	n := path.Clean("/" + name)[1:] // "" is the root, as the page sees it
	if n == "" {
		return &dir{p: p}, nil
	}
	if target, ok := gzipped[n]; ok {
		f, err := p.base.Open(target)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, &fs.PathError{Op: "open", Path: n, Err: fs.ErrNotExist}
			}
			return nil, err
		}
		return &renamed{File: f, name: n}, nil
	}
	return p.base.Open(n)
}

// renamed is a file of the base tree under another name, so that Stat and
// ReadDir tell the page what it asked for.
type renamed struct {
	fs.File
	name string
}

func (f *renamed) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return renamedInfo{FileInfo: info, name: f.name}, nil
}

// Seek is what http.ServeContent needs for a range request and for the size of
// the body; the embedded files seek.
func (f *renamed) Seek(offset int64, whence int) (int64, error) {
	s, ok := f.File.(io.Seeker)
	if !ok {
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: fs.ErrInvalid}
	}
	return s.Seek(offset, whence)
}

type renamedInfo struct {
	fs.FileInfo
	name string
}

func (i renamedInfo) Name() string { return i.name }

// dir is the root of the tree the page sees: a directory holding index.html
// and the two artifacts, so that http.FileServerFS answers "/" with the shell
// as it does for a directory on disk. Its entries are the names a page asks
// for, without the .gz suffix.
type dir struct{ p projected }

func (d *dir) Stat() (fs.FileInfo, error) { return dirInfo{}, nil }
func (d *dir) Close() error               { return nil }
func (d *dir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: fs.ErrInvalid}
}

func (d *dir) ReadDir(n int) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(d.p.base, ".")
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		name := e.Name()
		for logical, target := range gzipped {
			if target == name {
				name = logical
			}
		}
		out = append(out, fs.FileInfoToDirEntry(renamedInfo{FileInfo: info, name: name}))
	}
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out, nil
}

type dirInfo struct{}

func (dirInfo) Name() string       { return "." }
func (dirInfo) Size() int64        { return 0 }
func (dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (dirInfo) ModTime() time.Time { return time.Time{} }
func (dirInfo) IsDir() bool        { return true }
func (dirInfo) Sys() any           { return nil }
