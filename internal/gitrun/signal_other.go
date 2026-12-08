//go:build !darwin && !linux

package gitrun

import "os/exec"

func configureGroup(*exec.Cmd) error { return nil }
func killGroup(cmd *exec.Cmd) error  { return cmd.Process.Kill() }
