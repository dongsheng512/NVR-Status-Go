//go:build unix

package avprobe

import (
	"os/exec"
	"syscall"
)

// configureProcGroup isolates the child in its own process group so cancelling
// or timing out kills the entire tree (e.g. wrapper scripts or forked helpers)
// instead of only the immediate PID.
func configureProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
