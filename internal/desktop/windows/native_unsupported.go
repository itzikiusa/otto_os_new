//go:build !darwin || !cgo

package windows

import "otto/internal/desktop/nativebridge"

func newNativePlatform(*Factory) (nativePlatform, error) { return nil, nativebridge.ErrPlatform }
