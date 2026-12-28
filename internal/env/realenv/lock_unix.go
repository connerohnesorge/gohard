//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package realenv

import (
	"errors"
	"os"
	"syscall"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// lock locks x as env.Locker says.
func lock(x *os.File, shared bool) error {
	how := syscall.LOCK_EX | syscall.LOCK_NB
	if shared {
		how = syscall.LOCK_SH
	}
	for {
		err := syscall.Flock(int(x.Fd()), how)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return env.ErrLocked
		}
		return err
	}
}
