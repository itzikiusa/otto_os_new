//go:build (!darwin || !cgo) && otto_installed_idle

package main

import (
	"context"
	"errors"
	"otto/internal/idleprobe"
	"otto/internal/processidentity"
)

type nativeExtras struct{}

func (nativeExtras) Read(context.Context, processidentity.Basic) (idleprobe.Extra, error) {
	return idleprobe.Extra{}, errors.New("macOS Cgo resource observation required")
}
