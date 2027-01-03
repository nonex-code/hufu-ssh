//go:build js

package onagent

import "errors"

// spawn has nothing to start in a browser: the wasm build is one page, it
// cannot run another program, and there is no window for a human to unlock in.
// The caller gets the error at once instead of waiting for a timeout.
func spawn(Options) (<-chan error, error) {
	return nil, errors.New("a browser cannot start the hufu-ssh agent")
}
