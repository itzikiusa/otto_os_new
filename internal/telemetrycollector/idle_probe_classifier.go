//go:build otto_installed_idle

package telemetrycollector

import "otto/internal/processidentity"

// IdleProbeDesktopLabel reuses the source classifier; it is no ownership or receipt API.
func IdleProbeDesktopLabel(candidate, host processidentity.Basic) string {
	return desktopLabel(candidate, host)
}
