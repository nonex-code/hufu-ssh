//go:build !js

package webui

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// The type FS() hands out must answer Encoding by the optional interface a
// server that does not import this package asserts (internal/webgate does).
// FS is declared as fs.FS, so this is checked on the concrete type at compile
// time and on the value at run time (TestBuiltAndEncodingMatchWhatIsEmbedded): a value
// that stopped implementing it would serve gzip bytes as if they were plain,
// and the browser would fail on the wasm's magic word.
var (
	_ interface{ Encoding(string) string } = projected{}
	_ fs.FS                                = projected{}
)

// The shell is always embedded, built front end or not: a binary that has not
// run `make wasm` still answers a page that says so.
func TestFSAlwaysHasTheShell(t *testing.T) {
	data, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("index.html is empty")
	}
}

// A rename on either side — the shell's <script>/fetch and the artifacts the
// build writes — would leave a page that loads nothing.
func TestTheShellLoadsWhatTheBuildWrites(t *testing.T) {
	data, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	shell := string(data)
	for name := range gzipped {
		// Root-absolute: the server answers a client-side route such as
		// /sessions/3 with this page, where a relative name would be asked
		// for under /sessions/.
		if !strings.Contains(shell, `"`+"/"+name+`"`) {
			t.Errorf("index.html does not load /%s by its root-absolute path", name)
		}
	}
	// The window mygo's browser backend draws into (internal/web of mygo).
	if !strings.Contains(shell, `id="mygo"`) {
		t.Error("index.html has no element with id=mygo for mygo's browser backend")
	}
}

func TestBuiltAndEncodingMatchWhatIsEmbedded(t *testing.T) {
	have := 0
	for name, target := range gzipped {
		_, err := fs.Stat(base, target)
		if err == nil {
			have++
		}
		want := ""
		if err == nil {
			want = "gzip"
		}
		if got := Encoding(name); got != want {
			t.Errorf("Encoding(%q) = %q, want %q", name, got, want)
		}
		if got := Encoding("/" + name); got != want {
			t.Errorf("Encoding(%q) = %q, want %q", "/"+name, got, want)
		}
	}
	if Built() != (have == len(gzipped)) {
		t.Errorf("Built() = %v but %d of %d artifacts are embedded", Built(), have, len(gzipped))
	}
	// The package-level answer and the one FS() gives by interface are the same.
	fsEnc, ok := FS().(interface{ Encoding(string) string })
	if !ok {
		t.Fatal("FS() does not implement Encoding(string) string")
	}
	for _, name := range []string{"hufu-ssh.wasm", "/hufu-ssh.wasm", "wasm_exec.js", "/wasm_exec.js", "index.html", "/", ".", "", "nope"} {
		if got, want := fsEnc.Encoding(name), Encoding(name); got != want {
			t.Errorf("FS().Encoding(%q) = %q but Encoding(%q) = %q", name, got, name, want)
		}
	}
	for _, name := range []string{"index.html", ".", "/", "nope", ""} {
		if got := Encoding(name); got != "" {
			t.Errorf("Encoding(%q) = %q, want empty", name, got)
		}
	}
}

// fakeTree is the tree `make wasm` leaves in dist/, without building 45 MiB:
// the shell, and the two artifacts gzipped (gzip's magic in front).
func fakeTree() fstest.MapFS {
	return fstest.MapFS{
		"index.html":       {Data: []byte(shellForFake)},
		"wasm_exec.js.gz":  {Data: []byte("\x1f\x8b\x08loader")},
		"hufu-ssh.wasm.gz": {Data: []byte("\x1f\x8b\x08module")},
	}
}

const shellForFake = `<div id="mygo"></div><script src="/wasm_exec.js"></script><script>fetch("/hufu-ssh.wasm")</script>`

// The page asks for hufu-ssh.wasm and gets the gzip bytes under that name.
func TestProjectedNamesOverTheCompressedFiles(t *testing.T) {
	p := projected{base: fakeTree()}

	for name, want := range map[string]string{
		"hufu-ssh.wasm": "\x1f\x8b\x08module",
		"wasm_exec.js":  "\x1f\x8b\x08loader",
		"index.html":    shellForFake,
	} {
		f, err := p.Open(name)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(data) != want {
			t.Errorf("%s = %q, want %q", name, data, want)
		}
		info, err := fs.Stat(p, name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Name() != name {
			t.Errorf("Stat(%s).Name() = %q", name, info.Name())
		}
		if info.Size() != int64(len(want)) {
			t.Errorf("Stat(%s).Size() = %d, want %d", name, info.Size(), len(want))
		}
	}

	if _, err := p.Open("nope"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("open nope: %v, want not-exist", err)
	}

	// The root is a directory whose entries are the names a page asks for,
	// without the .gz suffix: that is what makes "/" answer index.html.
	info, err := fs.Stat(p, ".")
	if err != nil || !info.IsDir() {
		t.Fatalf("stat .: %v, %v", info, err)
	}
	entries, err := fs.ReadDir(p, ".")
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	if got := strings.Join(names, ","); got != "hufu-ssh.wasm,index.html,wasm_exec.js" {
		t.Errorf("readdir = %s", got)
	}
}

// What webgate will do: FileServerFS over FS(), with the response's
// Content-Encoding from Encoding. A browser decompresses the body by itself, so
// the page needs no change.
func TestFileServerServesTheFrontEnd(t *testing.T) {
	p := projected{base: fakeTree()}
	h := http.FileServerFS(p)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e := encodingOf(p.base, r.URL.Path); e != "" {
			w.Header().Set("Content-Encoding", e)
		}
		h.ServeHTTP(w, r)
	})

	for _, tc := range []struct {
		path, want, encoding string
		code                 int
	}{
		{path: "/", want: shellForFake, code: 200},
		// FileServerFS answers /index.html with a redirect to ./, as it does
		// for a directory on disk; the page is served at /.
		{path: "/index.html", code: 301},
		{path: "/hufu-ssh.wasm", want: "\x1f\x8b\x08module", encoding: "gzip", code: 200},
		{path: "/wasm_exec.js", want: "\x1f\x8b\x08loader", encoding: "gzip", code: 200},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.code {
			t.Errorf("GET %s = %d, want %d", tc.path, rec.Code, tc.code)
			continue
		}
		if tc.code != 200 {
			continue
		}
		if got := rec.Header().Get("Content-Encoding"); got != tc.encoding {
			t.Errorf("GET %s Content-Encoding = %q, want %q", tc.path, got, tc.encoding)
		}
		if got := rec.Body.String(); got != tc.want {
			t.Errorf("GET %s body = %q, want %q", tc.path, got, tc.want)
		}
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /nope = %d, want 404", rec.Code)
	}
}

// encodingOf is Encoding over a tree other than the embedded one, for the test.
func encodingOf(tree fs.FS, name string) string {
	n := strings.TrimPrefix(name, "/")
	target, ok := gzipped[n]
	if !ok {
		return ""
	}
	if _, err := fs.Stat(tree, target); err != nil {
		return ""
	}
	return "gzip"
}
