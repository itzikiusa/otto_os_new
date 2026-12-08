//go:build !otto_installed_qualification || (!darwin && !linux)

package daemon

func desktopPeerDiagnostic(uint8, error) {}
