//go:build !darwin || !cgo

package app

import "otto/internal/desktop/nativebridge"

func NewNativeShell() (Shell, error) { return nil, nativebridge.ErrPlatform }

func NewInstalledNativeShell() (InstalledShell, error) { return nil, nativebridge.ErrPlatform }
