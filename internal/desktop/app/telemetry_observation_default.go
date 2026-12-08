//go:build !darwin || !cgo || !otto_desktop_probe || !otto_desktop_roles_probe || !otto_desktop_bar_probe || !otto_desktop_snips_probe || !otto_desktop_browser_probe || !otto_desktop_telemetry_probe

package app

import "otto/internal/desktop/nativebridge"

func observeNativeTelemetryStart(_ *TelemetryLifecycle, _ *nativebridge.Host, _ error) {}
func observeNativeTelemetryAfterRun()                                                  {}
