package gui

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// dragSelection is what a file row drags: the selection it belongs to.
type dragSelection struct {
	from  side
	paths []string
}

// side selects one of the two browsers in the file panel.
type side int

const (
	sideLocal side = iota
	sideRemote
)

// dirPane is the state of one browser: where it is, what it shows, what is
// selected.
type dirPane struct {
	// root is the top of the tree; children are the directories loaded so
	// far, expanded the ones the human opened. Directories load lazily, so a
	// deep tree never costs a full walk up front.
	root     string
	addr     string // what the address field shows (the root; editable)
	children map[string][]agent.FileEntry
	loading  map[string]bool
	expanded map[string]bool

	sel   map[string]bool // the selection; Ctrl-click adds to it
	focus string          // the last clicked path

	err string

	// History, as a file manager keeps it: back and forward walk it.
	hist    []string
	histIdx int

	// Inline editing, as Explorer does it: the row itself becomes an input.
	renaming   string // path being renamed
	renameText string
	creating   bool
	newName    string

	// delAsk is 删除 pressed once: the confirmation strip is drawn under this
	// pane's toolbar (#513) and 确认 deletes what is selected.
	delAsk bool
}

func (p *dirPane) ensure() {
	if p.children == nil {
		p.children = map[string][]agent.FileEntry{}
	}
	if p.loading == nil {
		p.loading = map[string]bool{}
	}
	if p.expanded == nil {
		p.expanded = map[string]bool{}
	}
}

// record appends a directory to the history, dropping the forward entries.
func (p *dirPane) record(dir string) {
	if dir == "" {
		return
	}
	if p.histIdx >= 0 && p.histIdx < len(p.hist) && p.hist[p.histIdx] == dir {
		return
	}
	if p.histIdx+1 < len(p.hist) {
		p.hist = p.hist[:p.histIdx+1]
	}
	p.hist = append(p.hist, dir)
	p.histIdx = len(p.hist) - 1
}

func (p *dirPane) canBack() bool    { return p.histIdx > 0 }
func (p *dirPane) canForward() bool { return p.histIdx+1 < len(p.hist) }

func (p *dirPane) single(path string) {
	p.sel = map[string]bool{path: true}
	p.focus = path
	p.delAsk = false
}

func (p *dirPane) toggle(path string) {
	if p.sel == nil {
		p.sel = map[string]bool{}
	}
	if p.sel[path] {
		delete(p.sel, path)
	} else {
		p.sel[path] = true
	}
	p.focus = path
	p.delAsk = false
}

func (p *dirPane) clear() {
	p.sel = nil
	p.focus = ""
	p.delAsk = false
}

func (p *dirPane) count() int { return len(p.sel) }

func (p *dirPane) selected() []string {
	out := make([]string, 0, len(p.sel))
	for _, entries := range p.children {
		for _, e := range entries {
			if p.sel[e.Path] {
				out = append(out, e.Path)
			}
		}
	}
	return out
}

// entry finds a loaded entry by its path.
func (p *dirPane) entry(path string, remote bool) (agent.FileEntry, bool) {
	for _, e := range p.children[parentOf(path, remote)] {
		if e.Path == path {
			return e, true
		}
	}
	return agent.FileEntry{}, false
}

// targetDir is where transfers and new folders go: the selected folder, the
// folder of the selected file, or the tree's root.
func (p *dirPane) targetDir(remote bool) string {
	if p.focus == "" {
		return p.root
	}
	if e, ok := p.entry(p.focus, remote); ok && e.Dir {
		return e.Path
	}
	if !strings.Contains(p.focus, "/") {
		return p.root
	}
	return parentOf(p.focus, remote)
}

// filePane is the tab's file panel: local on the left, remote on the right.
//
// The remote side is the fs_* family over the tab's session (fsclient.go): the
// SFTP channel rides the shell's own connection.
type filePane struct {
	files  *fsClient
	ready  bool
	open   bool
	busy   string
	local  dirPane
	remote dirPane
}

func (fp *filePane) pane(s side) *dirPane {
	if s == sideLocal {
		return &fp.local
	}
	return &fp.remote
}

func (fp *filePane) prefix(s side) string {
	if s == sideLocal {
		return "l:"
	}
	return "r:"
}

