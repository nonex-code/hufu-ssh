package gui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/nonex-code/hufu-ssh/internal/zmodem"
)

// The ZMODEM side of a session's terminal: the remote's sz or rz speaks the
// protocol on the very byte stream the screen is drawn from, so the window
// has to answer it there (shellConn, termcmd.go).
//
// Everything the protocol needs from the desk is here: where a received file
// lands (the system dialog, then the chosen directory), which files are sent
// (the open dialog), and what the reader sees while it happens (one status
// line in the terminal — never a modal dialog, never a second window).
const (
	// zmodemTimeout bounds one wait for the remote sz/rz. A real peer answers
	// in well under a second; ten seconds is the "it stopped talking" line.
	zmodemTimeout = 10 * time.Second
	// zmodemReportEvery is how many percent pass between two progress lines in
	// the terminal: an update per block would scroll the screen away.
	zmodemReportEvery = 5
)

// errZmodemDeclined is what the save callback returns when the human closed
// the directory dialog: the file is skipped and the session goes on.
var errZmodemDeclined = errors.New("zmodem: no destination chosen")

// zmodemBridge is the window's half of one tab's ZMODEM support. One bridge
// per terminal tab; at most one transfer runs at a time (a second ZMODEM
// opening while one is in flight is left to the terminal as plain bytes).
type zmodemBridge struct {
	a  *App
	tb *terminalTab
	// write hands protocol bytes to the remote: the shell's input path,
	// bypassing the line tracker — the protocol's bytes are nobody's typing.
	write func([]byte) error
	// feed prints text in the terminal as if the remote had printed it.
	feed func([]byte)

	mu   sync.Mutex
	run  *zmodemRun
	rest []byte // bytes a finished transfer left for the terminal
	// closed is set when the tab is torn down: a transfer still in flight is
	// cancelled and nothing more is printed into the terminal.
	closed bool
}

// zmodemRun is one transfer in flight.
type zmodemRun struct {
	z      *zmodemBridge
	cancel context.CancelFunc
	done   chan struct{}

	mu   sync.Mutex
	sess *zmodem.Session
	// buf holds the bytes that arrived before the session was built (the
	// human was still picking a directory or the files).
	buf [][]byte

	// progress state: the name being moved and the last percentage printed.
	name string
	last int
	// dest is the directory the received files go to, asked for once.
	dest   string
	destOK bool
	// saved is what the received files were written to, for the result line.
	saved []zmodemSaved
}

// zmodemSaved is one received file that is on the disk now.
type zmodemSaved struct {
	path string
	size int64
}

func newZmodemBridge(a *App, tb *terminalTab, write func([]byte) error, feed func([]byte)) *zmodemBridge {
	return &zmodemBridge{a: a, tb: tb, write: write, feed: feed}
}

// active reports whether a transfer is in flight.
func (z *zmodemBridge) active() bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.run != nil
}

// start takes the stream over for the transfer the header announced.
func (z *zmodemBridge) start(kind zmodem.Kind) *zmodemRun {
	ctx, cancel := context.WithCancel(context.Background())
	r := &zmodemRun{z: z, cancel: cancel, done: make(chan struct{})}
	z.mu.Lock()
	z.run = r
	z.mu.Unlock()
	go r.run(ctx, kind)
	return r
}

// cancel stops the transfer in flight (Ctrl+C): the protocol sends the five
// CANs and the terminal has its stream back.
func (z *zmodemBridge) cancel() {
	z.mu.Lock()
	r := z.run
	z.mu.Unlock()
	if r != nil {
		r.cancel()
	}
}

// close is the tab going away: the transfer is cancelled and the terminal is
// no longer written to.
func (z *zmodemBridge) close() {
	z.mu.Lock()
	z.closed = true
	r := z.run
	z.mu.Unlock()
	if r != nil {
		r.cancel()
	}
}

// feedWire hands bytes from the remote to the transfer in flight.
func (z *zmodemBridge) feedWire(b []byte) {
	z.mu.Lock()
	r := z.run
	z.mu.Unlock()
	if r != nil {
		r.feed(b)
	}
}

