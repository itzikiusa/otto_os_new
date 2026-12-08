//go:build !darwin || !cgo

package app

import (
	"otto/internal/desktop/nativebridge"
	"otto/internal/processidentity"
)

func platformOwnedPeerDriver(processidentity.Basic) (installedPeerDriver, error) {
	return installedPeerDriver{}, nativebridge.ErrPlatform
}
