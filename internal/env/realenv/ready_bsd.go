//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package realenv

import (
	"syscall"
	"unsafe"
)

// fionread is FIONREAD, _IOR('f', 127, int), on every BSD.
const fionread = 0x4004667f

// bytesWaiting returns the bytes readable from fd without waiting.
func bytesWaiting(fd uintptr) int {
	var n int32
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, fionread,
		uintptr(unsafe.Pointer(&n))) //nolint:gosec // FIONREAD writes n
	if e != 0 {
		return 0
	}
	return int(n)
}
