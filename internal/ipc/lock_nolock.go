//go:build !windows && !unix

package ipc

// acquireEndpointLock is a no-op on platforms without flock. The live-listener
// probe in listen still refuses to replace a socket somebody answers on.
func acquireEndpointLock(string) (func(), error) {
	return func() {}, nil
}
