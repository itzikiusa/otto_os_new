//go:build unix

package main

import (
	"os"
	"syscall"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

// Replace the bootstrapping worker so the host retains the real server's PID,
// process group, streams, and exit status throughout the session.
func launchOnStdio(plan locallsp.LocalLaunch) error {
	if err := os.Chdir(plan.Root); err != nil {
		return err
	}
	return syscall.Exec(plan.Executable, append([]string{plan.Executable}, plan.Args...), plan.Env)
}
