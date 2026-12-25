package xfer

// Choice is what a human answers when a target already exists (issue #2 §5).
// Zero means “no answer yet”, so an unanswered question never reads as
// consent to overwrite.
type Choice int

const (
	ChoiceOverwrite Choice = iota + 1
	ChoiceSkip
	ChoiceRename
	ChoiceOverwriteAll
	ChoiceSkipAll
	ChoiceRenameAll
	ChoiceCancel
)

// Deps is what the window hands a transfer command: the SFTP channel on the
// session's own connection, the remote shell's working directory, and the
// dialogs. Everything the command cannot do by itself is behind this
// interface, which is also what lets the rules be tested without a window.
type Deps interface {
	// Remote opens the SFTP channel on the shell's own connection.
	Remote() (Remote, error)
	// RemoteCwd is the remote shell's working directory, read with one pwd -P
	// on that same shell. Only asked when a relative path needs it.
	RemoteCwd() (string, error)
	// AskConflict asks about one existing target, waiting for a key:
	// o 覆盖 / s 跳过 / r 重命名 / O 全部覆盖 / S 全部跳过 / R 全部重命名 / c 取消.
	AskConflict(target string) (Choice, error)
	// Confirm asks a yes/no question (a whole root or home transfer).
	Confirm(text string) (bool, error)
	// PickSave is the Save as dialog, for one file with no target given.
	PickSave(defaultName string) (string, error)
	// PickDir is the choose-a-directory dialog.
	PickDir() (string, error)
	// PickRemote is the remote list selection, for a bare `xdn`.
	PickRemote(cwd string, entries []FileInfo) ([]string, error)
	// PickLocalFiles is the local file picker, for a bare `xup`.
	PickLocalFiles() ([]string, error)
}