// drain copies what a finished transfer left over into p and drops it: those
// bytes are the terminal's again.
func (z *zmodemBridge) drain(p []byte) int {
	z.mu.Lock()
	defer z.mu.Unlock()
	n := copy(p, z.rest)
	z.rest = z.rest[n:]
	return n
}

// line prints one status line in the terminal.
func (z *zmodemBridge) line(s string) {
	z.mu.Lock()
	closed := z.closed
	z.mu.Unlock()
	if closed || z.feed == nil {
		return
	}
	z.feed([]byte("\r\n" + s + "\r\n"))
}

// fragment feeds a status fragment (no line breaks of its own) to the terminal.
func (z *zmodemBridge) fragment(s string) {
	z.mu.Lock()
	closed := z.closed
	z.mu.Unlock()
	if closed || z.feed == nil {
		return
	}
	z.feed([]byte(s))
}

// run drives one transfer to its end and puts the result in the terminal.
func (r *zmodemRun) run(ctx context.Context, kind zmodem.Kind) {
	defer close(r.done)
	p := zmodem.Params{Write: r.z.write, Timeout: zmodemTimeout, Progress: r.progress}

	var sess *zmodem.Session
	if kind == zmodem.KindReceive {
		r.z.line(tr("ZMODEM：正在接收文件（远端 sz）… 按 Ctrl+C 取消"))
		sess = zmodem.NewReceiver(p, r.save)
	} else {
		files, err := r.z.pickFiles()
		if err != nil || len(files) == 0 {
			if err != nil && !errors.Is(err, errZmodemDeclined) {
				r.z.line(tr("ZMODEM：无法选择要发送的文件：") + zmodemErrText(err))
			} else {
				r.z.line(tr("ZMODEM：没有选择文件，传输已取消"))
			}
			r.z.finish()
			return
		}
		r.z.line(fmt.Sprintf(tr("ZMODEM：正在发送 %d 个文件（远端 rz）… 按 Ctrl+C 取消"), len(files)))
		sess = zmodem.NewSender(p, files)
	}
	r.setSession(sess)
	res, err := sess.Run(ctx)

	// The bytes the session did not need go back to the terminal: a prompt
	// that arrived in the same read must still be drawn.
	if left := sess.Leftover(); len(left) > 0 {
		r.z.mu.Lock()
		r.z.rest = append(r.z.rest, left...)
		r.z.mu.Unlock()
	}
	r.z.finish()

	switch {
	case err == nil:
		if kind == zmodem.KindReceive {
			for _, f := range r.saved {
				r.z.line(fmt.Sprintf(tr("ZMODEM：已保存到 %s（%d 字节）"), f.path, f.size))
			}
		} else {
			for _, f := range res.Files {
				r.z.line(fmt.Sprintf(tr("ZMODEM：已发送 %s（%d 字节）"), f.Name, f.Size))
			}
		}
		r.z.line(tr("ZMODEM：传输完成"))
	case errors.Is(err, context.Canceled):
		r.z.line(tr("ZMODEM：传输已取消"))
	default:
		r.z.line(tr("ZMODEM：传输失败：") + zmodemErrText(err))
	}
}

// setSession hands the bytes that arrived early to the session and connects
// the two for the rest of the transfer.
func (r *zmodemRun) setSession(s *zmodem.Session) {
	r.mu.Lock()
	r.sess = s
	early := r.buf
	r.buf = nil
	r.mu.Unlock()
	for _, b := range early {
		s.Feed(b)
	}
}

