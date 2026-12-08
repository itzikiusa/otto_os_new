//go:build darwin || linux

package httpapi

import (
	"fmt"
	"golang.org/x/sys/unix"
	"syscall"
)

type codexExitMetadata interface {
	ExitCode() int
	Sys() any
}

// Rust ExitStatus Display is part of the source error returned to plugins.
// Consume the real exec.ExitError metadata; never infer status from prose.
func codexExitDisplay(exit codexExitMetadata) string {
	if wait, ok := exit.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
		text := fmt.Sprintf("signal: %d", wait.Signal())
		if name := unix.SignalName(unix.Signal(wait.Signal())); name != "" {
			text += " (" + name + ")"
		}
		if wait.CoreDump() {
			text += " (core dumped)"
		}
		return text
	}
	return fmt.Sprintf("exit status: %d", exit.ExitCode())
}
