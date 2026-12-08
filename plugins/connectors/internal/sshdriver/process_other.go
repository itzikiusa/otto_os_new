//go:build !unix

package sshdriver

import (
	"os"
	"os/exec"
)

func configureProbeProcess(_ *exec.Cmd) {}

func probeExitStatus(state *os.ProcessState) string {
	return defaultExitStatus(state)
}
