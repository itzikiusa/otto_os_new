//go:build !darwin || !cgo || !otto_desktop_probe || !otto_desktop_roles_probe || !otto_desktop_bar_probe || !otto_desktop_snips_probe || !otto_desktop_browser_probe

package app

import (
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/browser"
)

func observeNativeBrowserService(_ *browser.Backend, service bridge.BrowserService) bridge.BrowserService {
	return service
}
func observeNativeBrowserAfterRun() {}
