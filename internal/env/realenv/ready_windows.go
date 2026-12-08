package realenv

import (
	"syscall"
	"unsafe"
)

var peekNamedPipe = syscall.NewLazyDLL("kernel32.dll").
	NewProc("PeekNamedPipe")

// bytesWaiting returns the bytes readable from the pipe fd without
// waiting, and 0 for anything that is not a pipe.
func bytesWaiting(fd uintptr) int {
	var n uint32
	r, _, _ := peekNamedPipe.Call(fd, 0, 0, 0,
		uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return 0
	}
	return int(n)
}
