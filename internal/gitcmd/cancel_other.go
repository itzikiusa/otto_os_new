//go:build !darwin && !linux

package gitcmd

import "os/exec"

// CommandContext's default cancellation kills the direct child on other
// platforms. Otto's native target is macOS; Linux supports headless tests.
// ConfigureCancellation owns the context command on this platform.
func ConfigureCancellation(_ *exec.Cmd) {}
