//go:build !(linux || darwin || dragonfly || freebsd || netbsd || openbsd || windows)

package realenv

// bytesWaiting is unknown here: every Read may wait.
func bytesWaiting(uintptr) int { return 0 }
