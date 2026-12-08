//go:build !unix

package gitprocess

import "os/exec"

// ConfigureCancellation keeps CommandContext's direct child cancellation.
func ConfigureCancellation(_ *exec.Cmd) {}