// feed passes bytes from the remote to the session, or holds them until the
// session exists.
func (r *zmodemRun) feed(b []byte) {
	r.mu.Lock()
	s := r.sess
	if s == nil {
		r.buf = append(r.buf, append([]byte(nil), b...))
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	s.Feed(b)
}

// finish clears the bridge: the stream is the terminal's again.
func (z *zmodemBridge) finish() {
	z.mu.Lock()
	z.run = nil
	z.mu.Unlock()
}

// progress prints "正在接收 x … 40%" — in place, every few percent.
func (r *zmodemRun) progress(p zmodem.Progress) {
	pct := -1
	if p.Total > 0 {
		pct = int(p.Done * 100 / p.Total)
	}
	name := p.Name
	if name == "" {
		name = r.z.tb.host
	}
	if name != r.name {
		r.name, r.last = name, -1
	}
	if pct >= 0 && r.last >= 0 && pct-r.last < zmodemReportEvery && pct != 100 {
		return
	}
	r.last = pct
	var line string
	verb := tr("正在发送")
	if r.dest != "" {
		verb = tr("正在接收")
	}
	switch {
	case pct >= 0:
		line = fmt.Sprintf("\r%s %s … %d%%", verb, name, pct)
	case p.Done > 0:
		line = fmt.Sprintf("\r%s %s … %d 字节", verb, name, p.Done)
	default:
		line = fmt.Sprintf("\r%s %s …", verb, name)
	}
	if r.z.feed != nil {
		r.z.fragment(line)
	}
	if pct == 100 {
		r.z.fragment("\r\n")
	}
}

// save is asked by the protocol where a received file goes: the first file
// asks the human for a directory (the system dialog), the rest of the batch
// reuse it. The name the sender proposed is cleaned before it touches the
// disk — no path, no "..", no control characters.
func (r *zmodemRun) save(name string, size int64, mod time.Time) (io.WriteCloser, error) {
	if !r.destOK {
		dir, err := r.z.pickDir()
		if err != nil {
			return nil, errZmodemDeclined
		}
		r.dest, r.destOK = dir, true
	}
	clean := zmodemFileName(name)
	if clean == "" {
		return nil, errZmodemDeclined
	}
	path := zmodemFreePath(filepath.Join(r.dest, clean))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// The name that lands is the name the terminal reports.
	r.name = clean
	r.saved = append(r.saved, zmodemSaved{path: path, size: size})
	return &zmodemSink{File: f}, nil
}

// zmodemSink is the file a received transfer is written to: the close has to
// happen through the protocol (it closes the writer when the file is done).
type zmodemSink struct {
	*os.File
}

// pickDir asks the human where the received files go.
func (z *zmodemBridge) pickDir() (string, error) {
	dir, err := z.a.openDialog(mygo.OpenDialogOptions{
		Title:     tr("选择保存目录"),
		Directory: true,
	})
	if err != nil {
		if zmodemNoDialog(err) {
			z.line(tr("ZMODEM：浏览器里没有文件对话框，收不了文件；请在桌面窗口里做这次传输"))
		}
		return "", err
	}
	if len(dir) == 0 || strings.TrimSpace(dir[0]) == "" {
		z.line(tr("ZMODEM：没有选择目录，传输已取消"))
		return "", errZmodemDeclined
	}
	return dir[0], nil
}

// pickFiles asks the human which files to send to the remote rz.
func (z *zmodemBridge) pickFiles() ([]zmodem.File, error) {
	paths, err := z.a.openDialog(mygo.OpenDialogOptions{
		Title:    tr("选择要发送的文件"),
		Multiple: true,
	})
	if err != nil {
		if zmodemNoDialog(err) {
			z.line(tr("ZMODEM：浏览器里没有文件对话框，发不了文件；请在桌面窗口里做这次传输"))
		}
		return nil, err
	}
	var files []zmodem.File
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		path := p
		files = append(files, zmodem.File{
			Name:    filepath.Base(path),
			Size:    st.Size(),
			ModTime: st.ModTime(),
			Mode:    st.Mode(),
			Open:    func() (io.ReadCloser, error) { return os.Open(path) },
		})
	}
	return files, nil
}

// zmodemGreeting drops the line a remote sz or rz prints just before its
// first frame — "rz\r" for sz, "rz waiting to receive.\r\n" for rz. It is the
// protocol's doorbell, not the terminal's output: a reader wants the file,
// not the word rz above their prompt. Anything else in front of the header
// (a shell's own output that arrived in the same read) is handed back as it is.
func zmodemGreeting(prefix []byte) []byte {
	s := string(prefix)
	trimmed := strings.TrimRight(s, "\r\n")
	switch {
	case strings.HasSuffix(trimmed, "rz waiting to receive."):
		return []byte(strings.TrimSuffix(trimmed, "rz waiting to receive."))
	case trimmed == "rz":
		return nil
	}
	return prefix
}

