//go:build !unix

package firefox

import "os/exec"

func setProcessGroup(*exec.Cmd) {}

// Terminate stops Firefox; without process groups there is no gentler way.
func Terminate(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

// Kill stops Firefox at once.
func Kill(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
