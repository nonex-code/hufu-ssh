package daemon

import (
	"github.com/pkg/sftp"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// SFTP opens an SFTP channel on this shell's own connection: same transport,
// same authentication, no second handshake, nothing cached. The client-side
// commands typed in the shell (xup/xdn, issue #2) ride it, and so will any
// later local command that needs the remote filesystem (a Markdown viewer,
// #4) — neither the caller nor the user ever sees a second login.
//
// The shell owns the connection, so the channel dies with it; a caller keeps
// the returned client only for the life of the command it is running.
func (sh *Shell) SFTP() (*sftp.Client, error) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed {
		return nil, errf(proto.ErrConnect, "shell is closed")
	}
	if sh.client == nil || sh.client.Client == nil {
		return nil, errf(proto.ErrInternal, "shell has no connection")
	}
	sc, err := sftp.NewClient(sh.client.Client)
	if err != nil {
		// The usual cause is an sshd without the sftp subsystem: say what the
		// user can act on, not what the library said.
		return nil, errf(proto.ErrTransfer, "start sftp: %v", err)
	}
	return sc, nil
}