// zmodemFileName turns the name a sender proposed into a plain file name: no
// directory part, no "..", no control characters. It is the only thing
// standing between a remote sz and a path the human did not choose.
func zmodemFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20, r == 0x7f:
			// control characters never reach a file name
		case r == '/' || r == '\\':
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	// Windows refuses a few names outright and both sides treat a trailing
	// dot as nothing: drop them so the file can actually be created.
	out = strings.TrimRight(out, ". ")
	switch out {
	case "", ".", "..":
		return ""
	}
	return out
}

// zmodemFreePath picks a path that does not exist yet: a name taken by an
// earlier file becomes "name-2.ext", like the rest of the window does.
func zmodemFreePath(path string) string {
	if _, err := os.Stat(path); err != nil {
		return path
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	for i := 2; i < 1000; i++ {
		p := fmt.Sprintf("%s-%d%s", stem, i, ext)
		if _, err := os.Stat(p); err != nil {
			return p
		}
	}
	return path
}

// zmodemNoDialog reports whether err is "this front end has no file dialogs":
// a browser answers that way (clientenv_js.go), and the terminal has to say so
// instead of failing silently.
func zmodemNoDialog(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "browser")
}

// zmodemErrText turns a protocol error into a sentence a reader understands.
func zmodemErrText(err error) string {
	switch {
	case err == nil:
		return ""
	case zmodemNoDialog(err):
		return tr("这台机器的文件对话框不可用")
	case errors.Is(err, os.ErrPermission):
		return tr("没有权限写这个位置")
	case errors.Is(err, os.ErrNotExist):
		return tr("文件不存在")
	}
	return err.Error()
}

func init() {
	catalog := map[string]string{
		"ZMODEM：正在接收文件（远端 sz）… 按 Ctrl+C 取消":      "ZMODEM: receiving files (remote sz)… Ctrl+C cancels",
		"ZMODEM：正在发送 %d 个文件（远端 rz）… 按 Ctrl+C 取消": "ZMODEM: sending %d file(s) (remote rz)… Ctrl+C cancels",
		"ZMODEM：传输完成":           "ZMODEM: transfer finished",
		"ZMODEM：传输已取消":          "ZMODEM: transfer cancelled",
		"ZMODEM：传输失败：":          "ZMODEM: the transfer failed: ",
		"ZMODEM：已保存到 %s（%d 字节）": "ZMODEM: saved to %s (%d bytes)",
		"ZMODEM：已发送 %s（%d 字节）":  "ZMODEM: sent %s (%d bytes)",
		"ZMODEM：无法选择要发送的文件：":    "ZMODEM: cannot pick the files to send: ",
		"ZMODEM：没有选择文件，传输已取消":   "ZMODEM: no file was chosen, the transfer is cancelled",
		"ZMODEM：没有选择目录，传输已取消":   "ZMODEM: no directory was chosen, the transfer is cancelled",
		"ZMODEM：浏览器里没有文件对话框，收不了文件；请在桌面窗口里做这次传输": "ZMODEM: a browser has no file dialog, so files cannot be received here; use the desktop window",
		"ZMODEM：浏览器里没有文件对话框，发不了文件；请在桌面窗口里做这次传输": "ZMODEM: a browser has no file dialog, so files cannot be sent here; use the desktop window",
		"选择保存目录":        "Choose where to save",
		"选择要发送的文件":      "Choose the files to send",
		"正在接收":          "Receiving",
		"正在发送":          "Sending",
		"这台机器的文件对话框不可用": "this machine has no file dialog",
		"没有权限写这个位置":     "no permission to write there",
		"文件不存在":         "the file does not exist",
	}
	for k, v := range catalog {
		if _, ok := enCatalog[k]; !ok {
			enCatalog[k] = v
		}
	}
}
