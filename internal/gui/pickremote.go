package gui

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// pickRequest is the remote-selection window a bare `xdn` opens: the entries
// of one remote directory, and the one row the human picks. The handler is
// blocked on done while it is open.
type pickRequest struct {
	cwd     string
	entries []xfer.FileInfo
	done    chan string
}

// pickRemote opens the window and waits for the answer. An empty string (the
// window closed, or 取消) is xfer.ErrCanceled, which transfers nothing.
func (a *App) pickRemote(cwd string, entries []xfer.FileInfo) ([]string, error) {
	if a.window() == nil {
		return nil, errors.New(tr("没有窗口可以选择"))
	}
	req := &pickRequest{cwd: cwd, entries: entries, done: make(chan string, 1)}
	ready := make(chan struct{})
	refused := make(chan error, 1)
	a.onMain(func() {
		defer close(ready)
		// One picker at a time: a.pickReq is the app's single slot, and
		// overwriting it would leave the first handler waiting forever.
		if a.pickReq != nil {
			refused <- errors.New(tr("已经有一个选择窗口开着"))
			return
		}
		a.pickReq = req
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:         tr("选择远程文件"),
			Width:         520,
			Height:        420,
			MinWidth:      420,
			MinHeight:     300,
			DisableResize: false,
			AlwaysOnTop:   true,
			Content:       ui.View(a.pickView),
		})
		setWindowIcon(win)
		a.pickWin = win
		win.OnClosed(func() {
			if a.pickWin == win {
				a.pickWin = nil
			}
			select {
			case req.done <- "":
			default:
			}
		})
		win.Center()
		win.Focus()
	})
	<-ready
	select {
	case err := <-refused:
		return nil, err
	default:
	}
	name := <-req.done
	if name == "" {
		return nil, xfer.ErrCanceled
	}
	return []string{name}, nil
}

// choosePick answers the window: the row was clicked. The answer goes in
// first and the window closes after, so the close handler's empty answer (the
// channel holds one) cannot turn a pick into a cancel.
func (a *App) choosePick(name string) {
	req := a.pickReq
	if req != nil {
		select {
		case req.done <- name:
		default:
		}
	}
	a.closePickWindow()
}

// cancelPick answers the window with nothing.
func (a *App) cancelPick() {
	req := a.pickReq
	if req != nil {
		select {
		case req.done <- "":
		default:
		}
	}
	a.closePickWindow()
}

func (a *App) closePickWindow() {
	a.pickReq = nil
	if a.pickWin != nil {
		win := a.pickWin
		a.pickWin = nil
		win.Close()
	}
}

func (a *App) pickView(c *ui.Context) {
	t := a.applyTheme(c)
	req := a.pickReq
	if req == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.cancelPick() })

	ui.Column(c).Fill().Background(t.Background).Padding(20).Gap(gapMid).Children(func() {
		ui.Text(c, tr("选择要下载的远程文件")).FontSize(fontPage).Bold()
		ui.Text(c, req.cwd).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted)

		ui.Scroll(c).Grow(1).Gap(2).Children(func() {
			if len(req.entries) == 0 {
				ui.Text(c, tr("（空目录）")).FontSize(fontBody).TextColor(t.TextMuted)
				return
			}
			for _, e := range req.entries {
				label := e.Name
				if e.IsDir {
					label += "/"
				} else {
					label += "  " + humanSize(e.Size)
				}
				if ui.Button(c.Key("pick:"+e.Name), label).FillWidth().Clicked() {
					a.choosePick(e.Name)
					return
				}
			}
		})

		ui.Row(c).Gap(gapMid).Children(func() {
			if ui.Button(c.Key("pick:cancel"), tr("取消")).Clicked() {
				a.cancelPick()
			}
		})
	})
}
