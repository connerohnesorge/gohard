package realenv

import (
	"syscall"
	"unsafe"
)

// bytesWaiting returns the bytes readable from fd without waiting.
func bytesWaiting(fd uintptr) int {
	var n int32
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCINQ,
		uintptr(unsafe.Pointer(&n))) //nolint:gosec // FIONREAD writes n
	if e != 0 {
		return 0
	}
	return int(n)
}
