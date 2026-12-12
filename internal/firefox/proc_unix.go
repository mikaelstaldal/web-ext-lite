//go:build unix

package firefox

import (
	"os/exec"
	"syscall"
)

// setProcessGroup starts Firefox in its own process group, so that it and its child processes can be stopped
// together, and a Ctrl-C in the terminal reaches only web-ext-lite, which then stops Firefox.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// Terminate asks Firefox and its child processes to quit.
func Terminate(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// Kill stops Firefox and its child processes at once.
func Kill(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