// toggleFiles switches the tab between the terminal and the file panel.
func (a *App) toggleFiles(tb *terminalTab) {
	fp := &tb.filesPane
	if fp.open {
		// Leaving the file panel: the container pane goes with it, or mode()
		// would keep reporting container (it is checked before the files).
		tb.containerPane.open = false
		tb.closeOps()
		fp.open = false
		a.invalidate()
		return
	}
	fp.open = true

	if fp.local.root == "" {
		fp.local.root = a.env().Home()
		fp.local.addr = fp.local.root
		// Headless tests have no window to post a frame to: they seed the
		// panes themselves, so only a real window lists the disk.
		if a.window() != nil {
			a.loadTree(tb, sideLocal, fp.local.root, true)
		}
	}

	if fp.files != nil {
		a.invalidate()
		return
	}
	if a.client() == nil {
		fp.remote.err = tr("agent 未就绪")
		a.invalidate()
		return
	}

	// The remote side is the fs_* family, carried by the tab's session.
	if tb.shell == nil {
		fp.remote.err = tr("会话尚未就绪")
		a.invalidate()
		return
	}
	fp.busy = tr("连接中…")
	a.invalidate()

	go func() {
		f, err := a.openFiles(context.Background(), tb)
		a.onMain(func() {
			fp.busy = ""
			if err != nil {
				fp.remote.err = err.Error()
				a.invalidate()
				return
			}
			fp.files = f
			fp.ready = true
			a.loadRemote(tb, f.Home())
		})
	}()
}

// --- loading -----------------------------------------------------------------

func (a *App) loadDir(tb *terminalTab, s side, dir string) {
	a.navigate(tb, s, dir, true)
}

// navigate makes dir the tree's root, records it in the history when record
// is set, and lists it. The tree is rebuilt from there.
func (a *App) navigate(tb *terminalTab, s side, dir string, record bool) {
	fp := &tb.filesPane
	p := fp.pane(s)
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	p.ensure()
	p.root = dir
	p.addr = dir
	p.err = ""
	p.children = map[string][]agent.FileEntry{}
	p.loading = map[string]bool{}
	p.expanded = map[string]bool{}
	p.clear()
	if record {
		p.record(dir)
	}
	a.loadTree(tb, s, dir, true)
}

// loadTree lists one directory of the tree and shows it: expand opens it.
func (a *App) loadTree(tb *terminalTab, s side, dir string, expand bool) {
	fp := &tb.filesPane
	p := fp.pane(s)
	p.ensure()
	p.loading[dir] = true
	if expand {
		p.expanded[dir] = true
	}
	a.invalidate()

	apply := func(entries []agent.FileEntry, err error) {
		a.onMain(func() {
			delete(p.loading, dir)
			if err != nil {
				p.err = err.Error()
			} else {
				p.children[dir] = entries
				p.err = ""
			}
			a.invalidate()
		})
	}
	// list runs in the background and reports back on the main thread. With no
	// window there is no main thread to report to (onMain runs inline, as in
	// tests), so the listing runs right here: a goroutine would be writing the
	// pane's maps while the same frame reads them.
	run := func(list func() ([]agent.FileEntry, error)) {
		if a.window() == nil {
			entries, err := list()
			apply(entries, err)
			return
		}
		go func() {
			entries, err := list()
			apply(entries, err)
		}()
	}
	if s == sideRemote {
		f := fp.files
		if f == nil {
			delete(p.loading, dir)
			return
		}
		run(func() ([]agent.FileEntry, error) { return f.List(dir) })
		return
	}
	run(func() ([]agent.FileEntry, error) { return a.env().ListLocal(dir) })
}

// toggleDir opens or closes one folder of the tree.
func (a *App) toggleDir(tb *terminalTab, s side, dir string, open bool) {
	p := tb.filesPane.pane(s)
	p.ensure()
	if open == p.expanded[dir] {
		return
	}
	if !open {
		delete(p.expanded, dir)
		a.invalidate()
		return
	}
	if _, loaded := p.children[dir]; loaded {
		p.expanded[dir] = true
		a.invalidate()
		return
	}
	a.loadTree(tb, s, dir, true)
}

