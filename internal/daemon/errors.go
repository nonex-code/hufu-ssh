package daemon

import (
	"errors"
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// CodedError carries a protocol error code alongside the message.
type CodedError struct {
	Code string
	Msg  string
}

func (e *CodedError) Error() string { return e.Msg }

func errf(code, format string, args ...any) *CodedError {
	return &CodedError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// codeOf extracts a protocol error code from an error chain.
func codeOf(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce.Code, ce.Msg
	}
	var hk hostKeyError
	if errors.As(err, &hk) {
		return proto.ErrHostKey, hk.Error()
	}
	var unk *UnknownHostKeyError
	if errors.As(err, &unk) {
		// A first meeting is its own code: nothing is wrong, a front end just
		// has to offer to trust the fingerprint (Error.HostKey carries it).
		return proto.ErrUnknownHostKey, unk.Error()
	}
	var mm *HostKeyMismatchError
	if errors.As(err, &mm) {
		return proto.ErrHostKey, mm.Error()
	}
	return proto.ErrInternal, err.Error()
}

// hostKeyDetail extracts the structured host-key facts of a failed dial: a
// first meeting carries the fingerprint to trust, a mismatch the presented and
// the pinned fingerprint. Nil for every other error.
func hostKeyDetail(err error) *proto.HostKeyInfo {
	if err == nil {
		return nil
	}
	var unk *UnknownHostKeyError
	if errors.As(err, &unk) {
		return &proto.HostKeyInfo{Host: unk.Host, Fingerprint: unk.Fingerprint}
	}
	var mm *HostKeyMismatchError
	if errors.As(err, &mm) {
		return &proto.HostKeyInfo{Host: mm.Host, Got: mm.Got, Want: mm.Want}
	}
	return nil
}

// failErr answers a failed operation from its error: codeOf decides the code
// and message, and a host-key failure carries the structured HostKey detail a
// front end draws its trust dialog from (no message parsing).
func failErr(err error, host string) proto.Response {
	code, msg := codeOf(err)
	resp := fail(code, msg, host)
	if resp.Error != nil {
		resp.Error.HostKey = hostKeyDetail(err)
	}
	return resp
}

// HostKeyMismatchError is a host presenting a key other than the one the
// connection pinned: the server was reinstalled or re-keyed, the address now
// reaches another machine, or something is intercepting the connection. A front
// end can show both fingerprints and let the human re-pin after checking.
type HostKeyMismatchError struct {
	Host string
	Got  string
	Want string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("host key mismatch for %s: got %s, want %s", e.Host, e.Got, e.Want)
}

// hostKeyError marks a failure produced by our own host key callback so the
// caller can tell it apart from transport or auth failures.
type hostKeyError struct{ err error }

func (e hostKeyError) Error() string { return e.err.Error() }
func (e hostKeyError) Unwrap() error { return e.err }
