//go:build !(linux || darwin || dragonfly || freebsd || netbsd || openbsd || windows)

package realenv

import (
	"errors"
	"os"
)

// lock says that there are no locks here.
func lock(*os.File, bool) error { return errors.ErrUnsupported }