// refreshTree reloads the root and every folder currently open.
func (a *App) refreshTree(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	p.ensure()
	dirs := []string{p.root}
	for d := range p.expanded {
		if d != p.root {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		a.loadTree(tb, s, d, false)
	}
}

// paneBack and paneForward walk the history.
func (a *App) paneBack(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	if !p.canBack() {
		return
	}
	p.histIdx--
	a.navigate(tb, s, p.hist[p.histIdx], false)
}

func (a *App) paneForward(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	if !p.canForward() {
		return
	}
	p.histIdx++
	a.navigate(tb, s, p.hist[p.histIdx], false)
}

func (a *App) loadRemote(tb *terminalTab, dir string) { a.loadDir(tb, sideRemote, dir) }

// --- actions -----------------------------------------------------------------

// paneCreate makes a directory in the pane; name comes from the inline row.
func (a *App) paneCreate(tb *terminalTab, s side, name string) {
	fp := &tb.filesPane
	p := fp.pane(s)
	name = strings.TrimSpace(name)
	if name == "" {
		p.creating = false
		a.invalidate()
		return
	}
	target := joinPath(p.targetDir(s == sideRemote), name, s == sideRemote)
	fp.busy = tr("创建中…")
	a.invalidate()

	done := func(err error) {
		a.onMain(func() {
			fp.busy = ""
			p.creating = false
			p.newName = ""
			if err != nil {
				p.err = err.Error()
			}
			a.refreshTree(tb, s)
		})
	}
	if s == sideRemote && fp.files != nil {
		f := fp.files
		go func() { done(f.Mkdir(target)) }()
		return
	}
	go func() { done(a.env().MkdirLocal(target)) }()
}

// paneRenameTo renames one entry; name comes from the inline input.
func (a *App) paneRenameTo(tb *terminalTab, s side, from, name string) {
	fp := &tb.filesPane
	p := fp.pane(s)
	name = strings.TrimSpace(name)
	if name == "" || name == baseOf(from, s == sideRemote) {
		p.renaming, p.renameText = "", ""
		a.invalidate()
		return
	}
	to := joinPath(parentOf(from, s == sideRemote), name, s == sideRemote)
	fp.busy = tr("重命名中…")
	a.invalidate()

	done := func(err error) {
		a.onMain(func() {
			fp.busy = ""
			p.renaming, p.renameText = "", ""
			if err != nil {
				p.err = err.Error()
			}
			p.clear()
			a.refreshTree(tb, s)
		})
	}
	if s == sideRemote && fp.files != nil {
		f := fp.files
		go func() { done(f.Rename(from, to)) }()
		return
	}
	go func() { done(a.env().RenameLocal(from, to)) }()
}

// paneDelete asks before deleting the selection of one pane: the confirmation
// strip is drawn under that pane's toolbar (#513) and 确认 runs paneDeleteNow.
// The check is the same one the strip and paneDeleteNow use — the paths among
// the entries that are loaded — so an armed strip always has something to show.
func (a *App) paneDelete(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	if len(p.selected()) == 0 {
		return
	}
	p.delAsk = true
	a.invalidate()
}

// paneDeleteNote is what deleting a pane's selection will act on: the one path,
// or how many paths and the first of them.
func paneDeleteNote(targets []string) string {
	detail := targets[0]
	if len(targets) > 1 {
		detail = fmt.Sprintf(tr("%d 项（%s …）"), len(targets), targets[0])
	}
	return detail
}

// paneDeleteNow deletes the selection of one pane once the confirmation strip
// was answered with 确认.
func (a *App) paneDeleteNow(tb *terminalTab, s side) {
	fp := &tb.filesPane
	p := fp.pane(s)
	p.delAsk = false
	targets := p.selected()
	if len(targets) == 0 {
		a.invalidate()
		return
	}

	fp.busy = tr("删除中…")
	a.invalidate()

	if s == sideRemote && fp.files != nil {
		f := fp.files
		go func() {
			for _, target := range targets {
				if err := f.Remove(target, true); err != nil {
					a.onMain(func() { p.err = err.Error() })
					break
				}
			}
			a.onMain(func() {
				fp.busy = ""
				p.clear()
				a.refreshTree(tb, sideRemote)
			})
		}()
		return
	}
	go func() {
		for _, target := range targets {
			if err := a.env().RemoveLocal(target, true); err != nil {
				a.onMain(func() { p.err = err.Error() })
				break
			}
		}
		a.onMain(func() {
			fp.busy = ""
			p.clear()
			a.refreshTree(tb, sideLocal)
		})
	}()
}

// upload queues the local selection into the remote directory.
func (a *App) upload(tb *terminalTab) {
	fp := &tb.filesPane
	f := fp.files
	if f == nil {
		return
	}
	local := fp.local.selected()
	if len(local) == 0 {
		return
	}
	for _, p := range local {
		a.q.add(&transferJob{
			up:     true,
			dir:    isLocalDir(p),
			local:  p,
			remote: joinPath(fp.remote.targetDir(true), baseOf(p, false), true),
			files:  f,
			resume: true,
		})
	}
	fp.busy = tr("已加入队列")
	a.invalidate()
	a.refreshTree(tb, sideRemote)
}

// download queues the remote selection into the local directory.
func (a *App) download(tb *terminalTab) {
	fp := &tb.filesPane
	f := fp.files
	if f == nil {
		return
	}
	remote := fp.remote.selected()
	if len(remote) == 0 {
		return
	}
	for _, p := range remote {
		a.q.add(&transferJob{
			up:     false,
			dir:    isDirEntry(&fp.remote, p, true),
			remote: p,
			local:  joinPath(fp.local.targetDir(false), baseOf(p, true), false),
			files:  f,
			resume: true,
		})
	}
	fp.busy = tr("已加入队列")
	a.invalidate()
	a.refreshTree(tb, sideLocal)
}

// dropSelection queues transfers for a drag dropped on the other pane.
func (a *App) dropSelection(tb *terminalTab, to side, sel dragSelection) {
	fp := &tb.filesPane
	switch {
	case to == sideRemote && sel.from == sideLocal:
		a.dropSelectionInto(tb, sideRemote, fp.remote.targetDir(true), sel)
	case to == sideLocal && sel.from == sideRemote:
		a.dropSelectionInto(tb, sideLocal, fp.local.targetDir(false), sel)
	}
}

// dropSelectionInto queues transfers into dir, the folder under the drop.
func (a *App) dropSelectionInto(tb *terminalTab, to side, dir string, sel dragSelection) {
	fp := &tb.filesPane
	f := fp.files
	if f == nil || len(sel.paths) == 0 {
		return
	}
	switch {
	case to == sideRemote && sel.from == sideLocal:
		for _, p := range sel.paths {
			a.q.add(&transferJob{
				up:     true,
				dir:    isLocalDir(p),
				local:  p,
				remote: joinPath(dir, baseOf(p, false), true),
				files:  f,
				resume: true,
			})
		}
		a.refreshTree(tb, sideRemote)
	case to == sideLocal && sel.from == sideRemote:
		for _, p := range sel.paths {
			a.q.add(&transferJob{
				up:     false,
				dir:    isDirEntry(&fp.remote, p, true),
				remote: p,
				local:  joinPath(dir, baseOf(p, true), false),
				files:  f,
				resume: true,
			})
		}
		a.refreshTree(tb, sideLocal)
	default:
		return
	}
	fp.busy = tr("已加入队列")
	a.invalidate()
}

// dropLocalFiles queues uploads for files dropped from another application.
func (a *App) dropLocalFiles(tb *terminalTab, paths []string) {
	a.dropLocalFilesInto(tb, tb.filesPane.remote.targetDir(true), paths)
}

// dropLocalFilesInto queues uploads for files dropped from another
// application into dir: the remote pane's target folder, or the folder row
// they were dropped on.
func (a *App) dropLocalFilesInto(tb *terminalTab, dir string, paths []string) {
	fp := &tb.filesPane
	f := fp.files
	if f == nil || len(paths) == 0 {
		return
	}
	queued := 0
	for _, p := range paths {
		a.q.add(&transferJob{
			up:     true,
			dir:    isLocalDir(p),
			local:  p,
			remote: joinPath(dir, baseOf(p, false), true),
			files:  f,
			resume: true,
		})
		queued++
	}
	if queued > 0 {
		fp.busy = tr("已加入队列")
		a.refreshTree(tb, sideRemote)
		a.invalidate()
	}
}

// onlyParent reports a selection that is just "..", which cannot download.
func onlyParent(p *dirPane) bool {
	for path := range p.sel {
		if strings.HasSuffix(path, "..") {
			return true
		}
	}
	return false
}

func isLocalDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isDirEntry(p *dirPane, target string, remote bool) bool {
	for _, e := range p.children[parentOf(target, remote)] {
		if e.Path == target {
			return e.Dir
		}
	}
	return false
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
