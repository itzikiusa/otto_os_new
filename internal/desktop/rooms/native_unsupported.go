//go:build !darwin || !cgo

package rooms

import "otto/internal/desktop/nativebridge"

func nativeURLSupported() bool                          { return false }
func nativeURL(nativebridge.NativeView) (string, error) { return "", nativebridge.ErrPlatform }
