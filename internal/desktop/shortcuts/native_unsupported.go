//go:build !darwin || !cgo

package shortcuts

import "otto/internal/desktop/nativebridge"

func newNativePlatform(*Backend) (nativePlatform, error) { return nil, nativebridge.ErrPlatform }
