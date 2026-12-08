//go:build !darwin || !cgo

package nativebridge

func newDriver(*Host) (nativeDriver, error) { return nil, ErrPlatform }
