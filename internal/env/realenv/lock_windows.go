package realenv

import (
	"errors"
	"os"
	"syscall"
	"unsafe"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// Of LockFileEx.
const (
	failImmediately = 1
	exclusiveLock   = 2
	errLocked       = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

// lock locks x as env.Locker says.
func lock(x *os.File, shared bool) error {
	flags := uintptr(failImmediately | exclusiveLock)
	if shared {
		flags = 0
	}
	if err := lockFileEx.Find(); err != nil {
		return err
	}
	var at syscall.Overlapped
	ok, _, err := lockFileEx.Call(x.Fd(), flags, 0, 1, 0,
		uintptr(unsafe.Pointer(&at))) //nolint:gosec // an OVERLAPPED
	switch {
	case ok != 0:
		return nil
	case errors.Is(err, errLocked),
		errors.Is(err, syscall.ERROR_IO_PENDING):
		return env.ErrLocked
	}
	return err
}
