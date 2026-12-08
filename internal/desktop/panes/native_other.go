//go:build !darwin || !cgo

package panes

import "otto/internal/desktop/nativebridge"

func newNativePlatform(*Backend) (nativePlatform, error) { return nil, nativebridge.ErrPlatform }
