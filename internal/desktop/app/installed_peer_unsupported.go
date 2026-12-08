//go:build !darwin || !cgo

package app

import "otto/internal/desktop/nativebridge"

func platformInstalledPeerDriver() (installedPeerDriver, error) {
	return installedPeerDriver{}, nativebridge.ErrPlatform
}
