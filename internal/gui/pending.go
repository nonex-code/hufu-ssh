package gui

// The two seams that still belong to the next batch (files / transfers /
// forwards over the fs_* and forward_* ops). They exist so the window never
// reaches into an in-process agent again: the panel says what is missing
// instead of pretending to work.
//
// TODO(batch 5): replace both with the op-backed implementations —
//
//	openFiles -> fs_list / fs_stat / fs_mkdir / fs_rename / fs_rm +
//	             upload / download / upload_dir / download_dir, all of them
//	             carried by a server session (the fs_* ops take a session id);
//	openForward -> forward_start / forward_stop / forward_list and the
//	             proto.ForwardInfo the list answers with.

import (
	"context"
	"errors"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// errPendingBatch5 is what an action says while its ops are still being wired.
func errPendingBatch5(what string) error {
	return errors.New(tr(what) + tr("正在接入服务端 op（下一批）"))
}

// openFiles is the remote file browser of one tab (the file panel and the bulk
// transfer use it).
func (a *App) openFiles(ctx context.Context, host string) (*agent.Files, error) {
	if a.client() == nil {
		return nil, errors.New(tr("agent 未就绪"))
	}
	return nil, errPendingBatch5("文件面板")
}

// openForward starts one tunnel on the server.
func (a *App) openForward(ctx context.Context, host, kind, listen, target string) (*agent.Forward, error) {
	if a.client() == nil {
		return nil, errors.New(tr("agent 未就绪"))
	}
	return nil, errPendingBatch5("端口转发")
}
