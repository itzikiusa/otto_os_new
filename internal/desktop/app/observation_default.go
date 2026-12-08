//go:build (!otto_desktop_probe && !otto_installed_qualification && !otto_owned_qualification) || !darwin || !cgo

package app

import "otto/internal/desktop/nativebridge"

func observeNativeReady(nativebridge.NativeView) {}

func observeDaemonJoined(string, error) error { return nil }

func observeNativeSecondary(string, nativebridge.NativeView) {}

func observeWindowRegistryBeforeRestore(string) {}
