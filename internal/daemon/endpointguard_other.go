//go:build !unix

package daemon

// endpointIdentity is only meaningful for a unix socket. On Windows the
// endpoint is a named pipe, which another process cannot replace behind our
// back (creating an existing pipe name fails), so the guard stays off.
func endpointIdentity(string) (string, bool) { return "", false }
