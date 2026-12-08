//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly

package ownedtool

import "os/exec"

func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
