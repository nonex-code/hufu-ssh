package gui

// What is still only a placeholder after the files / transfers / tunnels moved
// to the fs_* / forward_* ops.

import "errors"

// errPendingBatch5 is what an action says while the op it needs does not exist
// on the mux.
func errPendingBatch5(what string) error {
	return errors.New(tr(what) + tr("正在接入服务端 op（下一批）"))
}
