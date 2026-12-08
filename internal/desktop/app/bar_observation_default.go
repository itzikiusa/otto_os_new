//go:build !darwin || !cgo || !otto_desktop_probe || !otto_desktop_roles_probe || !otto_desktop_bar_probe

package app

import (
	"otto/internal/desktop/bar"
	"otto/internal/desktop/tray"
)

func observeNativeBarActions(*bar.Backend, *tray.Backend, *bar.Service) {}
func observeNativeBarAfterRun()                                         {}
