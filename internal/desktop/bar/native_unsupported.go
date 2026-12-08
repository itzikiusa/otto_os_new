//go:build !darwin || !cgo

package bar

import "otto/internal/desktop/nativebridge"

func newNativePlatform(*Backend) (nativePlatform, error) { return nil, nativebridge.ErrPlatform }
