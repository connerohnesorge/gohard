//go:build !unix

package realenv

import "os/exec"

// killGroup does nothing here: only the program itself is killed.
func killGroup(*exec.Cmd) {}
