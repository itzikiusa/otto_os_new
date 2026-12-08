//go:build !darwin && !linux

package app

import (
	"otto/internal/adoption"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/profilestore"
	"otto/internal/desktop/windows"
)

type InstalledWindowState struct{}

func newInstalledWindowStateFromOptions(o InstalledOptions) *InstalledWindowState {
	return o.WindowState
}

func newSelectedOwnedWindowState(*adoption.Prepared, *profilestore.Profile, adoption.HostSelection, string, bool) *InstalledWindowState {
	return nil
}

func (s *InstalledWindowState) WindowsPersistence(string) windows.Persistence { return nil }
func (s *InstalledWindowState) PopoutsPersistence(string) popouts.Persistence { return nil }
