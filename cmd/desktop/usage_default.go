//go:build otto_inproc_desktop && !otto_desktop_probe

package main

import "otto/internal/daemon"

// Production keeps native usage discovery and source enabled defaults.
func desktopUsageAdapters(string) *daemon.UsageAdapters { return nil }
