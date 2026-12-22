//go:build unix

package realenv

import (
	"os"
	"os/exec"
	"syscall"
)

// killGroup makes the end of cmd's context kill the programs it started
// too: Yosys runs ABC, which would go on alone.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
}
