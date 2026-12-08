//go:build !darwin || !cgo || !otto_desktop_probe || !otto_desktop_roles_probe

package app

import (
	"context"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

func observeNativeRole(string, windows.ViewRole, nativebridge.NativeView) {}
func observeNativeRoleActions(func(context.Context) error)                {}
