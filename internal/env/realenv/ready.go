package realenv

import "os"

// readyFile is stdin with a Ready method (jsonrpc2.Readier): it reports
// bytes that have arrived, so the server does not treat a waiting
// message as one the client has not sent (#125).
type readyFile struct{ *os.File }

// Ready reports whether a Read returns without waiting. An error or an
// unsupported platform says false: the Read may wait.
func (f readyFile) Ready() bool {
	c, err := f.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	if c.Control(func(fd uintptr) { ok = bytesWaiting(fd) > 0 }) != nil {
		return false
	}
	return ok
}
